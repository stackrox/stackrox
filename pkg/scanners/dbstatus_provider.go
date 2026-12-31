package scanners

import (
	"context"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/scanners/types"
	"github.com/stackrox/rox/pkg/sync"
)

// ErrNoScannerV4 is returned when no Scanner V4 integration is configured, which is the
// normal state of a deployment that does not run Scanner V4.
var ErrNoScannerV4 = errors.New("no Scanner V4 integration found")

// DatabaseStatusProvider provides the status of the database backing Scanner V4.
type DatabaseStatusProvider interface {
	GetDatabaseStatus(ctx context.Context) (*storage.ScannerV4DatabaseStatus, error)
}

// NewDatabaseStatusProvider returns a DatabaseStatusProvider over the given scanners.
func NewDatabaseStatusProvider(scanners Set) DatabaseStatusProvider {
	return &databaseStatusProviderImpl{
		scanners: scanners,
		ttl:      env.ScannerV4DBStatusInterval.DurationSetting(),
	}
}

type databaseStatusProviderImpl struct {
	scanners Set
	ttl      time.Duration

	mutex     sync.Mutex
	cached    *storage.ScannerV4DatabaseStatus
	cachedErr error
	cachedAt  time.Time
}

// GetDatabaseStatus returns the status of the Scanner V4 database, asking Scanner V4 for
// it at most once per TTL.
func (p *databaseStatusProviderImpl) GetDatabaseStatus(ctx context.Context) (*storage.ScannerV4DatabaseStatus, error) {
	if status, err, ok := p.cachedResult(); ok {
		return status, err
	}

	// Fetch without the lock so a hung scanner doesn't block other callers;
	// an expiry race just costs one extra query.
	readAt := time.Now()
	status, err := p.fetch(ctx)

	if err != nil && ctx.Err() != nil {
		return nil, err
	}
	return p.store(readAt, status, err)
}

// cachedResult returns the last result and whether it is still fresh.
func (p *databaseStatusProviderImpl) cachedResult() (*storage.ScannerV4DatabaseStatus, error, bool) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	if p.cachedAt.IsZero() || time.Since(p.cachedAt) >= p.ttl {
		return nil, nil, false
	}
	return p.cached.CloneVT(), p.cachedErr, true
}

// store keeps a result read at readAt and returns it. An answer older than the one
// already cached is dropped.
func (p *databaseStatusProviderImpl) store(readAt time.Time, status *storage.ScannerV4DatabaseStatus, err error) (*storage.ScannerV4DatabaseStatus, error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()

	if readAt.After(p.cachedAt) {
		p.cached, p.cachedErr, p.cachedAt = status, err, readAt
	}
	return status.CloneVT(), err
}

func (p *databaseStatusProviderImpl) fetch(ctx context.Context) (*storage.ScannerV4DatabaseStatus, error) {
	for _, scanner := range p.scanners.GetAll() {
		if scanner.GetScanner().Type() != types.ScannerV4 {
			continue
		}
		reporter, ok := scanner.GetScanner().(types.DatabaseStatusReporter)
		if !ok {
			continue
		}
		return reporter.GetDatabaseStatus(ctx)
	}
	return nil, ErrNoScannerV4
}
