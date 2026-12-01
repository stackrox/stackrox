package schema

import (
	"github.com/stackrox/rox/pkg/postgres"
)

// The CVE count queries filter on severity, state, and isfixable and aggregate
// cvebaseinfo_cve. Without cvebaseinfo_cve in the index every matching row
// requires a heap fetch, which dominates the count latency on large datasets.
//
// cvebaseinfo_cve is part of the shared CVEInfo message, so it cannot be
// tagged with an index in the proto without also applying the same
// schema-global index name to node_cves, cluster_cves, and
// virtual_machine_cvev2. This index is therefore appended here, outside the
// generated bindings, and is created by the background index reconciler after
// startup (and on fresh installations).
func init() {
	CreateTableImageCvesV2Stmt.Indexes = append(CreateTableImageCvesV2Stmt.Indexes,
		&postgres.IndexDefinition{
			Name:      "imagecvesv2_severity_state_isfixable_cve_imageidv2",
			CreateSQL: "CREATE INDEX CONCURRENTLY IF NOT EXISTS imagecvesv2_severity_state_isfixable_cve_imageidv2 ON image_cves_v2 USING btree (severity, state, isfixable, cvebaseinfo_cve, imageidv2)",
		},
	)
}
