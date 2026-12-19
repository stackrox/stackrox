//go:build sql_integration

package resolvers

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	imageutils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestDistroTupleSelectionOrder(t *testing.T) {
	t.Setenv(features.FlattenImageData.EnvVar(), "true")
	ctx := SetAuthorizerOverride(sac.WithAllAccess(t.Context()), allow.Anonymous())
	db := SetupTestPostgresConn(t)
	ctrl := gomock.NewController(t)
	images := CreateTestImageV2Datastore(t, db, ctrl)
	cves := CreateTestImageCVEV2Datastore(t, db)
	view := imagecve.NewCVEView(db.DB)
	const advisoryCVE, exploitCVE = "CVE-2026-1001", "CVE-2026-1002"

	for i := range 3 {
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
			rows, err := view.GetDistroOccurrences(ctx, occurrenceQueryWithScope(cve, nil))
			require.NoError(t, err)
			require.Len(t, rows, 3)
			received := idsFromOccurrences(rows)
			ids := slices.Clone(received)
			slices.Sort(ids)
			// The original resolver passed the parent's distinct IDs to the CVE loader.
			matches, err := cves.Search(ctx, search.NewQueryBuilder().AddExactMatches(search.CVEID, ids...).ProtoQuery())
			require.NoError(t, err)
			require.Equal(t, search.ResultsToIDs(matches), received)

			tuples := distinctDistroTuples(rows)
			require.Len(t, tuples, 2)
			require.Equal(t, matches[0].ID, tuples[0].Vuln.GetId())
		})
	}

	t.Run("each CVE can return a partial result", func(t *testing.T) {
		for _, cve := range []string{advisoryCVE, exploitCVE} {
			q := occurrenceQueryWithScope(cve, nil)
			q.Pagination.Limit = 1
			rows, err := view.GetDistroOccurrences(ctx, q)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, cve, rows[0].Vuln.GetCveBaseInfo().GetCve())
			require.Equal(t, "rhel:9", rows[0].OperatingSystem)
		}
	})
}

func idsFromOccurrences(rows []imagecve.DistroOccurrence) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.Vuln.GetId())
	}
	return ids
}
