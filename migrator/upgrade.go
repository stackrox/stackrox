package main

import (
	"cmp"
	"context"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/migrator/lock"
	"github.com/stackrox/rox/migrator/log"
	"github.com/stackrox/rox/migrator/postgreshelper"
	"github.com/stackrox/rox/migrator/runner"
	"github.com/stackrox/rox/migrator/types"
	migVer "github.com/stackrox/rox/migrator/version"
	pkgMigrations "github.com/stackrox/rox/pkg/migrations"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgconfig"
	pkgSchema "github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/version"
	"gorm.io/gorm"
)

// lockAcquireTimeout bounds waiting for the lock, not holding it. A holder
// that never releases must fail this pod visibly rather than hang startup;
// the pod restarts and waits again.
const lockAcquireTimeout = 30 * time.Second

func upgrade(dbClone string) error {
	var gormDB *gorm.DB
	var pgPool postgres.DB
	var err error
	if pgconfig.IsExternalDatabase() {
		pgPool, gormDB, err = postgreshelper.GetConnections()
	} else {
		pgPool, gormDB, err = postgreshelper.Load(dbClone)
	}
	if err != nil {
		return errors.Wrap(err, "failed to connect to postgres DB")
	}
	// Close when needed
	defer postgreshelper.Close()

	return upgradeAcquireLock(context.Background(), pgPool, gormDB, dbClone)
}

// upgradeAcquireLock runs the logic to acquire the migration lock
// and run the upgrade if successfully locked
func upgradeAcquireLock(ctx context.Context, pgPool postgres.DB, gormDB *gorm.DB, dbClone string) error {
	return upgradeAcquireLockWith(ctx, pgPool, gormDB, dbClone, lock.AcquireMigrationLock)
}

func upgradeAcquireLockWith(ctx context.Context, pgPool postgres.DB, gormDB *gorm.DB, dbClone string,
	acquireLock func(context.Context, postgres.DB) (func(), error)) error {
	ctx = sac.WithAllAccess(ctx)
	ver, err := migVer.ReadVersionGormDB(ctx, gormDB)
	if err != nil {
		return errors.Wrap(err, "failed to get version from the database")
	}
	if err := migVer.CheckCompatibility(ver); err != nil {
		return errors.Wrap(err, "checking database compatibility before migration")
	}

	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()

	// Try to acquire the advisory lock without blocking.
	acquired, release, err := lock.TryAcquireMigrationLock(ctx, pgPool)
	if err != nil {
		return errors.Wrap(err, "failed to try migration advisory lock")
	}

	if acquired {
		defer release()
		return upgradeWithLock(ctx, pgPool, gormDB, dbClone)
	}

	log.WriteToStderrf(
		"Migration lock held by another instance. DB seqnum = %d, binary seqnum %d.",
		ver.SeqNum, currSeqNum,
	)

	if compareDBToBinary(ver, currSeqNum) >= 0 {
		log.WriteToStderrf("Database already carries this binary's schema (DB %s seqnum %d, binary %s seqnum %d); proceeding without migrations.",
			ver.MainVersion, ver.SeqNum, version.GetMainVersion(), currSeqNum)
		return nil
	}

	// Wait rather than let Central serve writes against columns nobody created
	// yet. Only the acquisition is bounded; migrations then run with the
	// original context, even if they take hours.
	lockCtx, cancel := context.WithTimeout(ctx, lockAcquireTimeout)
	defer cancel()
	release, err = acquireLock(lockCtx, pgPool)
	if err != nil {
		return errors.Wrapf(err, "failed to upgrade DB from %d to %d, could not acquire migration lock", ver.SeqNum, currSeqNum)
	}
	defer release()

	// A peer may have finished while this call waited, including a peer that
	// failed mid-run and left a checkpointed seqnum with its schema pass
	// unfinished. upgradeWithLock re-reads, re-checks compatibility, applies
	// schemas and publishes only when this binary is not behind.
	return upgradeWithLock(ctx, pgPool, gormDB, dbClone)
}

// compareDBToBinary reports whether the database is ahead of (>0), level with
// (0) or behind (<0) this binary. The sequence number alone cannot decide it:
// schema-only column additions bump the main version but not the sequence
// number, so the stored main version breaks the tie. Equality is an exact
// string match, and anything else that is not strictly newer counts as behind:
// CompareVersions reports 0 both for versions it cannot order and for dev
// builds differing only in commit hash, so schemas get applied rather than
// assumed.
func compareDBToBinary(ver *pkgMigrations.MigrationVersion, currSeqNum int) int {
	if ver.SeqNum != currSeqNum {
		return cmp.Compare(ver.SeqNum, currSeqNum)
	}
	if ver.MainVersion == version.GetMainVersion() {
		return 0
	}
	if version.CompareVersions(ver.MainVersion, version.GetMainVersion()) > 0 {
		return 1
	}
	return -1
}

// upgradeWithLock runs migrations and schema application while holding the
// advisory lock.
func upgradeWithLock(ctx context.Context, pgPool postgres.DB, gormDB *gorm.DB, dbClone string) error {
	return upgradeWithLockAndSchema(ctx, pgPool, gormDB, dbClone, pkgSchema.ApplyAllSchemas)
}

func upgradeWithLockAndSchema(ctx context.Context, pgPool postgres.DB, gormDB *gorm.DB, dbClone string, applySchemas func(context.Context, *gorm.DB)) error {
	// Re-read the version after acquiring the lock. Another instance may have
	// completed migrations between the first read and the acquisition of the lock.
	ver, err := migVer.ReadVersionGormDB(ctx, gormDB)
	if err != nil {
		return errors.Wrap(err, "failed to re-read version from the database after acquiring lock")
	}
	if err := migVer.CheckCompatibility(ver); err != nil {
		return errors.Wrap(err, "checking database compatibility before migration")
	}

	// Missing version metadata is treated as a fresh installation, even if data exists.
	if ver.SeqNum == 0 && ver.MainVersion == "0" {
		log.WriteToStderr("No version metadata; treating database as a fresh installation and skipping migrations.")
		// Initialize schema and version metadata atomically.
		err := gormDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			applySchemas(ctx, tx)
			return migVer.SetCurrentVersion(ctx, tx)
		})
		return errors.Wrap(err, "initializing fresh database schema and version")
	}
	log.WriteToStderrf("version for %q is %v", dbClone, ver)
	// Metadata schema initialization is allowed only after compatibility approval.
	pkgSchema.ApplySchemaForTable(ctx, gormDB, pkgSchema.VersionsSchema.Table)

	databases := &types.Databases{
		GormDB:     gormDB,
		PostgresDB: pgPool,
	}

	if err := runner.Run(databases); err != nil {
		return errors.Wrap(err, "migrations failed")
	}

	applySchemas(ctx, gormDB)

	// Schemas are applied either way: a peer that failed mid-run leaves its
	// checkpointed seqnum above this binary's with its schema pass unfinished.
	// Publishing is what must be skipped, since it would move the stored
	// metadata back to this older binary.
	if compareDBToBinary(ver, pkgMigrations.CurrentDBVersionSeqNum()) > 0 {
		log.WriteToStderrf("Database %s seqnum %d is ahead of binary %s seqnum %d; leaving the stored version in place.",
			ver.MainVersion, ver.SeqNum, version.GetMainVersion(), pkgMigrations.CurrentDBVersionSeqNum())
		return nil
	}
	return errors.Wrap(runner.UpdateToCurrentVersion(databases), "publishing completed migration version")
}
