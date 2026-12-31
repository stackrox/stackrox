package main

import (
	"testing"

	pkgMigrations "github.com/stackrox/rox/pkg/migrations"
	"github.com/stackrox/rox/pkg/version"
	versiontest "github.com/stackrox/rox/pkg/version/testutils"
	"github.com/stretchr/testify/assert"
)

func TestCompareDBToBinary(t *testing.T) {
	currSeqNum := pkgMigrations.CurrentDBVersionSeqNum()
	for name, tc := range map[string]struct {
		binaryVersion string
		ver           pkgMigrations.MigrationVersion
		want          int
	}{
		"5.1.0 pod during a rolling upgrade to 5.2.0": {
			ver:  pkgMigrations.MigrationVersion{SeqNum: currSeqNum + 1, MainVersion: "5.2.0"},
			want: 1,
		},
		"5.1.0 pod upgrading a 5.0.4 database": {
			ver:  pkgMigrations.MigrationVersion{SeqNum: currSeqNum - 1, MainVersion: "5.0.4"},
			want: -1,
		},
		"5.1.0 pod restarting against its own database": {
			ver:  pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.0"},
			want: 0,
		},
		"5.1.0 pod rolling back from a 5.1.1 z-stream": {
			ver:  pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.1"},
			want: 1,
		},
		"5.1.1 z-stream adding a column over 5.1.0": {
			binaryVersion: "5.1.1",
			ver:           pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.0"},
			want:          -1,
		},
		"4.7.0 upgrade over 4.6.3, which shares its sequence": {
			// 4.6 and 4.7 both sit at sequence 209, so only the main version
			// shows that 4.7 columns may be missing.
			binaryVersion: "4.7.0",
			ver:           pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "4.6.3"},
			want:          -1,
		},
		"5.1.0 release over its own release candidate": {
			ver:  pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.0-rc.1"},
			want: -1,
		},
		"dev build restarting against its own database": {
			binaryVersion: "5.1.x-978-gd97da30250",
			ver:           pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.x-978-gd97da30250"},
			want:          0,
		},
		"dev build over another branch at the same commit depth": {
			// CompareVersions orders these equal; a differing commit is a
			// different schema, so the schema must still be applied.
			binaryVersion: "5.1.x-978-gd97da30250",
			ver:           pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.x-978-g12b0aad000"},
			want:          -1,
		},
		"dirty dev build over its clean build": {
			binaryVersion: "5.1.x-978-gd97da30250-dirty",
			ver:           pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.x-978-gd97da30250"},
			want:          -1,
		},
		"dev build over the 5.1.0 release it branched from": {
			binaryVersion: "5.1.x-978-gd97da30250",
			ver:           pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "5.1.0"},
			want:          -1,
		},
		"database version that cannot be parsed": {
			ver:  pkgMigrations.MigrationVersion{SeqNum: currSeqNum, MainVersion: "unknown"},
			want: -1,
		},
		"fresh installation": {
			ver:  pkgMigrations.MigrationVersion{MainVersion: "0"},
			want: -1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			oldVersion := version.GetMainVersion()
			t.Cleanup(func() { versiontest.SetMainVersion(t, oldVersion) })
			binaryVersion := tc.binaryVersion
			if binaryVersion == "" {
				binaryVersion = "5.1.0"
			}
			versiontest.SetMainVersion(t, binaryVersion)

			assert.Equal(t, tc.want, compareDBToBinary(&tc.ver, currSeqNum))
		})
	}
}
