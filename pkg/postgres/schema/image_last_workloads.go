package schema

import (
	"time"

	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/walker"
)

const (
	// ImageLastWorkloadsTableName is the Postgres table storing the last known workload per image.
	ImageLastWorkloadsTableName = "image_last_workloads"
)

// ImageLastWorkloads is the GORM model for image_last_workloads (at most one row per image_id_v2).
type ImageLastWorkloads struct {
	ImageIDV2    string    `gorm:"column:image_id_v2;type:varchar;primaryKey"`
	WorkloadName string    `gorm:"column:workload_name;type:varchar;not null"`
	WorkloadID   *string   `gorm:"column:workload_id;type:uuid"`
	WorkloadType string    `gorm:"column:workload_type;type:varchar;not null"`
	Namespace    string    `gorm:"column:namespace;type:varchar;not null"`
	Cluster      string    `gorm:"column:cluster;type:varchar;not null"`
	RemovedAt    time.Time `gorm:"column:removed_at;type:timestamp;not null"`
}

// CreateTableImageLastWorkloadsStmt registers image_last_workloads for GORM AutoMigrate.
var CreateTableImageLastWorkloadsStmt = &postgres.CreateStmts{
	GormModel: (*ImageLastWorkloads)(nil),
	Children:  []*postgres.CreateStmts{},
}

func init() {
	RegisterTable(&walker.Schema{
		Table: ImageLastWorkloadsTableName,
		Type:  "ImageLastWorkloads",
	}, CreateTableImageLastWorkloadsStmt)
}
