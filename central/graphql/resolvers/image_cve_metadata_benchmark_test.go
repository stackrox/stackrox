//go:build sql_integration

package resolvers

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stackrox/rox/central/graphql/resolvers/loaders"
	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	imageutils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/postgres/pgtest/conn"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// Keep the selection set in sync with imageCveMetadataQuery in ImageCvePage.tsx.
const benchImageMetadataQuery = `query getImageCveMetadata($cve: String!) {
    imageCVE(cve: $cve) {
        cve firstDiscoveredInSystem publishedOn
        distroTuples { summary link operatingSystem
            cveBaseInfo { epss { epssProbability } exploit { knownRansomwareCampaignUse } }
        }
    }
}`

type metadataQueryCounterKey struct{}
type metadataBenchmarkDB struct{ postgres.DB }

func countMetadataQuery(ctx context.Context) {
	if n, ok := ctx.Value(metadataQueryCounterKey{}).(*atomic.Int64); ok {
		n.Add(1)
	}
}

func (db metadataBenchmarkDB) Query(ctx context.Context, sql string, args ...any) (*postgres.Rows, error) {
	countMetadataQuery(ctx)
	return db.DB.Query(ctx, sql, args...)
}

func (db metadataBenchmarkDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	countMetadataQuery(ctx)
	return db.DB.QueryRow(ctx, sql, args...)
}

func BenchmarkImageCVEMetadata(b *testing.B) {
	b.Setenv(features.FlattenImageData.EnvVar(), "true")
	ctx := SetAuthorizerOverride(sac.WithAllAccess(b.Context()), allow.Anonymous())
	testDB := SetupTestPostgresConn(b)
	ctrl := gomock.NewController(b)
	images := CreateTestImageV2Datastore(b, testDB, ctrl)
	// Exercise a singleton, a small batch, and the 507 occurrences of CVE-2026-27456 in the reference dataset.
	counts := []int{1, 32, 507}
	const distroCount = 3
	for _, count := range counts {
		cve := fmt.Sprintf("CVE-2026-%04d", count)
		for distro := range min(distroCount, count) {
			name := fmt.Sprintf("bench/metadata-%d-%d", count, distro)
			img := &storage.Image{
				Id: fmt.Sprintf("sha256:%064x", count*10+distro),
				Name: &storage.ImageName{
					Registry: "example.com",
					Remote:   name,
					Tag:      "latest",
					FullName: "example.com/" + name + ":latest",
				},
				Scan: &storage.ImageScan{OperatingSystem: fmt.Sprintf("rhel:%d", 8+distro)},
			}
			for i := distro; i < count; i += distroCount {
				img.Scan.Components = append(img.Scan.Components, &storage.EmbeddedImageScanComponent{
					Name:    fmt.Sprintf("package-%d", i),
					Version: "1.0",
					Vulns: []*storage.EmbeddedVulnerability{{
						Cve:     cve,
						Link:    "https://example.com/" + cve,
						Summary: "A benchmark advisory for the affected component.",
						Cvss:    7.5,
						Epss:    &storage.EPSS{EpssProbability: 0.125},
					}},
				})
			}
			require.NoError(b, images.UpsertImage(ctx, imageutils.ConvertToV2(img)))
		}
	}

	_, err := testDB.DB.Exec(ctx, "ANALYZE image_cves_v2, image_component_v2, images_v2")
	require.NoError(b, err)

	// pgtest's setup pool has a single connection. Allow concurrent GraphQL field reads.
	dsn := conn.GetConnectionStringWithDatabaseName(b, testDB.DB.Config().ConnConfig.Database)
	pool, err := postgres.Connect(ctx, dsn+" pool_max_conns=10")
	require.NoError(b, err)
	b.Cleanup(pool.Close)

	db := metadataBenchmarkDB{pool}
	readDB := &pgtest.TestPostgres{DB: db}
	_, schema := SetupTestResolver(b, imagecve.NewCVEView(db),
		CreateTestImageCVEV2Datastore(b, readDB), CreateTestImageComponentV2Datastore(b, readDB, ctrl))

	for _, count := range counts {
		b.Run(fmt.Sprintf("occurrences=%d", count), func(b *testing.B) {
			cve := fmt.Sprintf("CVE-2026-%04d", count)
			vars := map[string]any{"cve": cve}

			// Validate one fresh request and collect structural metrics outside the timed loop.
			var queries atomic.Int64
			counted := context.WithValue(ctx, metadataQueryCounterKey{}, &queries)
			response := schema.Exec(loaders.WithLoaderContext(counted), benchImageMetadataQuery, "getImageCveMetadata", vars)
			require.Empty(b, response.Errors)

			var data struct {
				ImageCVE struct {
					CVE          string
					DistroTuples []struct{ OperatingSystem, Link, Summary string }
				}
			}
			require.NoError(b, json.Unmarshal(response.Data, &data))
			require.Equal(b, cve, data.ImageCVE.CVE)
			systems := make(map[string]bool)
			for _, tuple := range data.ImageCVE.DistroTuples {
				require.NotEmpty(b, tuple.Summary)
				require.Equal(b, "https://example.com/"+cve, tuple.Link)
				systems[tuple.OperatingSystem] = true
			}
			require.Len(b, systems, min(distroCount, count))
			for i := range min(distroCount, count) {
				require.True(b, systems[fmt.Sprintf("rhel:%d", 8+i)])
			}

			b.ReportAllocs()
			for b.Loop() {
				result := schema.Exec(loaders.WithLoaderContext(ctx), benchImageMetadataQuery, "getImageCveMetadata", vars)
				if len(result.Errors) > 0 {
					b.Fatal(result.Errors)
				}
			}

			b.ReportMetric(float64(queries.Load()), "queries/op")
			b.ReportMetric(float64(len(data.ImageCVE.DistroTuples)), "tuples/op")
			b.ReportMetric(float64(len(response.Data)), "response-B/op")
		})
	}
}
