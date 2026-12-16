//go:build sql_integration

package resolvers

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stackrox/rox/central/graphql/resolvers/loaders"
	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	imageutils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/sac/testconsts"
	"github.com/stackrox/rox/pkg/sac/testutils"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestImageCVERisk(t *testing.T) {
	t.Setenv(features.FlattenImageData.EnvVar(), "true")
	ctx := SetAuthorizerOverride(sac.WithAllAccess(t.Context()), allow.Anonymous())
	db := SetupTestPostgresConn(t)
	ctrl := gomock.NewController(t)
	images := CreateTestImageV2Datastore(t, db, ctrl)
	deployments := CreateTestDeploymentDatastoreWithImageV2(t, db, ctrl, images)
	view := imagecve.NewCVEView(db.DB)
	_, schema := SetupTestResolver(t, view)

	const cve = "CVE-2026-1234"
	for i, vulns := range [][]*storage.EmbeddedVulnerability{
		{{Cve: cve, Epss: &storage.EPSS{EpssProbability: 0.875}}, {Cve: "CVE-2026-0000", Epss: &storage.EPSS{}}},
		{{Cve: cve, Epss: &storage.EPSS{EpssProbability: 0.125}, Exploit: &storage.Exploit{KnownRansomwareCampaignUse: "Known"}}, {Cve: "CVE-2026-9999", Exploit: &storage.Exploit{KnownRansomwareCampaignUse: "Unknown"}}},
	} {
		name := fmt.Sprintf("risk/image-%d", i)
		img := imageutils.ConvertToV2(&storage.Image{
			Id:   fmt.Sprintf("sha256:%064x", i+1),
			Name: &storage.ImageName{Registry: "example.com", Remote: name, Tag: "latest", FullName: "example.com/" + name + ":latest"},
			Scan: &storage.ImageScan{OperatingSystem: "rhel:9", Components: []*storage.EmbeddedImageScanComponent{
				{Name: "package", Version: "1", Vulns: vulns},
			}},
		})
		require.NoError(t, images.UpsertImage(ctx, img))
		if i == 1 {
			require.NoError(t, deployments.UpsertDeployment(ctx, fixtures.GetDeploymentWithImageV2(testconsts.Cluster1, testconsts.NamespaceA, img)))
		}
	}

	const query = `{
		header: imageCVE(cve:"CVE-2026-1234") {
			risk { ...riskFields }
			distroTuples { cveBaseInfo { epss { epssProbability } exploit {knownRansomwareCampaignUse} } }
		}
		inactive: imageCVEs(query:"Platform Component:-+CVE:CVE-2026-1234") {
			affectedImageCount risk { ...riskFields }
			distroTuples { cveBaseInfo { epss { epssProbability } exploit {knownRansomwareCampaignUse} } }
		}
		zero: imageCVE(cve:"CVE-2026-0000") {risk {epssProbability}}
		missing: imageCVE(cve:"CVE-2026-9999") {risk { ...riskFields }}
	} fragment riskFields on ImageCVERisk { epssProbability hasKnownExploit hasKnownRansomwareCampaign }`
	result := schema.Exec(loaders.WithLoaderContext(ctx), query, "", nil)
	require.Empty(t, result.Errors)
	const risk = `{"epssProbability":0.875,"hasKnownExploit":true,"hasKnownRansomwareCampaign":true}`
	const high = `{"cveBaseInfo":{"epss":{"epssProbability":0.875},"exploit":null}}`
	const known = `{"cveBaseInfo":{"epss":{"epssProbability":0.125},"exploit":{"knownRansomwareCampaignUse":"Known"}}}`
	var data struct {
		Header struct {
			Risk         json.RawMessage
			DistroTuples []map[string]any
		}
		Inactive, Zero, Missing json.RawMessage
	}
	require.NoError(t, json.Unmarshal(result.Data, &data))
	var expectedTuples []map[string]any
	require.NoError(t, json.Unmarshal([]byte(`[`+high+`,`+known+`]`), &expectedTuples))
	require.ElementsMatch(t, expectedTuples, data.Header.DistroTuples)
	require.JSONEq(t, risk, string(data.Header.Risk))
	require.JSONEq(t, `[{"affectedImageCount":1,"risk":`+risk+`,"distroTuples":[`+high+`]}]`, string(data.Inactive))
	require.JSONEq(t, `{"risk":{"epssProbability":0}}`, string(data.Zero))
	require.JSONEq(t, `{"risk":{"epssProbability":null,"hasKnownExploit":true,"hasKnownRansomwareCampaign":false}}`, string(data.Missing))

	// A pre-existing row may have no projected exploit flags. Its protobuf still carries them.
	_, err := db.DB.Exec(ctx, "UPDATE image_cves_v2 SET cvebaseinfo_cisakev = NULL, cvebaseinfo_knownransomwarecampaign = NULL WHERE cvebaseinfo_cve = $1 AND cvebaseinfo_cisakev", cve)
	require.NoError(t, err)
	legacy := schema.Exec(loaders.WithLoaderContext(ctx), query, "", nil)
	require.Empty(t, legacy.Errors)
	require.JSONEq(t, string(result.Data), string(legacy.Data))

	// This caller can read the deployed image only. The higher EPSS on the inactive image is private.
	scopes := testutils.GetNamespaceScopedTestContexts(t.Context(), t, resources.Image)
	risks, err := view.GetRisk(scopes[testutils.Cluster1NamespaceAReadWriteCtx], []string{cve})
	require.NoError(t, err)
	require.Equal(t, new(0.125), risks[cve].EPSSProbability())
	require.True(t, risks[cve].HasKnownRansomwareCampaign())
}
