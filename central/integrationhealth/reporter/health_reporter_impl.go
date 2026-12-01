package reporter

import (
	"context"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/integrationhealth/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/integrationhealth"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	log = logging.LoggerForModule()
)

var (
	integrationWriteCtx = sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.Integration)))
	once     sync.Once
	reporter integrationhealth.Reporter
)

// DatastoreBasedIntegrationHealthReporter updates the integration health in the central database
type DatastoreBasedIntegrationHealthReporter struct {
	healthUpdates chan *storage.IntegrationHealth
	healthRemoval chan string

	stopSig              concurrency.Signal
	latestDBTimestampMap map[string]*time.Time
	integrationDS        datastore.DataStore
}

// New returns a new datastore based integration health reporter
func New(datastore datastore.DataStore) *DatastoreBasedIntegrationHealthReporter {
	d := &DatastoreBasedIntegrationHealthReporter{
		healthUpdates:        make(chan *storage.IntegrationHealth, 5),
		healthRemoval:        make(chan string, 5),
		stopSig:              concurrency.NewSignal(),
		latestDBTimestampMap: make(map[string]*time.Time),
		integrationDS:        datastore,
	}
	go d.processIntegrationHealthUpdates()
	return d
}

// Register registers the integration health for an integration, if it doesn't exist
func (d *DatastoreBasedIntegrationHealthReporter) Register(id, name string, typ storage.IntegrationHealth_Type) error {
	exists, err := d.integrationDS.Exists(integrationWriteCtx, id)
	if err != nil {
		log.Errorf("Error getting health for integration %s (%s): %v", name, id, err)
		return err
	}

	if exists {
		// Do nothing
		return nil
	}

	now := protocompat.TimestampNow()
	// Integration health does not exist yet, initialize it.
	d.UpdateIntegrationHealthAsync(&storage.IntegrationHealth{
		Id:            id,
		Name:          name,
		Type:          typ,
		Status:        storage.IntegrationHealth_UNINITIALIZED,
		LastTimestamp: now,
		ErrorMessage:  "",
	})

	return nil
}

// RemoveIntegrationHealth removes the health entry corresponding to the integration
func (d *DatastoreBasedIntegrationHealthReporter) RemoveIntegrationHealth(id string) error {
	if err := d.integrationDS.RemoveIntegrationHealth(integrationWriteCtx, id); err != nil {
		return errors.Wrapf(err, "Error removing health for integration %s", id)
	}
	select {
	case d.healthRemoval <- id:
		return nil
	case <-d.stopSig.Done():
		return nil
	}
}

// UpdateIntegrationHealthAsync updates the health of the integration
func (d *DatastoreBasedIntegrationHealthReporter) UpdateIntegrationHealthAsync(health *storage.IntegrationHealth) {
	select {
	case d.healthUpdates <- health:
		return
	case <-d.stopSig.Done():
		return
	}
}

// RetrieveIntegrationHealths retrieves the integration healths for a specific type.
func (d *DatastoreBasedIntegrationHealthReporter) RetrieveIntegrationHealths(typ storage.IntegrationHealth_Type) ([]*storage.IntegrationHealth, error) {
	switch typ {
	case storage.IntegrationHealth_DECLARATIVE_CONFIG:
		return d.integrationDS.GetDeclarativeConfigs(integrationWriteCtx)
	case storage.IntegrationHealth_IMAGE_INTEGRATION:
		return d.integrationDS.GetRegistriesAndScanners(integrationWriteCtx)
	case storage.IntegrationHealth_BACKUP:
		return d.integrationDS.GetBackupPlugins(integrationWriteCtx)
	case storage.IntegrationHealth_NOTIFIER:
		return d.integrationDS.GetNotifierPlugins(integrationWriteCtx)
	}
	return nil, errox.InvalidArgs.Newf("type %s is not supported", typ)
}

func (d *DatastoreBasedIntegrationHealthReporter) processIntegrationHealthUpdates() {
	for {
		select {
		case health := <-d.healthUpdates:
			d.processIntegrationHealthUpdate(health)
		case id := <-d.healthRemoval:
			delete(d.latestDBTimestampMap, id)

		case <-d.stopSig.Done():
			return
		}
	}
}

// processIntegrationHealthUpdate persists a single queued health update, if appropriate.
//
// The in-memory timestamp is only advanced after a successful database write, so a failed
// update is not suppressed by the timestamp ordering check; a later, newer event retries it.
func (d *DatastoreBasedIntegrationHealthReporter) processIntegrationHealthUpdate(health *storage.IntegrationHealth) {
	healthLastTime := protocompat.ConvertTimestampToTimeOrNil(health.GetLastTimestamp())
	if health.GetStatus() == storage.IntegrationHealth_UNINITIALIZED {
		// Initial registration is the only case allowed to create the row.
		if err := d.integrationDS.UpsertIntegrationHealth(integrationWriteCtx, health); err != nil {
			log.Errorf("Error updating health for integration %s (%s): %v", health.GetName(), health.GetId(), err)
			return
		}
		d.latestDBTimestampMap[health.GetId()] = healthLastTime
		return
	}

	if protocompat.CompareTimestampToTime(health.GetLastTimestamp(), d.latestDBTimestampMap[health.GetId()]) <= 0 {
		return
	}

	exists, err := d.integrationDS.Exists(integrationWriteCtx, health.GetId())
	if err != nil {
		log.Errorf("Error reading health for integration %s (%s): %v", health.GetName(), health.GetId(), err)
		return
	}
	if !exists {
		// Ignore health update since integration has possibly been deleted.
		return
	}

	if err := d.integrationDS.UpsertIntegrationHealth(integrationWriteCtx, health); err != nil {
		log.Errorf("Error updating health for integration %s (%s): %v", health.GetName(), health.GetId(), err)
		return
	}
	d.latestDBTimestampMap[health.GetId()] = healthLastTime
}

// Singleton returns an instance of the integration health reporter
func Singleton() integrationhealth.Reporter {
	once.Do(func() {
		reporter = New(datastore.Singleton())
	})
	return reporter
}
