//go:build sql_integration

package resolvers

import (
	"fmt"
	"testing"

	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	imageutils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestDistroTupleSelectionOrder(t *testing.T) {
	t.Setenv(features.FlattenImageData.EnvVar(), "true")
	ctx := SetAuthorizerOverride(sac.WithAllAccess(t.Context()), allow.Anonymous())
	db := SetupTestPostgresConn(t)
	ctrl := gomock.NewController(t)
	images := CreateTestImageV2Datastore(t, db, ctrl)
	view := imagecve.NewCVEView(db.DB)
	const advisoryCVE, exploitCVE = "CVE-2026-1001", "CVE-2026-1002"

	for _, i := range []int{2, 0, 1} {
		remote := fmt.Sprintf("order/image-%d", i)
		advisory := &storage.EmbeddedVulnerability{Cve: advisoryCVE, Summary: "First advisory"}
		exploit := &storage.EmbeddedVulnerability{Cve: exploitCVE, Epss: &storage.EPSS{EpssProbability: 0.875}}
		if i == 1 {
			advisory.Summary = "Another advisory"
			exploit.Exploit = &storage.Exploit{KnownRansomwareCampaignUse: "Known"}
		}
		img := imageutils.ConvertToV2(&storage.Image{
			Id:   fmt.Sprintf("sha256:%064x", i+1),
			Name: &storage.ImageName{Registry: "example.com", Remote: remote, Tag: "one", FullName: "example.com/" + remote + ":one"},
			Scan: &storage.ImageScan{OperatingSystem: "rhel:9", Components: []*storage.EmbeddedImageScanComponent{
				{Name: "package", Version: "1", Vulns: []*storage.EmbeddedVulnerability{advisory, exploit}},
			}},
		})
		require.NoError(t, images.UpsertImage(ctx, img))
	}

	for _, cve := range []string{advisoryCVE, exploitCVE} {
		t.Run(cve, func(t *testing.T) {
			q := occurrenceQueryWithScope(cve, nil)
			rows, err := view.GetDistroOccurrences(ctx, q)
			require.NoError(t, err)
			require.Len(t, rows, 3)
			ids := idsFromOccurrences(rows)
			require.IsIncreasing(t, ids)

			tuples := distinctDistroTuples(rows)
			require.Len(t, tuples, 2)
			require.Equal(t, ids[0], tuples[0].Vuln.GetId())

			q.Pagination.Limit = 1
			rows, err = view.GetDistroOccurrences(ctx, q)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, ids[0], rows[0].Vuln.GetId())
			require.Equal(t, cve, rows[0].Vuln.GetCveBaseInfo().GetCve())
			require.Equal(t, "rhel:9", rows[0].OperatingSystem)
		})
	}
}

func idsFromOccurrences(rows []imagecve.DistroOccurrence) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.Vuln.GetId())
	}
	return ids
}
