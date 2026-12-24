//go:build sql_integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/migrator/lock"
	migVer "github.com/stackrox/rox/migrator/version"
	pkgMigrations "github.com/stackrox/rox/pkg/migrations"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	pkgSchema "github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/version"
	versiontest "github.com/stackrox/rox/pkg/version/testutils"
	"github.com/stretchr/testify/suite"
	"gorm.io/gorm"
)

type UpgradeSuite struct {
	suite.Suite
	pool   postgres.DB
	source string
	gormDB *gorm.DB
	ctx    context.Context
}

func TestUpgradeSuite(t *testing.T) {
	suite.Run(t, new(UpgradeSuite))
}

func (s *UpgradeSuite) SetupTest() {
	t := s.T()
	// Synthetic releases keep compatibility checks independent of generated release metadata.
	pkgMigrations.OverrideReleaseVersionsForTesting(t, []pkgMigrations.ReleaseVersion{
		{Version: "99.1", Sequence: 220},
	})
	oldVersion := version.GetMainVersion()
	t.Cleanup(func() { versiontest.SetMainVersion(t, oldVersion) })
	versiontest.SetMainVersion(t, "99.4.0")
	s.ctx = sac.WithAllAccess(context.Background())

	s.source = pgtest.GetConnectionString(s.T())
	config, err := postgres.ParseConfig(s.source)
	s.Require().NoError(err)

	pool, err := postgres.New(s.ctx, config)
	s.Require().NoError(err)
	s.pool = pool

	s.gormDB = pgtest.OpenGormDB(t, s.source)
	db := s.gormDB
	t.Cleanup(func() { pgtest.CloseGormDB(t, db) })
}

func (s *UpgradeSuite) TearDownTest() {
	if s.pool != nil {
		s.pool.Close()
	}
}

func (s *UpgradeSuite) setDBVersion(seqNum int, version string) {
	s.T().Helper()
	pkgSchema.ApplySchemaForTable(s.ctx, s.gormDB, pkgSchema.VersionsSchema.Table)
	migVer.SetVersion(s.ctx, s.gormDB, &storage.Version{
		SeqNum:  int32(seqNum),
		Version: version,
	}, false)
}

func (s *UpgradeSuite) TestLockNotAcquired_OldPodProceeds() {
	// DB is at higher version, and the lock is held by another instance.
	// Old pod should proceed without error and without modifying the DB.
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	s.setDBVersion(currSeqNum+5, "99.1.0")

	// Acquire the lock to simulate another instance holding it.
	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired, "Lock should have been acquired.")
	defer release()

	err = upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source)
	s.Require().NoError(err)

	// DB version should remain unchanged.
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Require().Equal(currSeqNum+5, ver.SeqNum)
}

func (s *UpgradeSuite) TestLockAcquired_OldPodKeepsNewerMetadata() {
	// DB is ahead of this binary and the lock is free. The old pod applies its
	// schema but must leave the newer metadata alone: Central tolerates a
	// stored seqnum above its own, and republishing would hide from the next
	// pod that the database was already migrated further.
	curSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	futureSeqNum := curSeqNum + 10
	s.setDBVersion(futureSeqNum, "99.5.0")

	err := upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source)
	s.Require().NoError(err)

	afterUpgrade, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Require().Equal(futureSeqNum, afterUpgrade.SeqNum)
	s.Require().Equal("99.5.0", afterUpgrade.MainVersion)
	s.Require().True(s.tableExists(pkgSchema.ClustersTableName), "old pod must still apply its schema")
}

func (s *UpgradeSuite) TestFreshInstall() {
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Require().Equal(0, ver.SeqNum)
	s.Require().Equal("0", ver.MainVersion)

	err = upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source)
	s.Require().NoError(err)

	afterUpgrade, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	s.Require().Equal(currSeqNum, afterUpgrade.SeqNum)
}

func (s *UpgradeSuite) TestNewPodUpgrade() {
	// Old pod is running at current seqnum. New pod starts, acquires lock,
	// upgrades successfully.
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	s.setDBVersion(currSeqNum, "99.1.0")

	err := upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source)
	s.Require().NoError(err)

	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Require().Equal(currSeqNum, ver.SeqNum)
}

func (s *UpgradeSuite) TestLockNotAcquired_NewPodWaitTimesOut() {
	// DB is at lower version, and the lock is held by another instance.
	// New pod should wait until its acquisition context expires.
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	s.setDBVersion(currSeqNum-1, "99.1.0")

	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired)
	defer release()

	ctx, cancel := context.WithTimeout(s.ctx, 200*time.Millisecond)
	defer cancel()
	err = upgradeAcquireLock(ctx, s.pool, s.gormDB, s.source)
	s.Require().ErrorIs(err, context.DeadlineExceeded)
	s.Require().Contains(err.Error(), "could not acquire migration lock")
}

func (s *UpgradeSuite) TestFreshInstallWaitsForWorkerLock() {
	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired)
	defer release()

	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- upgradeAcquireLock(ctx, s.pool, s.gormDB, s.source)
	}()

	select {
	case err := <-result:
		s.FailNow("migrator returned while Worker held the lock", "%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()

	select {
	case err := <-result:
		s.Require().NoError(err)
	case <-ctx.Done():
		s.FailNow("migrator did not finish after Worker released the lock")
	}
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Equal(pkgMigrations.CurrentDBVersionSeqNum(), ver.SeqNum)
}

func (s *UpgradeSuite) TestLockHeld_MatchingSeqNumWaitsForSchema() {
	// DB is at this binary's seqnum, and the lock is held by an older pod at
	// the same seqnum (possible when column additions don't bump it). The
	// migrator must wait for the lock instead of skipping schema application.
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	s.setDBVersion(currSeqNum, "99.1.0")

	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired)
	defer release()

	// Reaching the blocking acquire at all is the assertion; failing it here
	// keeps the test from depending on how long a wait lasts.
	waited := false
	err = upgradeAcquireLockWith(s.ctx, s.pool, s.gormDB, s.source,
		func(context.Context, postgres.DB) (func(), error) {
			waited = true
			return nil, errors.New("lock unavailable")
		})
	s.Require().Error(err)
	s.Require().Contains(err.Error(), "could not acquire migration lock")
	s.Require().True(waited)
}

func (s *UpgradeSuite) TestWaiterOvertakenByNewerPeer() {
	// The holder turns out to be a peer newer than this binary. After the wait,
	// the migrator must re-read and leave the peer's metadata alone instead of
	// publishing its own, older version.
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	for name, peer := range map[string]struct {
		seqNum  int
		version string
	}{
		"peer migrated further":            {seqNum: currSeqNum + 1, version: "99.5.0"},
		"peer published the same sequence": {seqNum: currSeqNum, version: "99.5.0"},
	} {
		s.Run(name, func() {
			s.setDBVersion(currSeqNum, "99.1.0")

			acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
			s.Require().NoError(err)
			s.Require().True(acquired)

			// Publishing the peer's metadata only once the migrator is inside
			// the acquire makes it reach the post-wait re-read, rather than
			// seeing the peer already in its first read.
			waiting := make(chan struct{})
			result := make(chan error, 1)
			go func() {
				result <- upgradeAcquireLockWith(s.ctx, s.pool, s.gormDB, s.source,
					func(ctx context.Context, pool postgres.DB) (func(), error) {
						close(waiting)
						return lock.AcquireMigrationLock(ctx, pool)
					})
			}()

			select {
			case <-waiting:
			case err := <-result:
				s.FailNow("migrator returned without waiting for the lock", "%v", err)
			}
			s.setDBVersion(peer.seqNum, peer.version)
			release()
			s.Require().NoError(<-result)

			ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
			s.Require().NoError(err)
			s.Require().Equal(peer.seqNum, ver.SeqNum)
			s.Require().Equal(peer.version, ver.MainVersion)
		})
	}
}

func (s *UpgradeSuite) TestWaiterAppliesSchemasAfterPeerCheckpoint() {
	// Migrations checkpoint the sequence number under the main version they
	// started from, so a peer that fails mid-run leaves a higher seqnum behind
	// with its schema pass unfinished. The waiter must still apply schemas.
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	s.setDBVersion(currSeqNum, "99.1.0")
	s.Require().False(s.tableExists(pkgSchema.ClustersTableName))

	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired)

	waiting := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- upgradeAcquireLockWith(s.ctx, s.pool, s.gormDB, s.source,
			func(ctx context.Context, pool postgres.DB) (func(), error) {
				close(waiting)
				return lock.AcquireMigrationLock(ctx, pool)
			})
	}()

	select {
	case <-waiting:
	case err := <-result:
		s.FailNow("migrator returned without waiting for the lock", "%v", err)
	}
	s.setDBVersion(currSeqNum+1, "99.1.0")
	release()
	s.Require().NoError(<-result)

	s.Require().True(s.tableExists(pkgSchema.ClustersTableName), "waiter must apply schemas")
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Require().Equal(currSeqNum+1, ver.SeqNum, "waiter must not lower the stored seqnum")
	s.Require().Equal("99.1.0", ver.MainVersion)
}

func (s *UpgradeSuite) tableExists(table string) bool {
	var exists bool
	s.Require().NoError(s.gormDB.WithContext(s.ctx).Raw("SELECT to_regclass(?) IS NOT NULL", table).Scan(&exists).Error)
	return exists
}

func (s *UpgradeSuite) TestCompatibilityGate() {
	for name, tc := range map[string]struct {
		source string
		held   bool
	}{
		"old same sequence":  {source: "99.0.0"},
		"old with lock held": {source: "99.0.0", held: true},
		"unknown source":     {source: ""},
	} {
		s.Run(name, func() {
			s.setDBVersion(pkgMigrations.CurrentDBVersionSeqNum(), tc.source)
			before, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
			s.Require().NoError(err)
			if tc.held {
				acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
				s.Require().NoError(err)
				s.Require().True(acquired)
				defer release()
			}
			err = upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source)
			var rejected *pkgMigrations.CompatibilityError
			s.Require().ErrorAs(err, &rejected)
			after, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
			s.Require().NoError(err)
			s.Equal(before, after)
			s.False(s.gormDB.Migrator().HasTable("clusters"))
		})
	}
}

func (s *UpgradeSuite) TestCompatibilityRecheckedUnderLock() {
	s.setDBVersion(pkgMigrations.CurrentDBVersionSeqNum(), "99.1.0")
	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired)
	defer release()
	// Simulate a metadata change after the initial read but before the locked read.
	s.setDBVersion(pkgMigrations.CurrentDBVersionSeqNum(), "99.0.0")
	err = upgradeWithLock(s.ctx, s.pool, s.gormDB, s.source)
	s.Require().ErrorContains(err, "99.0")
	s.False(s.gormDB.Migrator().HasTable("clusters"))
}

func (s *UpgradeSuite) TestUnsafeUpgradeOverride() {
	s.T().Setenv("ROX_UNSAFE_ALLOW_UNSUPPORTED_UPGRADE", "true")
	s.setDBVersion(pkgMigrations.CurrentDBVersionSeqNum(), "")
	s.Require().NoError(upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source))
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Equal("99.4.0", ver.MainVersion)
	s.Equal(220, ver.MinimumSeqNum)
}

func (s *UpgradeSuite) TestOverrideCannotBypassMissingMigrations() {
	s.T().Setenv("ROX_UNSAFE_ALLOW_UNSUPPORTED_UPGRADE", "true")
	s.setDBVersion(199, "99.0.0")
	s.Require().ErrorContains(upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source), "no migration found")
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Equal(199, ver.SeqNum)
	s.False(s.gormDB.Migrator().HasTable("clusters"))
	acquired, release, err := lock.TryAcquireMigrationLock(s.ctx, s.pool)
	s.Require().NoError(err)
	s.Require().True(acquired)
	release()
}

func (s *UpgradeSuite) TestSchemaFailureDoesNotPublishTargetVersion() {
	s.setDBVersion(pkgMigrations.CurrentDBVersionSeqNum(), "99.1.0")
	s.Require().PanicsWithValue("schema failure", func() {
		_ = upgradeWithLockAndSchema(s.ctx, s.pool, s.gormDB, s.source, func(context.Context, *gorm.DB) {
			panic("schema failure")
		})
	})
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Equal("99.1.0", ver.MainVersion)
}

func (s *UpgradeSuite) TestInterruptedFreshInstallRemainsFresh() {
	s.Require().PanicsWithValue("interrupted schema setup", func() {
		_ = upgradeWithLockAndSchema(s.ctx, s.pool, s.gormDB, s.source, func(ctx context.Context, db *gorm.DB) {
			s.Require().NoError(db.WithContext(ctx).Exec("CREATE TABLE partial_install (id integer)").Error)
			panic("interrupted schema setup")
		})
	})
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Zero(ver.SeqNum)
	s.False(s.gormDB.Migrator().HasTable("partial_install"))
}

func (s *UpgradeSuite) TestRollbackPreservesMinimumSequence() {
	migVer.SetVersion(s.ctx, s.gormDB, &storage.Version{
		Version: "99.5.0", SeqNum: int32(pkgMigrations.CurrentDBVersionSeqNum() + 1), MinSeqNum: 225,
	}, true)
	s.Require().NoError(upgradeAcquireLock(s.ctx, s.pool, s.gormDB, s.source))
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Equal(pkgMigrations.CurrentDBVersionSeqNum()+1, ver.SeqNum)
	s.Equal("99.5.0", ver.MainVersion)
	s.Equal(225, ver.MinimumSeqNum, "rollback must not reopen an unsafe older rollback path")
}

func (s *UpgradeSuite) TestMissingMetadataInitializesAsFresh() {
	s.T().Setenv("ROX_UNSAFE_ALLOW_UNSUPPORTED_UPGRADE", "false")
	s.Require().NoError(s.gormDB.Exec("CREATE TABLE existing_data (id integer)").Error)
	applySchemas := func(ctx context.Context, db *gorm.DB) {
		pkgSchema.ApplySchemaForTable(ctx, db, pkgSchema.VersionsSchema.Table)
	}
	s.Require().NoError(upgradeWithLockAndSchema(s.ctx, s.pool, s.gormDB, s.source, applySchemas))
	ver, err := migVer.ReadVersionGormDB(s.ctx, s.gormDB)
	s.Require().NoError(err)
	s.Equal("99.4.0", ver.MainVersion)
	s.Equal(pkgMigrations.CurrentDBVersionSeqNum(), ver.SeqNum)
	s.Equal(220, ver.MinimumSeqNum)
	s.True(s.gormDB.Migrator().HasTable("existing_data"))
}
