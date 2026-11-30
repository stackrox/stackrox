// Package scheduler runs compliance reports independently of scan completion. Every
// Central may persist a request; only the elected scheduler runs the recurring cron
// and claims waiting requests. See pending.go for the handoff protocol.
package scheduler

import (
	"context"
	"time"

	"github.com/adhocore/gronx"
	checkDS "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/datastore"
	integrationDS "github.com/stackrox/rox/central/complianceoperator/v2/integration/datastore"
	snapshotDS "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore"
	reportGen "github.com/stackrox/rox/central/complianceoperator/v2/report/manager/generator"
	scanConfigDS "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore"
	scanDS "github.com/stackrox/rox/central/complianceoperator/v2/scans/datastore"
	bindingsDS "github.com/stackrox/rox/central/complianceoperator/v2/scansettingbindings/datastore"
	suiteDS "github.com/stackrox/rox/central/complianceoperator/v2/suites/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/dblock"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/sync"
	"golang.org/x/sync/semaphore"
	"gopkg.in/robfig/cron.v2"
)

var log = logging.LoggerForModule()

const refreshInterval = 5 * time.Second

// Manager schedules and generates compliance reports.
//
//go:generate mockgen-wrapper
type Manager interface {
	Start()
	Stop()
	UpsertScanConfig(*storage.ComplianceOperatorScanConfigurationV2)
	RemoveScanConfig(scanConfigID string)
	ScheduleOneShotReport(context.Context, *storage.ComplianceOperatorScanConfigurationV2) error
	SubmitReportRequest(context.Context, *storage.ComplianceOperatorScanConfigurationV2, storage.ComplianceOperatorReportStatus_NotificationMethod) error
}

type lease struct {
	check   func(context.Context) error
	release func()
}

type managerImpl struct {
	scanConfigDataStore  scanConfigDS.DataStore
	scanDataStore        scanDS.DataStore
	checkResults         checkDS.DataStore
	snapshotDataStore    snapshotDS.DataStore
	suiteDataStore       suiteDS.DataStore
	bindingsDataStore    bindingsDS.DataStore
	integrationDataStore integrationDS.DataStore
	reportGenerator      reportGen.ComplianceReportGenerator
	configTx             func(context.Context, string, func(context.Context) error) error
	tryLock              func(context.Context) (*lease, error)

	schedulerCtx context.Context
	cancel       context.CancelFunc
	startOnce    sync.Once
	done         chan struct{}
	refresh      chan struct{}

	cronJobsLock    sync.Mutex
	cron            *cron.Cron
	entryIDs        map[string]cron.EntryID
	schedules       map[string]string
	jobQueue        *jobQueue
	readyForReports concurrency.Signal
	concurrencySem  *semaphore.Weighted
}

// New constructs a scheduler. The database is shared by RPC handlers and the elected worker.
func New(db postgres.DB, configs scanConfigDS.DataStore, scans scanDS.DataStore, checks checkDS.DataStore,
	snapshots snapshotDS.DataStore, suites suiteDS.DataStore, bindings bindingsDS.DataStore,
	integrations integrationDS.DataStore, generator reportGen.ComplianceReportGenerator) Manager {
	ctx, cancel := context.WithCancel(sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.Compliance))))
	return &managerImpl{
		scanConfigDataStore: configs, scanDataStore: scans, checkResults: checks,
		snapshotDataStore: snapshots, suiteDataStore: suites, bindingsDataStore: bindings,
		integrationDataStore: integrations, reportGenerator: generator,
		configTx: requestTransaction(db),
		tryLock: func(ctx context.Context) (*lease, error) {
			conn, release, err := dblock.TryAcquireAdvisoryLockSession(ctx, db, dblock.ComplianceReportSchedulerLockID)
			if conn == nil || err != nil {
				return nil, err
			}
			return &lease{check: func(ctx context.Context) error {
				_, err := conn.Exec(ctx, "SELECT 1")
				return err
			}, release: release}, nil
		},
		schedulerCtx: ctx, cancel: cancel, done: make(chan struct{}), refresh: make(chan struct{}, 1),
		cron: cron.New(), entryIDs: make(map[string]cron.EntryID), schedules: make(map[string]string),
		jobQueue: newJobQueue(), readyForReports: concurrency.NewSignal(),
		concurrencySem: semaphore.NewWeighted(int64(env.ReportExecutionMaxConcurrency.IntegerSetting())),
	}
}

func (m *managerImpl) enabled() bool {
	return features.ComplianceReporting.Enabled() && features.ComplianceDecoupledReports.Enabled()
}

func (m *managerImpl) Start() {
	if m.enabled() {
		m.startOnce.Do(func() { go m.elect() })
	}
}

func (m *managerImpl) Stop() {
	m.cancel()
	m.startOnce.Do(func() { close(m.done) })
	<-m.done
}

func (m *managerImpl) elect() {
	defer close(m.done)
	ctx := m.schedulerCtx
	for ctx.Err() == nil {
		lock, err := m.tryLock(ctx)
		if err != nil {
			log.Errorf("Acquiring compliance report scheduler lock: %v", err)
		} else if lock != nil {
			m.runLeader(ctx, lock)
			lock.release()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(refreshInterval):
		}
	}
}

func (m *managerImpl) runLeader(parent context.Context, lock *lease) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// Only the leader may retire interrupted jobs. WAITING requests belong to the
	// shared inbox and must survive both a restart and a leadership handoff.
	if err := snapshotDS.DeleteInterruptedReportSnapshots(ctx, m.snapshotDataStore); err != nil {
		// Retry at the next takeover only. Once this leader starts work, the
		// cleanup query would also match its own in-flight reports.
		log.Warnf("Could not clean up interrupted compliance reports; continuing with pending requests: %v", err)
	}
	m.reconcile(ctx)
	concurrency.WithLock(&m.cronJobsLock, m.cron.Start)
	var workers sync.WaitGroup
	workers.Go(func() { m.runJobs(ctx) })
	defer func() {
		concurrency.WithLock(&m.cronJobsLock, m.cron.Stop)
		cancel()
		workers.Wait()
	}()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	m.queueWaiting(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := lock.check(ctx); err != nil {
				log.Errorf("Lost compliance report scheduler session: %v", err)
				return
			}
			m.reconcile(ctx)
		case <-m.refresh:
		}
		m.queueWaiting(ctx)
	}
}

func (m *managerImpl) runJobs(ctx context.Context) {
	var jobs sync.WaitGroup
	defer jobs.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.readyForReports.Done():
			if err := m.concurrencySem.Acquire(ctx, 1); err != nil {
				return
			}
			// Clear before inspecting the queue: a concurrent submit or completion is
			// either visible to dequeue or leaves the signal set for another pass.
			m.readyForReports.Reset()
			job := m.jobQueue.dequeue()
			if job == nil {
				m.concurrencySem.Release(1)
				continue
			}
			m.readyForReports.Signal() // Drain other runnable configurations, too.
			jobs.Go(func() {
				defer m.readyForReports.Signal()
				defer m.concurrencySem.Release(1)
				defer m.jobQueue.markDone(job.scanConfigID)
				defer m.jobQueue.forgetSnapshot(job.snapshotID)
				m.runReportJob(ctx, job)
			})
		}
	}
}

func (m *managerImpl) submitJob(job *reportJob) {
	if m.jobQueue.enqueue(job) {
		m.readyForReports.Signal()
	}
}

func (m *managerImpl) reconcile(ctx context.Context) {
	m.cronJobsLock.Lock()
	defer m.cronJobsLock.Unlock()
	configs, err := m.scanConfigDataStore.GetScanConfigurations(ctx, search.EmptyQuery())
	if err != nil {
		log.Errorf("Listing scan configurations for compliance reports: %v", err)
		return
	}
	seen := set.NewStringSet()
	for _, cfg := range configs {
		seen.Add(cfg.GetId())
		m.upsertScanConfigNoLock(cfg)
	}
	for id := range m.entryIDs {
		if !seen.Contains(id) {
			m.removeScanConfigNoLock(id)
		}
	}
}

func (m *managerImpl) UpsertScanConfig(cfg *storage.ComplianceOperatorScanConfigurationV2) {
	if m.enabled() {
		concurrency.WithLock(&m.cronJobsLock, func() { m.upsertScanConfigNoLock(cfg) })
	}
}

func (m *managerImpl) RemoveScanConfig(id string) {
	if m.enabled() {
		concurrency.WithLock(&m.cronJobsLock, func() { m.removeScanConfigNoLock(id) })
	}
}

func (m *managerImpl) upsertScanConfigNoLock(cfg *storage.ComplianceOperatorScanConfigurationV2) {
	s, err := newReportSchedule(cfg)
	if err != nil {
		m.removeScanConfigNoLock(cfg.GetId())
		return
	}
	if m.schedules[s.scanConfigID] == s.cronTab {
		return
	}
	m.removeScanConfigNoLock(s.scanConfigID)
	m.schedules[s.scanConfigID] = s.cronTab
	m.entryIDs[s.scanConfigID] = m.cron.Schedule(s, cron.FuncJob(func() {
		// Pin the anchor at fire time, not when execution capacity becomes available.
		anchor, err := gronx.PrevTickBefore(s.cronTab, time.Now().UTC().Add(-env.ComplianceReportScheduleDelay.DurationSetting()).Truncate(time.Minute), true)
		if err != nil {
			log.Errorf("Resolving compliance report tick for %q: %v", s.scanConfigName, err)
			return
		}
		m.submitJob(&reportJob{scanConfigID: s.scanConfigID, scanConfigName: s.scanConfigName, cycleStart: anchor, cronTab: s.cronTab})
	}))
}

func (m *managerImpl) removeScanConfigNoLock(id string) {
	if old, ok := m.entryIDs[id]; ok {
		m.cron.Remove(old)
		delete(m.entryIDs, id)
		delete(m.schedules, id)
	}
}
