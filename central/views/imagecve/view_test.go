//go:build sql_integration

package imagecve

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	imageCVEV2DS "github.com/stackrox/rox/central/cve/image/v2/datastore"
	deploymentDS "github.com/stackrox/rox/central/deployment/datastore"
	imageDS "github.com/stackrox/rox/central/image/datastore"
	imageComponentV2DS "github.com/stackrox/rox/central/imagecomponent/v2/datastore"
	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	"github.com/stackrox/rox/central/views"
	"github.com/stackrox/rox/central/views/common"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/cve"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/fixtures"
	imageSamples "github.com/stackrox/rox/pkg/fixtures/image"
	imageUtils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/sac/testconsts"
	"github.com/stackrox/rox/pkg/sac/testutils"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/postgres/aggregatefunc"
	"github.com/stackrox/rox/pkg/search/scoped"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// testImage is satisfied by both *storage.Image and *storage.ImageV2.
type testImage interface {
	GetId() string
	GetName() *storage.ImageName
	GetScan() *storage.ImageScan
}

type testCase struct {
	desc           string
	ctx            context.Context
	q              *v1.Query
	matchFilter    *filterImpl
	less           lessFunc
	readOptions    views.ReadOptions
	expectedErr    string
	skipCountTests bool
	testOrder      bool
}

type imageIDsPaginationTestCase struct {
	desc string
	q    *v1.Query
	less lessFuncForImages
}

type lessFunc func(records []*imageCVECoreResponse) func(i, j int) bool
type lessFuncForImages func(records []testImage) func(i, j int) bool

type filterImpl struct {
	matchImage func(image testImage) bool
	matchVuln  func(vuln *storage.EmbeddedVulnerability) bool
}

func matchAllFilter() *filterImpl {
	return &filterImpl{
		matchImage: func(_ testImage) bool {
			return true
		},
		matchVuln: func(_ *storage.EmbeddedVulnerability) bool {
			return true
		},
	}
}

func matchNoneFilter() *filterImpl {
	return &filterImpl{
		matchImage: func(_ testImage) bool {
			return false
		},
		matchVuln: func(_ *storage.EmbeddedVulnerability) bool {
			return false
		},
	}
}

func (f *filterImpl) withImageFilter(fn func(image testImage) bool) *filterImpl {
	f.matchImage = fn
	return f
}

func (f *filterImpl) withVulnFilter(fn func(vuln *storage.EmbeddedVulnerability) bool) *filterImpl {
	f.matchVuln = fn
	return f
}

func TestImageCVEView(t *testing.T) {
	suite.Run(t, new(ImageCVEViewTestSuite))
}

type ImageCVEViewTestSuite struct {
	suite.Suite

	testDB   *pgtest.TestPostgres
	cveView  CveView
	suiteCtx context.Context

	testImages              []testImage
	testImagesToDeployments map[string][]*storage.Deployment

	componentDatastore imageComponentV2DS.DataStore
	cveDatastore       imageCVEV2DS.DataStore
}

func (s *ImageCVEViewTestSuite) SetupSuite() {
	s.suiteCtx = sac.WithAllAccess(context.Background())
	ctx := s.suiteCtx
	s.testDB = pgtest.ForT(s.T())

	// Initialize the datastores.
	deploymentStore, err := deploymentDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Require().NoError(err)
	s.componentDatastore = imageComponentV2DS.GetTestPostgresDataStore(s.T(), s.testDB)
	s.cveDatastore = imageCVEV2DS.GetTestPostgresDataStore(s.T(), s.testDB)

	// setCVSSMetrics sets NVD CVSS metrics on all vulns in an image scan.
	setCVSSMetrics := func(scan *storage.ImageScan) {
		for _, component := range scan.GetComponents() {
			for _, vuln := range component.GetVulns() {
				vuln.CvssMetrics = []*storage.CVSSScore{{
					Source: storage.Source_SOURCE_NVD,
					CvssScore: &storage.CVSSScore_Cvssv3{
						Cvssv3: &storage.CVSSV3{Score: 10},
					},
				}}
				vuln.NvdCvss = 10
			}
		}
	}

	// Upsert images using the appropriate datastore based on feature flag.
	var deployments []*storage.Deployment
	if features.FlattenImageData.Enabled() {
		// Insert a V1 image to verify that V1 rows are excluded from all view queries.
		s.T().Setenv(features.FlattenImageData.EnvVar(), "false")
		v1Store := imageDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
		s.Require().NoError(v1Store.UpsertImage(ctx, fixtures.GetImageSherlockHolmes1()))
		s.T().Setenv(features.FlattenImageData.EnvVar(), "true")

		imageV2Store := imageV2DS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
		imagesV2, err := imageSamples.GetTestImagesV2(s.T())
		s.Require().NoError(err)
		for _, imgV2 := range imagesV2 {
			setCVSSMetrics(imgV2.GetScan())
			s.Require().NoError(imageV2Store.UpsertImage(ctx, imgV2))
		}
		// Verify stored V2 images and use them for expected results.
		for idx, imgV2 := range imagesV2 {
			actual, found, err := imageV2Store.GetImage(ctx, imgV2.GetId())
			s.Require().NoError(err)
			s.Require().True(found)
			imagesV2[idx] = actual
		}
		s.testImages = make([]testImage, len(imagesV2))
		for i, img := range imagesV2 {
			s.testImages[i] = img
		}
		deployments = []*storage.Deployment{
			fixtures.GetDeploymentWithImageV2(testconsts.Cluster1, testconsts.NamespaceA, imagesV2[1]),
			fixtures.GetDeploymentWithImageV2(testconsts.Cluster2, testconsts.NamespaceB, imagesV2[1]),
			fixtures.GetDeploymentWithImageV2(testconsts.Cluster2, testconsts.NamespaceB, imagesV2[2]),
		}
	} else {
		imageStore := imageDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
		images, err := imageSamples.GetTestImages(s.T())
		s.Require().NoError(err)
		for _, image := range images {
			setCVSSMetrics(image.GetScan())
			s.Require().NoError(imageStore.UpsertImage(ctx, image))
		}
		// Ensure that the image is stored and constructed as expected.
		for idx, image := range images {
			actual, found, err := imageStore.GetImage(ctx, image.GetId())
			s.Require().NoError(err)
			s.Require().True(found)

			cloned := actual.CloneVT()
			standardizeImages(image, cloned)
			protoassert.Equal(s.T(), image, cloned)

			images[idx] = actual
		}
		s.testImages = make([]testImage, len(images))
		for i, img := range images {
			s.testImages[i] = img
		}
		deployments = []*storage.Deployment{
			fixtures.GetDeploymentWithImage(testconsts.Cluster1, testconsts.NamespaceA, images[1]),
			fixtures.GetDeploymentWithImage(testconsts.Cluster2, testconsts.NamespaceB, images[1]),
			fixtures.GetDeploymentWithImage(testconsts.Cluster2, testconsts.NamespaceB, images[2]),
		}
	}

	s.cveView = NewCVEView(s.testDB.DB)

	s.Require().Len(s.testImages, 5)
	for _, d := range deployments {
		s.Require().NoError(deploymentStore.UpsertDeployment(ctx, d))
	}

	s.testImagesToDeployments = make(map[string][]*storage.Deployment)
	s.testImagesToDeployments[s.testImages[1].GetId()] = []*storage.Deployment{deployments[0], deployments[1]}
	s.testImagesToDeployments[s.testImages[2].GetId()] = []*storage.Deployment{deployments[2]}
}

// imageScopeCategory returns the search category for image scoping.
func (s *ImageCVEViewTestSuite) imageScopeCategory() v1.SearchCategory {
	if features.FlattenImageData.Enabled() {
		return v1.SearchCategory_IMAGES_V2
	}
	return v1.SearchCategory_IMAGES
}

// imageSearchField returns the search field label for image ID.
func imageSearchField() search.FieldLabel {
	if features.FlattenImageData.Enabled() {
		return search.ImageID
	}
	return search.ImageSHA
}

func incrAffectedImageCount(val *imageCVECoreResponse) {
	if features.FlattenImageData.Enabled() {
		val.AffectedImageCountV2++
	} else {
		val.AffectedImageCount++
	}
}

func (s *ImageCVEViewTestSuite) TestGetImageCVECore() {
	for _, tc := range s.testCases() {
		s.T().Run(tc.desc, func(t *testing.T) {
			s.checkImageCVECore(t, tc)
		})
	}
}

func (s *ImageCVEViewTestSuite) checkImageCVECore(t *testing.T, tc testCase) {
	t.Helper()
	actual, err := s.cveView.Get(sac.WithAllAccess(tc.ctx), tc.q, tc.readOptions)
	if tc.expectedErr != "" {
		assert.ErrorContains(t, err, tc.expectedErr)
		return
	}
	assert.NoError(t, err)

	expected := s.compileExpected(s.testImages, tc.matchFilter, tc.readOptions, tc.less)
	assertResponsesAreEqual(t, expected, actual, tc.testOrder)

	if tc.readOptions.SkipGetAffectedImages || tc.readOptions.SkipGetImagesBySeverity {
		return
	}

	for _, record := range actual {
		// The total count should be equal to aggregation of the all severity counts.
		assert.Equal(t,
			record.GetImagesBySeverity().GetLowSeverityCount().GetTotal()+
				record.GetImagesBySeverity().GetModerateSeverityCount().GetTotal()+
				record.GetImagesBySeverity().GetImportantSeverityCount().GetTotal()+
				record.GetImagesBySeverity().GetCriticalSeverityCount().GetTotal(),
			record.GetAffectedImageCount(),
		)
	}
}

func (s *ImageCVEViewTestSuite) TestGetImageCVECoreSAC() {
	for _, tc := range s.testCases() {
		for key, sacTC := range s.sacTestCases() {
			s.T().Run(fmt.Sprintf("Image %s %s", key, tc.desc), func(t *testing.T) {
				testCtxs := testutils.GetNamespaceScopedTestContexts(tc.ctx, s.T(), resources.Image)
				ctx := testCtxs[key]

				actual, err := s.cveView.Get(ctx, tc.q, tc.readOptions)
				if tc.expectedErr != "" {
					s.ErrorContains(err, tc.expectedErr)
					return
				}
				assert.NoError(t, err)

				// Wrap image filter with sac filter.
				matchFilter := *tc.matchFilter
				baseImageMatchFilter := matchFilter.matchImage
				matchFilter.withImageFilter(func(image testImage) bool {
					if sacTC[image.GetId()] {
						return baseImageMatchFilter(image)
					}
					return false
				})

				expected := s.compileExpected(s.testImages, &matchFilter, tc.readOptions, tc.less)
				assertResponsesAreEqual(t, expected, actual, false)
			})
		}
	}

	// Testing one query against deployment access is sufficient.
	tc := s.testCases()[0]
	s.T().Run(fmt.Sprintf("Deployment read access %s", tc.desc), func(t *testing.T) {
		ctx := sac.WithGlobalAccessScopeChecker(tc.ctx,
			sac.AllowFixedScopes(
				sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
				sac.ResourceScopeKeys(resources.Deployment)))

		actual, err := s.cveView.Get(ctx, tc.q, tc.readOptions)
		if tc.expectedErr != "" {
			s.ErrorContains(err, tc.expectedErr)
			return
		}
		assert.NoError(t, err)
		assert.Equal(t, []CveCore{}, actual)
	})
}

func (s *ImageCVEViewTestSuite) TestDistroOccurrences() {
	const cve = "CVE-2005-2541"
	contexts := testutils.GetNamespaceScopedTestContexts(s.T().Context(), s.T(), resources.Image)
	for name, tc := range map[string]struct {
		access, namespace string
		images            []testImage
	}{
		"unrestricted":        {testutils.UnrestrictedReadCtx, "", s.testImages},
		"namespace predicate": {testutils.UnrestrictedReadCtx, testconsts.NamespaceA, s.testImages[1:2]},
		"restricted access":   {testutils.Cluster1NamespaceAReadWriteCtx, "", s.testImages[1:2]},
		"excluded namespace":  {testutils.Cluster1NamespaceAReadWriteCtx, testconsts.NamespaceB, nil},
		"empty access scope":  {testutils.Cluster1NamespaceBReadWriteCtx, "", nil},
	} {
		s.T().Run(name, func(t *testing.T) {
			q := search.NewQueryBuilder().AddExactMatches(search.CVE, cve)
			if tc.namespace != "" {
				q.AddExactMatches(search.Namespace, tc.namespace)
			}
			rows, err := s.cveView.GetDistroOccurrences(contexts[tc.access], q.ProtoQuery())
			require.NoError(t, err)
			var expected, actual []string
			for _, img := range tc.images {
				for _, comp := range img.GetScan().GetComponents() {
					for _, v := range comp.GetVulns() {
						if v.GetCve() == cve {
							expected = append(expected, img.GetId()+" "+img.GetScan().GetOperatingSystem())
						}
					}
				}
			}
			if len(tc.images) > 0 {
				require.NotEmpty(t, expected)
			}
			seen := make(map[string]bool)
			for _, row := range rows {
				require.Equal(t, cve, row.Vuln.GetCveBaseInfo().GetCve())
				require.False(t, seen[row.Vuln.GetId()])
				seen[row.Vuln.GetId()] = true
				id := row.Vuln.GetImageId()
				if features.FlattenImageData.Enabled() {
					id = row.Vuln.GetImageIdV2()
				}
				actual = append(actual, id+" "+row.OperatingSystem)
			}
			require.ElementsMatch(t, expected, actual)
		})
	}
}

func (s *ImageCVEViewTestSuite) TestGetImageIDs() {
	for _, tc := range s.testCases() {
		s.T().Run(tc.desc, func(t *testing.T) {
			// Such testcases are meant only for Get().
			if tc.expectedErr != "" {
				return
			}

			query := tc.q.CloneVT()
			query.Pagination = nil
			actualAffectedImageIDs, err := s.cveView.GetImageIDs(sac.WithAllAccess(tc.ctx), query)
			assert.NoError(t, err)
			expectedAffectedImages := compileExpectedAffectedImageIDs(s.testImages, tc.matchFilter, nil)
			assert.ElementsMatch(t, expectedAffectedImages, actualAffectedImageIDs)
		})
	}
}

func (s *ImageCVEViewTestSuite) TestGetImageIDsPagination() {
	for _, tc := range s.testCases() {
		// Such testcases are meant only for Get().
		if tc.expectedErr != "" {
			return
		}
		for _, paginationTc := range s.paginationTestCasesForImageIDs() {
			s.T().Run(fmt.Sprintf("%s_;_%s", tc.desc, paginationTc.desc), func(t *testing.T) {
				query := tc.q.CloneVT()
				query.Pagination = paginationTc.q.GetPagination()
				actualAffectedImageIDs, err := s.cveView.GetImageIDs(sac.WithAllAccess(tc.ctx), query)
				assert.NoError(t, err)
				expectedAffectedImages := compileExpectedAffectedImageIDs(s.testImages, tc.matchFilter, paginationTc.less)
				assert.EqualValues(t, expectedAffectedImages, actualAffectedImageIDs)
			})
		}
	}
}

func (s *ImageCVEViewTestSuite) TestGetImageIDsSAC() {
	for _, tc := range s.testCases() {
		for key, sacTC := range s.sacTestCases() {
			s.T().Run(fmt.Sprintf("Image %s %s", key, tc.desc), func(t *testing.T) {
				// Such testcases are meant only for Get().
				if tc.expectedErr != "" {
					return
				}

				testCtxs := testutils.GetNamespaceScopedTestContexts(tc.ctx, s.T(), resources.Image)
				ctx := testCtxs[key]
				query := tc.q.CloneVT()
				query.Pagination = nil
				actualAffectedImageIDs, err := s.cveView.GetImageIDs(ctx, query)
				assert.NoError(t, err)

				// Wrap image filter with sac filter.
				matchFilter := *tc.matchFilter
				baseImageMatchFilter := matchFilter.matchImage
				matchFilter.withImageFilter(func(image testImage) bool {
					if sacTC[image.GetId()] {
						return baseImageMatchFilter(image)
					}
					return false
				})

				expectedAffectedImages := compileExpectedAffectedImageIDs(s.testImages, &matchFilter, nil)
				assert.ElementsMatch(t, expectedAffectedImages, actualAffectedImageIDs)
			})
		}
	}
}

func (s *ImageCVEViewTestSuite) TestGetImageCVECoreWithPagination() {
	for _, paginationTestCase := range s.paginationTestCases() {
		baseTestCases := s.testCases()
		for idx := range baseTestCases {
			tc := &baseTestCases[idx]
			if !tc.readOptions.IsDefault() {
				continue
			}
			applyPaginationProps(tc, paginationTestCase)

			s.T().Run(tc.desc, func(t *testing.T) {
				s.checkImageCVECore(t, *tc)
			})
		}
	}
}

func (s *ImageCVEViewTestSuite) TestCountImageCVECore() {
	for _, tc := range s.testCases() {
		if tc.skipCountTests {
			continue
		}

		s.T().Run(tc.desc, func(t *testing.T) {
			actual, err := s.cveView.Count(sac.WithAllAccess(tc.ctx), tc.q)
			if tc.expectedErr != "" {
				s.ErrorContains(err, tc.expectedErr)
				return
			}
			assert.NoError(t, err)

			expected := s.compileExpected(s.testImages, tc.matchFilter, tc.readOptions, nil)
			assert.Equal(t, len(expected), actual)
		})
	}
}

func (s *ImageCVEViewTestSuite) TestCountImageCVECoreSAC() {
	for _, tc := range s.testCases() {
		for key, sacTC := range s.sacTestCases() {
			if tc.skipCountTests {
				continue
			}

			s.T().Run(fmt.Sprintf("Image %s %s", key, tc.desc), func(t *testing.T) {
				testCtxs := testutils.GetNamespaceScopedTestContexts(tc.ctx, s.T(), resources.Image)
				ctx := testCtxs[key]

				actual, err := s.cveView.Count(ctx, tc.q)
				if tc.expectedErr != "" {
					s.ErrorContains(err, tc.expectedErr)
					return
				}
				assert.NoError(t, err)

				// Wrap image filter with sac filter.
				matchFilter := *tc.matchFilter
				baseImageMatchFilter := matchFilter.matchImage
				matchFilter.withImageFilter(func(image testImage) bool {
					if sacTC[image.GetId()] {
						return baseImageMatchFilter(image)
					}
					return false
				})

				expected := s.compileExpected(s.testImages, &matchFilter, tc.readOptions, tc.less)
				assert.Equal(t, len(expected), actual)
			})
		}
	}
}

func (s *ImageCVEViewTestSuite) TestCountBySeverity() {
	for _, tc := range s.testCases() {
		if tc.skipCountTests {
			continue
		}

		s.T().Run(tc.desc, func(t *testing.T) {
			actual, err := s.cveView.CountBySeverity(sac.WithAllAccess(tc.ctx), tc.q)
			if tc.expectedErr != "" {
				s.ErrorContains(err, tc.expectedErr)
				return
			}
			assert.NoError(t, err)

			expected := compileExpectedCountBySeverity(s.testImages, tc.matchFilter)
			assert.EqualValues(t, expected, actual)
		})
	}
}

func (s *ImageCVEViewTestSuite) findImageByName(fullName string) testImage {
	for _, img := range s.testImages {
		if img.GetName().GetFullName() == fullName {
			return img
		}
	}
	return nil
}

func (s *ImageCVEViewTestSuite) testCases() []testCase {
	wordpressDebian := s.findImageByName("quay.io/appcontainers/wordpress:debian")
	s.Require().NotNil(wordpressDebian)

	return []testCase{
		{
			desc:        "search all",
			ctx:         context.Background(),
			q:           search.EmptyQuery(),
			matchFilter: matchAllFilter(),
		},
		{
			desc: "search one cve",
			ctx:  context.Background(),
			q:    search.NewQueryBuilder().AddExactMatches(search.CVE, "CVE-2022-1552").ProtoQuery(),
			matchFilter: matchAllFilter().withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
				return vuln.GetCve() == "CVE-2022-1552"
			}),
		},
		{
			desc: "search one image",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.ImageName, "quay.io/appcontainers/wordpress:latest").ProtoQuery(),
			matchFilter: matchAllFilter().withImageFilter(func(image testImage) bool {
				return image.GetName().GetFullName() == "quay.io/appcontainers/wordpress:latest"
			}),
		},
		{
			desc: "search one cve + one image",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.CVE, "CVE-2022-1552").
				AddExactMatches(search.ImageName, "quay.io/appcontainers/wordpress:debian").
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withImageFilter(func(image testImage) bool {
					return image.GetName().GetFullName() == "quay.io/appcontainers/wordpress:debian"
				}).
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetCve() == "CVE-2022-1552"
				}),
		},
		{
			desc: "search critical severity",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.Severity, storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY.String()).
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetSeverity() == storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY
				}),
		},
		{
			desc: "search fixable",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddBools(search.Fixable, true).
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetFixedBy() != ""
				}),
		},
		{
			desc: "search one cve + fixable",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.CVE, "CVE-2015-8704").
				AddBools(search.Fixable, true).
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetCve() == "CVE-2015-8704" && vuln.GetFixedBy() != ""
				}),
		},
		{
			desc: "search one cve + not fixable",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.CVE, "CVE-2015-8704").
				AddBools(search.Fixable, false).
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetCve() == "CVE-2015-8704" && vuln.GetFixedBy() == ""
				}),
		},
		{
			desc: "search multiple severities",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.Severity,
					storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY.String(),
					storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY.String(),
				).
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetSeverity() == storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY ||
						vuln.GetSeverity() == storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY
				}),
		},
		{
			desc: "search critical severity + one image",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.Severity, storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY.String()).
				AddExactMatches(search.ImageName, "quay.io/appcontainers/wordpress:debian").
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withImageFilter(func(image testImage) bool {
					return image.GetName().GetFullName() == "quay.io/appcontainers/wordpress:debian"
				}).
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetSeverity() == storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY
				}),
		},
		{
			desc: "search one operating system",
			ctx:  context.Background(),
			q:    search.NewQueryBuilder().AddExactMatches(search.OperatingSystem, "debian:8").ProtoQuery(),
			matchFilter: matchAllFilter().withImageFilter(func(image testImage) bool {
				return image.GetScan().GetOperatingSystem() == "debian:8"
			}),
		},
		{
			desc:        "no match",
			ctx:         context.Background(),
			q:           search.NewQueryBuilder().AddExactMatches(search.CVE, "").ProtoQuery(),
			matchFilter: matchNoneFilter(),
		},
		{
			desc: "with select",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddSelectFields(search.NewQuerySelect(search.CVE)).
				AddExactMatches(search.OperatingSystem, "").ProtoQuery(),
			expectedErr: "Unexpected select clause in query",
		},
		{
			desc: "with group by",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.OperatingSystem, "").
				AddGroupBy(search.CVE).ProtoQuery(),
			expectedErr: "Unexpected group by clause in query",
		},
		{
			desc:        "search all; skip top cvss; skip images by severity",
			ctx:         context.Background(),
			q:           search.NewQueryBuilder().ProtoQuery(),
			matchFilter: matchAllFilter(),
			readOptions: views.ReadOptions{
				SkipGetImagesBySeverity: true,
				SkipGetTopCVSS:          true,
			},
		},
		{
			desc: "search one cve w/ image scope",
			ctx: scoped.Context(context.Background(), scoped.Scope{
				IDs:   []string{wordpressDebian.GetId()},
				Level: s.imageScopeCategory(),
			}),
			q: search.NewQueryBuilder().
				AddExactMatches(search.CVE, "CVE-2022-1552").
				AddExactMatches(search.ImageName, "quay.io/appcontainers/wordpress:debian").
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withImageFilter(func(image testImage) bool {
					return image.GetName().GetFullName() == "quay.io/appcontainers/wordpress:debian"
				}).
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetCve() == "CVE-2022-1552"
				}),
		},
		{
			desc: "search critical severity w/ cve & image scope",
			ctx: scoped.Context(context.Background(), scoped.Scope{
				IDs:   []string{wordpressDebian.GetId()},
				Level: s.imageScopeCategory(),
				Parent: &scoped.Scope{
					IDs:   []string{cve.ID("CVE-2022-1552", "debian:8")},
					Level: v1.SearchCategory_IMAGE_VULNERABILITIES_V2,
				},
			}),
			q: search.NewQueryBuilder().
				AddExactMatches(search.Severity, storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY.String()).
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withImageFilter(func(image testImage) bool {
					return image.GetName().GetFullName() == "quay.io/appcontainers/wordpress:debian" &&
						image.GetScan().GetOperatingSystem() == "debian:8"
				}).
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetCve() == "CVE-2022-1552" &&
						vuln.GetSeverity() == storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY
				}),
		},
		{
			desc:           "search all sort by critical severity most first",
			ctx:            context.Background(),
			q:              search.NewQueryBuilder().WithPagination(search.NewPagination().AddSortOption(search.NewSortOption(search.CriticalSeverityCount).Reversed(true)).AddSortOption(search.NewSortOption(search.CVE))).ProtoQuery(),
			matchFilter:    matchAllFilter(),
			skipCountTests: true,
			testOrder:      true,
			less: func(records []*imageCVECoreResponse) func(i, j int) bool {
				return func(i, j int) bool {
					if records[i].ImagesWithCriticalSeverity == records[j].ImagesWithCriticalSeverity {
						return records[i].CVE <= records[j].CVE
					}
					return records[i].ImagesWithCriticalSeverity > records[j].ImagesWithCriticalSeverity
				}
			},
		},
		{
			desc: "search observed CVEs from inactive images and active images in non-platform deployments",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				AddStrings(search.PlatformComponent, "false", "-").
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withImageFilter(func(image testImage) bool {
					deps, ok := s.testImagesToDeployments[image.GetId()]
					if !ok {
						// include inactive image
						return true
					}
					for _, d := range deps {
						if !d.GetPlatformComponent() {
							return true
						}
					}
					return false
				}).
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetState() == storage.VulnerabilityState_OBSERVED
				}),
		},
		{
			desc: "search observed CVEs from inactive images and active images in platform deployments",
			ctx:  context.Background(),
			q: search.NewQueryBuilder().
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				AddStrings(search.PlatformComponent, "true", "-").
				ProtoQuery(),
			matchFilter: matchAllFilter().
				withImageFilter(func(image testImage) bool {
					deps, ok := s.testImagesToDeployments[image.GetId()]
					if !ok {
						// include inactive image
						return true
					}
					for _, d := range deps {
						if d.GetPlatformComponent() {
							return true
						}
					}
					return false
				}).
				withVulnFilter(func(vuln *storage.EmbeddedVulnerability) bool {
					return vuln.GetState() == storage.VulnerabilityState_OBSERVED
				}),
		},
	}
}

func (s *ImageCVEViewTestSuite) paginationTestCases() []testCase {
	return []testCase{
		{
			desc: "w/ affected image sort",
			q: search.NewQueryBuilder().WithPagination(
				search.NewPagination().AddSortOption(
					search.NewSortOption(imageSearchField()).AggregateBy(aggregatefunc.Count, true).Reversed(true),
				).AddSortOption(search.NewSortOption(search.CVE)),
			).ProtoQuery(),
			less: func(records []*imageCVECoreResponse) func(i, j int) bool {
				return func(i, j int) bool {
					if records[i].GetAffectedImageCount() == records[j].GetAffectedImageCount() {
						return records[i].CVE < records[j].CVE
					}
					return records[i].GetAffectedImageCount() > records[j].GetAffectedImageCount()
				}
			},
		},
		{
			desc: "w/ top cvss sort",
			q: search.NewQueryBuilder().WithPagination(
				search.NewPagination().AddSortOption(
					search.NewSortOption(search.CVSS).Reversed(true),
				).AddSortOption(search.NewSortOption(search.CVE)),
			).ProtoQuery(),
			less: func(records []*imageCVECoreResponse) func(i, j int) bool {
				return func(i, j int) bool {
					if records[i].GetTopCVSS() == records[j].GetTopCVSS() {
						return records[i].CVE < records[j].CVE
					}
					return records[i].GetTopCVSS() > records[j].GetTopCVSS()
				}
			},
		},
		{
			desc: "w/ first discovered sort",
			q: search.NewQueryBuilder().WithPagination(
				search.NewPagination().AddSortOption(
					search.NewSortOption(search.CVECreatedTime).AggregateBy(aggregatefunc.Min, false),
				).AddSortOption(search.NewSortOption(search.CVE)),
			).ProtoQuery(),
			less: func(records []*imageCVECoreResponse) func(i, j int) bool {
				return func(i, j int) bool {
					recordI, recordJ := records[i], records[j]
					if recordJ == nil {
						recordJ = &imageCVECoreResponse{}
					}
					if recordI.FirstDiscoveredInSystem.Equal(*recordJ.FirstDiscoveredInSystem) {
						return records[i].CVE < records[j].CVE
					}
					return recordI.FirstDiscoveredInSystem.Before(*recordJ.FirstDiscoveredInSystem)
				}
			},
		},
	}
}

func (s *ImageCVEViewTestSuite) paginationTestCasesForImageIDs() []imageIDsPaginationTestCase {
	imgIDField := imageSearchField()
	return []imageIDsPaginationTestCase{
		{
			desc: "sort by image name",
			q: search.NewQueryBuilder().WithPagination(
				search.NewPagination().
					AddSortOption(search.NewSortOption(search.ImageName)).
					AddSortOption(search.NewSortOption(imgIDField)),
			).ProtoQuery(),
			less: func(records []testImage) func(i int, j int) bool {
				return func(i, j int) bool {
					if records[i].GetName().GetFullName() == records[j].GetName().GetFullName() {
						return strings.Compare(records[i].GetId(), records[j].GetId()) < 0
					}
					return strings.Compare(records[i].GetName().GetFullName(), records[j].GetName().GetFullName()) < 0
				}
			},
		},
		{
			desc: "sort by image OS",
			q: search.NewQueryBuilder().WithPagination(
				search.NewPagination().
					AddSortOption(search.NewSortOption(search.ImageOS)).
					AddSortOption(search.NewSortOption(imgIDField)),
			).ProtoQuery(),
			less: func(records []testImage) func(i int, j int) bool {
				return func(i, j int) bool {
					if records[i].GetScan().GetOperatingSystem() == records[j].GetScan().GetOperatingSystem() {
						return strings.Compare(records[i].GetId(), records[j].GetId()) < 0
					}
					return strings.Compare(records[i].GetScan().GetOperatingSystem(), records[j].GetScan().GetOperatingSystem()) < 0
				}
			},
		},
		{
			desc: "sort by image scan time",
			q: search.NewQueryBuilder().WithPagination(
				search.NewPagination().
					AddSortOption(search.NewSortOption(search.ImageScanTime)).
					AddSortOption(search.NewSortOption(imgIDField)),
			).ProtoQuery(),
			less: func(records []testImage) func(i int, j int) bool {
				return func(i, j int) bool {
					if protocompat.CompareTimestamps(records[i].GetScan().GetScanTime(), records[j].GetScan().GetScanTime()) == 0 {
						return strings.Compare(records[i].GetId(), records[j].GetId()) < 0
					}
					return protocompat.CompareTimestamps(records[i].GetScan().GetScanTime(), records[j].GetScan().GetScanTime()) < 0
				}
			},
		},
	}
}

func (s *ImageCVEViewTestSuite) sacTestCases() map[string]map[string]bool {
	s.Require().Len(s.testImages, 5)

	img1 := s.testImages[0]
	img2 := s.testImages[1]
	img3 := s.testImages[2]
	img4 := s.testImages[3]
	img5 := s.testImages[4]

	// The map structure is the mapping ScopeKey -> ImageID -> Visible
	return map[string]map[string]bool{
		testutils.UnrestrictedReadCtx: {
			img1.GetId(): true,
			img2.GetId(): true,
			img3.GetId(): true,
			img4.GetId(): true,
			img5.GetId(): true,
		},
		testutils.UnrestrictedReadWriteCtx: {
			img1.GetId(): true,
			img2.GetId(): true,
			img3.GetId(): true,
			img4.GetId(): true,
			img5.GetId(): true,
		},
		testutils.Cluster1ReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): true,
			img3.GetId(): false,
		},
		testutils.Cluster1NamespaceAReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): true,
			img3.GetId(): false,
		},
		testutils.Cluster1NamespaceBReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
		testutils.Cluster1NamespacesABReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): true,
			img3.GetId(): false,
		},
		testutils.Cluster1NamespacesBCReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
		testutils.Cluster2ReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): true,
			img3.GetId(): true,
		},
		testutils.Cluster2NamespaceAReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
		testutils.Cluster2NamespaceBReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): true,
			img3.GetId(): true,
		},
		testutils.Cluster2NamespacesACReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
		testutils.Cluster2NamespacesBCReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): true,
			img3.GetId(): true,
		},
		testutils.Cluster3ReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
		testutils.Cluster3NamespaceAReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
		testutils.Cluster3NamespaceBReadWriteCtx: {
			img1.GetId(): false,
			img2.GetId(): false,
			img3.GetId(): false,
		},
	}
}

func applyPaginationProps(baseTc *testCase, paginationTc testCase) {
	baseTc.desc = fmt.Sprintf("%s %s", baseTc.desc, paginationTc.desc)
	baseTc.q.Pagination = paginationTc.q.GetPagination()
	baseTc.less = paginationTc.less
}

func (s *ImageCVEViewTestSuite) compileExpected(images []testImage, filter *filterImpl, options views.ReadOptions, less lessFunc) []CveCore {
	cveMap := make(map[string]*imageCVECoreResponse)

	for _, image := range images {
		if !filter.matchImage(image) {
			continue
		}

		var seenForImage set.Set[string]
		// Instead of using embedded objects, grab components and CVEs from the datastores to get IDs
		components, err := s.componentDatastore.SearchRawImageComponents(s.suiteCtx, search.NewQueryBuilder().AddExactMatches(imageSearchField(), image.GetId()).ProtoQuery())
		s.Require().NoError(err)
		for _, component := range components {
			dbVulns, err := s.cveDatastore.SearchRawImageCVEs(s.suiteCtx, search.NewQueryBuilder().AddExactMatches(search.ComponentID, component.GetId()).ProtoQuery())
			s.Require().NoError(err)
			for _, vuln := range dbVulns {
				// Use embedded vuln for filter matching since the filter expects embedded type
				embeddedVuln := &storage.EmbeddedVulnerability{
					Cve:                   vuln.GetCveBaseInfo().GetCve(),
					Cvss:                  vuln.GetCvss(),
					Severity:              vuln.GetSeverity(),
					FirstSystemOccurrence: vuln.GetCveBaseInfo().GetCreatedAt(),
					PublishedOn:           vuln.GetCveBaseInfo().GetPublishedOn(),
					CvssMetrics:           vuln.GetCveBaseInfo().GetCvssMetrics(),
				}
				if vuln.GetFixedBy() != "" {
					embeddedVuln.SetFixedBy = &storage.EmbeddedVulnerability_FixedBy{
						FixedBy: vuln.GetFixedBy(),
					}
				}
				if !filter.matchVuln(embeddedVuln) {
					continue
				}

				vulnTime, _ := protocompat.ConvertTimestampToTimeOrError(vuln.GetCveBaseInfo().GetCreatedAt())
				vulnTime = vulnTime.Round(time.Microsecond)
				vulnPublishDate, _ := protocompat.ConvertTimestampToTimeOrError(vuln.GetCveBaseInfo().GetPublishedOn())
				vulnPublishDate = vulnPublishDate.Round(time.Microsecond)
				val := cveMap[vuln.GetCveBaseInfo().GetCve()]
				if val == nil {
					val = &imageCVECoreResponse{
						CVE:                     vuln.GetCveBaseInfo().GetCve(),
						TopCVSS:                 new(vuln.GetCvss()),
						FirstDiscoveredInSystem: &vulnTime,
						Published:               &vulnPublishDate,
					}
					for _, metric := range vuln.GetCveBaseInfo().GetCvssMetrics() {
						if metric.GetSource() == storage.Source_SOURCE_NVD {
							if metric.GetCvssv2() != nil {
								val.TopNVDCVSS = new(metric.GetCvssv2().GetScore())
							} else {
								val.TopNVDCVSS = new(metric.GetCvssv3().GetScore())
							}
						}
					}
					cveMap[val.CVE] = val
				}

				val.TopCVSS = new(max(val.GetTopCVSS(), vuln.GetCvss()))

				if val.GetFirstDiscoveredInSystem().After(vulnTime) {
					val.FirstDiscoveredInSystem = &vulnTime
				}
				if val.GetPublishDate().After(vulnPublishDate) {
					val.Published = &vulnPublishDate
				}

				if !seenForImage.Add(val.CVE) {
					continue
				}
				incrAffectedImageCount(val)

				switch vuln.GetSeverity() {
				case storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY:
					val.ImagesWithCriticalSeverity++
					if vuln.GetFixedBy() != "" {
						val.FixableImagesWithCriticalSeverity++
					}
				case storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY:
					val.ImagesWithImportantSeverity++
					if vuln.GetFixedBy() != "" {
						val.FixableImagesWithImportantSeverity++
					}
				case storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY:
					val.ImagesWithModerateSeverity++
					if vuln.GetFixedBy() != "" {
						val.FixableImagesWithModerateSeverity++
					}
				case storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY:
					val.ImagesWithLowSeverity++
					if vuln.GetFixedBy() != "" {
						val.FixableImagesWithLowSeverity++
					}
				}
			}
		}
	}

	expected := make([]*imageCVECoreResponse, 0, len(cveMap))
	for _, entry := range cveMap {
		expected = append(expected, entry)
	}
	if options.SkipGetImagesBySeverity {
		for _, entry := range expected {
			entry.ImagesWithLowSeverity = 0
			entry.FixableImagesWithLowSeverity = 0

			entry.ImagesWithModerateSeverity = 0
			entry.FixableImagesWithModerateSeverity = 0

			entry.ImagesWithImportantSeverity = 0
			entry.FixableImagesWithImportantSeverity = 0

			entry.ImagesWithCriticalSeverity = 0
			entry.FixableImagesWithCriticalSeverity = 0
		}
	}
	if options.SkipGetTopCVSS {
		for _, entry := range expected {
			entry.TopCVSS = nil
		}
	}
	if options.SkipGetAffectedImages {
		for _, entry := range cveMap {
			entry.AffectedImageCount = 0
			entry.AffectedImageCountV2 = 0
		}
	}
	if options.SkipGetFirstDiscoveredInSystem {
		for _, entry := range cveMap {
			entry.FirstDiscoveredInSystem = nil
		}
	}
	if less != nil {
		sort.SliceStable(expected, less(expected))
	}

	ret := make([]CveCore, 0, len(cveMap))
	for _, entry := range expected {
		ret = append(ret, entry)
	}
	return ret
}

func compileExpectedAffectedImageIDs(images []testImage, filter *filterImpl, less lessFuncForImages) []string {
	var affectedImages []testImage
	for _, image := range images {
		if !filter.matchImage(image) {
			continue
		}

		for _, component := range image.GetScan().GetComponents() {
			if slices.ContainsFunc(component.GetVulns(), filter.matchVuln) {
				affectedImages = append(affectedImages, image)
				break
			}
		}
	}
	if less != nil {
		sort.SliceStable(affectedImages, less(affectedImages))
	}

	ret := make([]string, 0, len(affectedImages))
	for _, image := range affectedImages {
		ret = append(ret, image.GetId())
	}
	if len(ret) == 0 {
		return nil
	}
	return ret
}

func compileExpectedCountBySeverity(images []testImage, filter *filterImpl) *common.ResourceCountByImageCVESeverity {
	sevToCVEsMap := make(map[storage.VulnerabilitySeverity]set.Set[string])
	sevToFixableCVEsMap := make(map[storage.VulnerabilitySeverity]set.Set[string])

	for _, image := range images {
		if !filter.matchImage(image) {
			continue
		}

		for _, component := range image.GetScan().GetComponents() {
			for _, vuln := range component.GetVulns() {
				if !filter.matchVuln(vuln) {
					continue
				}

				if vuln.GetSeverity() == storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY {
					continue
				}
				cves := sevToCVEsMap[vuln.GetSeverity()]
				cves.Add(vuln.GetCve())
				sevToCVEsMap[vuln.GetSeverity()] = cves

				if vuln.GetFixedBy() != "" {
					cves = sevToFixableCVEsMap[vuln.GetSeverity()]
					cves.Add(vuln.GetCve())
					sevToFixableCVEsMap[vuln.GetSeverity()] = cves
				}
			}
		}
	}
	return &common.ResourceCountByImageCVESeverity{
		CriticalSeverityCount:        sevToCVEsMap[storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY].Cardinality(),
		FixableCriticalSeverityCount: sevToFixableCVEsMap[storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY].Cardinality(),

		ImportantSeverityCount:        sevToCVEsMap[storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY].Cardinality(),
		FixableImportantSeverityCount: sevToFixableCVEsMap[storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY].Cardinality(),

		ModerateSeverityCount:        sevToCVEsMap[storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY].Cardinality(),
		FixableModerateSeverityCount: sevToFixableCVEsMap[storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY].Cardinality(),

		LowSeverityCount:        sevToCVEsMap[storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY].Cardinality(),
		FixableLowSeverityCount: sevToFixableCVEsMap[storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY].Cardinality(),
	}
}

func standardizeImages(images ...*storage.Image) {
	for _, image := range images {
		if image.GetMetadata().GetV1() != nil && len(image.GetMetadata().GetV1().GetLabels()) == 0 {
			image.Metadata.V1.Labels = nil
		}

		components := image.GetScan().GetComponents()
		for _, component := range components {
			component.Priority = 0
			if len(component.GetVulns()) == 0 {
				component.Vulns = nil
			}

			vulns := component.GetVulns()
			for _, vuln := range vulns {
				vuln.FirstImageOccurrence = nil
				vuln.FirstSystemOccurrence = nil
			}

			sort.SliceStable(vulns, func(i, j int) bool {
				return vulns[i].GetCve() < vulns[j].GetCve()
			})
		}

		sort.SliceStable(components, func(i, j int) bool {
			if components[i].GetName() == components[j].GetName() {
				return components[i].GetVersion() < components[j].GetVersion()
			}
			return components[i].GetName() < components[j].GetName()
		})
	}
}

// TestImageCVECountFiltering verifies that "Image CVE Count > 0" doesn't drop any
// CVEs from ImageCVEView results when the underlying data is healthy (see ROX-36389
// for background on this field, including a case where it isn't).
func (s *ImageCVEViewTestSuite) TestImageCVECountFiltering() {
	if !features.FlattenImageData.Enabled() {
		s.T().Skip("Image CVE Count only maps to images_v2.ScanStats.CveCount when FlattenImageData is enabled")
	}

	ctx := s.suiteCtx

	imageV2Store := imageV2DS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	zeroCveImage := &storage.ImageV2{
		Id:     imageUtils.NewImageV2ID(&storage.ImageName{Registry: "reg-zero", FullName: "reg-zero"}, "sha-zero"),
		Digest: "sha-zero",
		Name:   &storage.ImageName{Registry: "reg-zero", FullName: "reg-zero"},
		Scan: &storage.ImageScan{
			OperatingSystem: "zero-os",
			Components:      []*storage.EmbeddedImageScanComponent{},
		},
	}
	s.Require().NoError(imageV2Store.UpsertImage(ctx, zeroCveImage))
	actualZeroCve, found, err := imageV2Store.GetImage(ctx, zeroCveImage.GetId())
	s.Require().NoError(err)
	s.Require().True(found)
	s.Require().Equal(int32(0), actualZeroCve.GetScanStats().GetCveCount())

	noFilterQuery := search.EmptyQuery()
	filteredQuery := search.NewQueryBuilder().AddStrings(search.ImageCVECount, ">0").ProtoQuery()

	noFilterCount, err := s.cveView.Count(ctx, noFilterQuery)
	s.Require().NoError(err)
	filteredCount, err := s.cveView.Count(ctx, filteredQuery)
	s.Require().NoError(err)

	s.T().Logf("ImageCVEView.Count() with no filter: %d; with 'Image CVE Count > 0': %d", noFilterCount, filteredCount)

	s.Equal(noFilterCount, filteredCount,
		"expected 'Image CVE Count > 0' to be a no-op on the CVE count")

	noFilterResults, err := s.cveView.Get(ctx, noFilterQuery, views.ReadOptions{})
	s.Require().NoError(err)
	filteredResults, err := s.cveView.Get(ctx, filteredQuery, views.ReadOptions{})
	s.Require().NoError(err)

	getCVESet := func(results []CveCore) []string {
		ids := make([]string, 0, len(results))
		for _, r := range results {
			ids = append(ids, r.GetCVE())
		}
		slices.Sort(ids)
		return ids
	}

	s.Equal(getCVESet(noFilterResults), getCVESet(filteredResults),
		"expected the exact same set of CVEs to be returned with and without the 'Image CVE Count > 0' filter")
}

func TestImageCVEUnknownSeverity(t *testing.T) {
	ctx := sac.WithAllAccess(context.Background())
	testDB := pgtest.ForT(t)

	// Upsert test images using the appropriate datastore.
	images := testImages()
	if features.FlattenImageData.Enabled() {
		imageV2Store := imageV2DS.GetTestPostgresDataStore(t, testDB.DB)
		for _, image := range images {
			assert.NoError(t, imageV2Store.UpsertImage(ctx, imageUtils.ConvertToV2(image)))
		}
	} else {
		imageStore := imageDS.GetTestPostgresDataStore(t, testDB.DB)
		for _, image := range images {
			assert.NoError(t, imageStore.UpsertImage(ctx, image))
		}
	}

	cveView := NewCVEView(testDB.DB)
	query := search.NewQueryBuilder().
		AddExactMatches(search.ImageSHA, "sha1").
		ProtoQuery()
	counts, err := cveView.CountBySeverity(ctx, query)
	assert.NoError(t, err)
	assert.Equal(t, 3, counts.GetUnknownSeverityCount().GetTotal())
	assert.Equal(t, 1, counts.GetUnknownSeverityCount().GetFixable())
}

type recordedQuery struct {
	sql  string
	args []any
}

type queryRecorder struct {
	lock    sync.Mutex
	queries []recordedQuery
}

func (r *queryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	r.lock.Lock()
	defer r.lock.Unlock()
	r.queries = append(r.queries, recordedQuery{
		sql:  data.SQL,
		args: append([]any(nil), data.Args...),
	})
	return ctx
}

func (r *queryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *queryRecorder) reset() {
	r.lock.Lock()
	defer r.lock.Unlock()
	r.queries = nil
}

func (r *queryRecorder) recorded() []recordedQuery {
	r.lock.Lock()
	defer r.lock.Unlock()
	return append([]recordedQuery(nil), r.queries...)
}

func sqlLiteral(value any) string {
	switch typed := value.(type) {
	case string:
		return "'" + strings.ReplaceAll(typed, "'", "''") + "'"
	case []byte:
		return "'" + strings.ReplaceAll(string(typed), "'", "''") + "'"
	case nil:
		return "null"
	default:
		return fmt.Sprint(typed)
	}
}

func renderQuery(query recordedQuery) string {
	rendered := query.sql
	// Replace longer placeholders first so $1 does not partially replace $10.
	for i := len(query.args); i > 0; i-- {
		rendered = strings.ReplaceAll(rendered, fmt.Sprintf("$%d", i), sqlLiteral(query.args[i-1]))
	}
	return rendered
}

// TestImageCVEViewFilterSQL exercises the CVE view filters used by the Vulnerability
// Management overview pages and logs the SQL emitted by the search framework.
func TestImageCVEViewFilterSQL(t *testing.T) {
	// This test only covers the flattened (V2) image data model.
	t.Setenv(features.FlattenImageData.EnvVar(), "true")
	ctx := sac.WithAllAccess(context.Background())
	testDB := pgtest.ForT(t)

	deploymentStore, err := deploymentDS.GetTestPostgresDataStore(t, testDB.DB)
	if err != nil {
		t.Fatal(err)
	}
	_ = imageComponentV2DS.GetTestPostgresDataStore(t, testDB)
	_ = imageCVEV2DS.GetTestPostgresDataStore(t, testDB)

	const (
		platformObservedCVE = "CVE-2026-1001"
		platformDeferredCVE = "CVE-2026-1002"
		userObservedCVE     = "CVE-2026-1003"
		userDeferredCVE     = "CVE-2026-1004"
		inactiveObservedCVE = "CVE-2026-1005"
		inactiveDeferredCVE = "CVE-2026-1006"
		userObservedImage   = "example.com/user-observed:latest"
	)

	imageSpecs := []struct {
		name  string
		cve   string
		state storage.VulnerabilityState
	}{
		{name: "example.com/platform-observed:latest", cve: platformObservedCVE, state: storage.VulnerabilityState_OBSERVED},
		{name: "example.com/platform-deferred:latest", cve: platformDeferredCVE, state: storage.VulnerabilityState_DEFERRED},
		{name: userObservedImage, cve: userObservedCVE, state: storage.VulnerabilityState_OBSERVED},
		{name: "example.com/user-deferred:latest", cve: userDeferredCVE, state: storage.VulnerabilityState_DEFERRED},
		{name: "example.com/inactive-observed:latest", cve: inactiveObservedCVE, state: storage.VulnerabilityState_OBSERVED},
		{name: "example.com/inactive-deferred:latest", cve: inactiveDeferredCVE, state: storage.VulnerabilityState_DEFERRED},
	}

	images := make([]*storage.Image, 0, len(imageSpecs))
	for i, spec := range imageSpecs {
		images = append(images, &storage.Image{
			Id:   fmt.Sprintf("sha256:filter-matrix-%d", i),
			Name: &storage.ImageName{FullName: spec.name},
			SetCves: &storage.Image_Cves{
				Cves: 1,
			},
			Scan: &storage.ImageScan{
				ScanTime:        protocompat.TimestampNow(),
				OperatingSystem: "test:1",
				Components: []*storage.EmbeddedImageScanComponent{{
					Name:    "matrix-component",
					Version: "1.0",
					Vulns: []*storage.EmbeddedVulnerability{{
						Cve:      spec.cve,
						Severity: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
						State:    spec.state,
					}},
				}},
			},
		})
	}

	type deploymentSpec struct {
		imageIndex        int
		platformComponent bool
	}
	deploymentSpecs := []deploymentSpec{
		{imageIndex: 0, platformComponent: true},
		{imageIndex: 1, platformComponent: true},
		{imageIndex: 2, platformComponent: false},
		{imageIndex: 3, platformComponent: false},
	}

	imageV2Store := imageV2DS.GetTestPostgresDataStore(t, testDB.DB)
	for _, image := range images {
		if err := imageV2Store.UpsertImage(ctx, imageUtils.ConvertToV2(image)); err != nil {
			t.Fatal(err)
		}
	}
	for i, spec := range deploymentSpecs {
		imageV2 := imageUtils.ConvertToV2(images[spec.imageIndex])
		namespace := fmt.Sprintf("matrix-ns-%d", i)
		if spec.platformComponent {
			namespace = "kube-" + namespace
		}
		deployment := fixtures.GetDeploymentWithImageV2(testconsts.Cluster1, namespace, imageV2)
		deployment.PlatformComponent = spec.platformComponent
		if err := deploymentStore.UpsertDeployment(ctx, deployment); err != nil {
			t.Fatal(err)
		}
	}

	tracer := &queryRecorder{}
	tracedConfig := testDB.Config().Copy()
	tracedConfig.ConnConfig.Tracer = tracer
	tracedDB, err := postgres.New(ctx, tracedConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tracedDB.Close)
	cveView := NewCVEView(tracedDB)

	testCases := []struct {
		name         string
		query        string
		q            *v1.Query
		expectedCVEs []string
	}{
		{
			name:  "user workload observed",
			query: "Platform Component:false+Vulnerability State:OBSERVED",
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, "false").
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				ProtoQuery(),
			expectedCVEs: []string{userObservedCVE},
		},
		{
			name:  "user workload deferred",
			query: "Platform Component:false+Vulnerability State:DEFERRED",
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, "false").
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_DEFERRED.String()).
				ProtoQuery(),
			expectedCVEs: []string{userDeferredCVE},
		},
		{
			name:  "platform observed",
			query: "Platform Component:true+Vulnerability State:OBSERVED",
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, "true").
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				ProtoQuery(),
			expectedCVEs: []string{platformObservedCVE},
		},
		{
			name:  "platform deferred",
			query: "Platform Component:true+Vulnerability State:DEFERRED",
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, "true").
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_DEFERRED.String()).
				ProtoQuery(),
			expectedCVEs: []string{platformDeferredCVE},
		},
		{
			name:  "inactive observed",
			query: "Platform Component:-+Vulnerability State:OBSERVED",
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, search.NullString).
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				ProtoQuery(),
			expectedCVEs: []string{inactiveObservedCVE},
		},
		{
			name:  "inactive deferred",
			query: "Platform Component:-+Vulnerability State:DEFERRED",
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, search.NullString).
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_DEFERRED.String()).
				ProtoQuery(),
			expectedCVEs: []string{inactiveDeferredCVE},
		},
		{
			name:  "user workload observed for one image",
			query: "Platform Component:false+Vulnerability State:OBSERVED+Image:" + userObservedImage,
			q: search.NewQueryBuilder().
				AddStrings(search.PlatformComponent, "false").
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				AddExactMatches(search.ImageName, userObservedImage).
				ProtoQuery(),
			expectedCVEs: []string{userObservedCVE},
		},
		{
			name:  "vulnerability state observed",
			query: "Vulnerability State:OBSERVED",
			q: search.NewQueryBuilder().
				AddExactMatches(search.VulnerabilityState, storage.VulnerabilityState_OBSERVED.String()).
				ProtoQuery(),
			expectedCVEs: []string{platformObservedCVE, userObservedCVE, inactiveObservedCVE},
		},
	}

	severitySortPagination := search.NewPagination().
		AddSortOption(search.NewSortOption(search.CriticalSeverityCount).Reversed(true)).
		AddSortOption(search.NewSortOption(search.ImportantSeverityCount).Reversed(true)).
		AddSortOption(search.NewSortOption(search.ModerateSeverityCount).Reversed(true)).
		AddSortOption(search.NewSortOption(search.LowSeverityCount).Reversed(true)).
		AddSortOption(search.NewSortOption(search.UnknownSeverityCount).Reversed(true)).
		Proto()

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.q.CloneVT()
			q.Pagination = severitySortPagination

			tracer.reset()
			actual, err := cveView.Get(ctx, q, views.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}

			actualCVEs := make([]string, 0, len(actual))
			for _, cve := range actual {
				actualCVEs = append(actualCVEs, cve.GetCVE())
			}
			slices.Sort(actualCVEs)
			assert.Equal(t, tc.expectedCVEs, actualCVEs)

			t.Logf("filters: %s", tc.query)
			for _, query := range tracer.recorded() {
				t.Logf("SQL: %s", query.sql)
				t.Logf("args: %#v", query.args)
				t.Logf("SQL with args: %s", renderQuery(query))
			}
		})
	}
}

func testImages() []*storage.Image {
	t1, err := protocompat.ConvertTimeToTimestampOrError(time.Unix(0, 1000))
	utils.CrashOnError(err)
	t2, err := protocompat.ConvertTimeToTimestampOrError(time.Unix(0, 2000))
	utils.CrashOnError(err)
	return []*storage.Image{
		{
			Id: "sha1",
			Name: &storage.ImageName{
				Registry: "reg1",
				Remote:   "img1",
				Tag:      "tag1",
				FullName: "reg1/img1:tag1",
			},
			SetCves: &storage.Image_Cves{
				Cves: 3,
			},
			Scan: &storage.ImageScan{
				Components: []*storage.EmbeddedImageScanComponent{
					{
						Name:    "comp1",
						Version: "0.9",
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve: "cve-2018-1",
								SetFixedBy: &storage.EmbeddedVulnerability_FixedBy{
									FixedBy: "1.1",
								},
								Severity: storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY,
							},
							{
								Cve: "cve-2025-1",
								SetFixedBy: &storage.EmbeddedVulnerability_FixedBy{
									FixedBy: "1.6",
								},
								Severity: storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY,
							},
							{
								Cve:      "cve-2025-2",
								Severity: storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY,
							},
							{
								Cve:      "cve-2025-3",
								Severity: storage.VulnerabilitySeverity_UNKNOWN_VULNERABILITY_SEVERITY,
							},
						},
					},
					{
						Name:    "comp2",
						Version: "1.1",
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve: "cve-2018-1",
								SetFixedBy: &storage.EmbeddedVulnerability_FixedBy{
									FixedBy: "1.5",
								},
								Severity: storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY,
							},
						},
					},
					{
						Name:     "comp3",
						Version:  "1.0",
						Source:   storage.SourceType_JAVA,
						Location: "p/q/r",
						HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{
							LayerIndex: 10,
						},
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:      "cve-2019-1",
								Cvss:     4,
								Severity: storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY,
							},
							{
								Cve:      "cve-2019-2",
								Cvss:     3,
								Severity: storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY,
							},
						},
					},
				},
				ScanTime: t1,
			},
		},
		{
			Id: "sha2",
			Name: &storage.ImageName{
				Registry: "reg2",
				Remote:   "img2",
				Tag:      "tag2",
				FullName: "reg2/img2:tag2",
			},
			SetCves: &storage.Image_Cves{
				Cves: 5,
			},
			Scan: &storage.ImageScan{
				Components: []*storage.EmbeddedImageScanComponent{
					{
						Name:    "comp5",
						Version: "0.9",
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:      "cve-2018-1",
								Severity: storage.VulnerabilitySeverity_CRITICAL_VULNERABILITY_SEVERITY,
								State:    storage.VulnerabilityState_DEFERRED,
							},
						},
					},
					{
						Name:     "comp3",
						Version:  "1.0",
						Source:   storage.SourceType_JAVA,
						Location: "p/q/r",
						HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{
							LayerIndex: 10,
						},
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:      "cve-2019-1",
								Severity: storage.VulnerabilitySeverity_MODERATE_VULNERABILITY_SEVERITY,
								Cvss:     4,
							},
							{
								Cve:      "cve-2019-2",
								Severity: storage.VulnerabilitySeverity_LOW_VULNERABILITY_SEVERITY,
								Cvss:     3,
							},
						},
					},
					{
						Name:     "comp4",
						Version:  "1.0",
						Source:   storage.SourceType_PYTHON,
						Location: "a/b/c",
						HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{
							LayerIndex: 10,
						},
						Vulns: []*storage.EmbeddedVulnerability{
							{
								Cve:      "cve-2017-1",
								Severity: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
							},
							{
								Cve:      "cve-2017-2",
								Severity: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
							},
						},
					},
				},
				ScanTime: t2,
			},
		},
	}
}

func assertResponsesAreEqual(t *testing.T, expected []CveCore, actual []CveCore, testOrder bool) {
	assert.Equal(t, len(expected), len(actual))

	if !testOrder {
		sort.SliceStable(expected, func(i, j int) bool {
			return expected[i].GetCVE() < expected[j].GetCVE()
		})
		sort.SliceStable(actual, func(i, j int) bool {
			return actual[i].GetCVE() < actual[j].GetCVE()
		})
	}
	for i, flatCVE := range actual {
		assert.Equal(t, expected[i].GetCVE(), flatCVE.GetCVE())
		assert.Equal(t, expected[i].GetTopCVSS(), flatCVE.GetTopCVSS())
		assert.Equal(t, expected[i].GetTopNVDCVSS(), flatCVE.GetTopNVDCVSS())
		assert.Equal(t, expected[i].GetAffectedImageCount(), flatCVE.GetAffectedImageCount())
		assert.Equal(t, expected[i].GetFirstDiscoveredInSystem(), flatCVE.GetFirstDiscoveredInSystem())
		assert.Equal(t, expected[i].GetPublishDate(), flatCVE.GetPublishDate())
	}
}
