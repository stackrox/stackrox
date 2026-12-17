package service

import (
	"context"
	"errors"
	"testing"
	"time"

	imageDSMocks "github.com/stackrox/rox/central/image/datastore/mocks"
	iiStore "github.com/stackrox/rox/central/imageintegration/store"
	imageV2DSMocks "github.com/stackrox/rox/central/imagev2/datastore/mocks"
	riskManagerMocks "github.com/stackrox/rox/central/risk/manager/mocks"
	connMgrMocks "github.com/stackrox/rox/central/sensor/service/connection/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/internalapi/central"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	serviceauth "github.com/stackrox/rox/pkg/grpc/authn/service"
	"github.com/stackrox/rox/pkg/grpc/testutils"
	"github.com/stackrox/rox/pkg/images/enricher"
	enricherMocks "github.com/stackrox/rox/pkg/images/enricher/mocks"
	"github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/mtls"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protoconv"
	"github.com/stackrox/rox/pkg/search"
	pkgTestUtils "github.com/stackrox/rox/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/sync/semaphore"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestAuthz(t *testing.T) {
	testutils.AssertAuthzWorks(t, &serviceImpl{})
}

func TestSensorLocalImageEnrichmentAuthorization(t *testing.T) {
	sensor := serviceauth.WrapMTLSIdentity(mtls.Identity{Subject: mtls.NewSubject("cluster-a", storage.ServiceType_SENSOR_SERVICE)})
	ctx := authn.ContextWithIdentity(t.Context(), sensor, t)
	svc := &serviceImpl{}

	_, err := svc.AuthFuncOverride(ctx, v1.ImageService_GetImageVulnerabilitiesInternal_FullMethodName)
	assert.ErrorIs(t, err, errox.NotAuthorized)
	_, err = svc.AuthFuncOverride(ctx, v1.ImageService_EnrichLocalImageInternal_FullMethodName)
	assert.NoError(t, err)
}

func TestBuildNames(t *testing.T) {
	srcImage := &storage.ImageName{FullName: "si"}

	t.Run("nil metadata", func(t *testing.T) {
		names := buildNames(srcImage, nil, nil)
		assert.Len(t, names, 1)
		assert.Equal(t, srcImage.GetFullName(), names[0].GetFullName())
	})

	t.Run("empty metadata", func(t *testing.T) {
		names := buildNames(srcImage, nil, &storage.ImageMetadata{})
		assert.Len(t, names, 1)
		assert.Equal(t, srcImage.GetFullName(), names[0].GetFullName())
	})

	t.Run("metadata with empty data source", func(t *testing.T) {
		metadata := &storage.ImageMetadata{DataSource: &storage.DataSource{}}
		names := buildNames(srcImage, nil, metadata)
		assert.Len(t, names, 1)
		assert.Equal(t, srcImage.GetFullName(), names[0].GetFullName())
	})

	t.Run("metadata with mirror", func(t *testing.T) {
		mirror := "example.com/mirror/image:latest"
		metadata := &storage.ImageMetadata{DataSource: &storage.DataSource{Mirror: mirror}}
		names := buildNames(srcImage, nil, metadata)
		assert.Len(t, names, 2)
		assert.Equal(t, srcImage.GetFullName(), names[0].GetFullName())
		assert.Equal(t, mirror, names[1].GetFullName())
	})

	t.Run("metadata with invalid mirror", func(t *testing.T) {
		mirror := "example.com/mirror/image@sha256:bad"
		metadata := &storage.ImageMetadata{DataSource: &storage.DataSource{Mirror: mirror}}
		names := buildNames(srcImage, nil, metadata)
		assert.Len(t, names, 1)
		assert.Equal(t, srcImage.GetFullName(), names[0].GetFullName())
	})

	t.Run("existing names and mirror", func(t *testing.T) {
		existingNames := []*storage.ImageName{
			{FullName: "si"}, // Dupe should be omitted
			{FullName: "e1"},
			{FullName: "e2"},
			{FullName: "si"}, // Dupe should be omitted
		}
		mirror := "example.com/mirror/image:latest"
		metadata := &storage.ImageMetadata{DataSource: &storage.DataSource{Mirror: mirror}}

		names := buildNames(srcImage, existingNames, metadata)
		require.Len(t, names, 4)
		assert.Equal(t, srcImage.GetFullName(), names[0].GetFullName())
		assert.Equal(t, existingNames[1].GetFullName(), names[1].GetFullName())
		assert.Equal(t, existingNames[2].GetFullName(), names[2].GetFullName())
		assert.Equal(t, mirror, names[3].GetFullName())
	})
}

func TestShouldUpdateExistingScan(t *testing.T) {
	// These variables exist for readability.
	var noExistingImg *storage.Image
	var emptyReq *v1.EnrichLocalImageInternalRequest
	feature := true
	update := true
	imgExists := true
	v4DataSource := &storage.DataSource{Id: iiStore.DefaultScannerV4Integration.GetId()}
	v4MatchReq := &v1.EnrichLocalImageInternalRequest{IndexerVersion: "v4"}
	v2MatchReq := &v1.EnrichLocalImageInternalRequest{}
	v2ExpiredScan := &storage.Image{Scan: &storage.ImageScan{ScanTime: protoconv.NowMinus(reprocessInterval * 2)}}
	v2CurrentScan := &storage.Image{Scan: &storage.ImageScan{ScanTime: protoconv.NowMinus(0)}}
	v4ExpiredScan := &storage.Image{Scan: &storage.ImageScan{ScanTime: v2ExpiredScan.GetScan().GetScanTime(), DataSource: v4DataSource}}
	v4CurrentScan := &storage.Image{Scan: &storage.ImageScan{ScanTime: protoconv.NowMinus(0), DataSource: v4DataSource}}

	testCases := []struct {
		desc           string
		featureEnabled bool
		imgExists      bool
		existingImg    *storage.Image
		req            *v1.EnrichLocalImageInternalRequest
		expected       bool
	}{
		// Scanner V4 feature disabled.
		{
			"update if no existing image",
			!feature, !imgExists, noExistingImg, emptyReq, update,
		},
		{
			"update if no existing scan",
			!feature, imgExists, &storage.Image{}, emptyReq, update,
		},
		{
			"update if scan expired",
			!feature, imgExists, v2ExpiredScan, emptyReq, update,
		},
		{
			"no update if scan is current",
			!feature, imgExists, v2CurrentScan, emptyReq, !update,
		},
		// Scanner V4 feature enabled.
		{
			"update if no existing image (feature enabled)",
			feature, !imgExists, noExistingImg, emptyReq, update,
		},
		{
			"update if no existing scan (feature enabled)",
			feature, imgExists, &storage.Image{}, emptyReq, update,
		},
		{
			"update if v2 scan expired and match request for v4",
			feature, imgExists, v2ExpiredScan, v4MatchReq, update,
		},
		{
			"update if v2 scan expired and match request for v2",
			feature, imgExists, v2ExpiredScan, v2MatchReq, update,
		},
		{
			"no update if v2 scan NOT expired and match request for v2",
			feature, imgExists, v2CurrentScan, v2MatchReq, !update,
		},
		{
			"update if v4 scan expired and match request for v4",
			feature, imgExists, v4ExpiredScan, v4MatchReq, update,
		},
		{
			"no update if v4 scan NOT expired and match request for v4",
			feature, imgExists, v4CurrentScan, v4MatchReq, !update,
		},
		{
			"no update if v4 scan expired and match request for v2",
			feature, imgExists, v4ExpiredScan, v2MatchReq, !update,
		},
		{
			"update if v2 scan NOT expired and match request for v4",
			feature, imgExists, v2CurrentScan, v4MatchReq, update,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			pkgTestUtils.MustUpdateFeature(t, features.ScannerV4, tc.featureEnabled)

			actual := shouldUpdateExistingScan(tc.imgExists, tc.existingImg.GetScan(), tc.req)
			assert.Equal(t, tc.expected, actual)
		})
	}

}

func TestUpdatingImageFromRequest(t *testing.T) {
	createImgName := func(name string) *storage.ImageName {
		imgName, _, err := utils.GenerateImageNameFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		return imgName
	}

	imgAName := createImgName("docker.io/library/nginx:latest")
	imgBName := createImgName("example.com/library/nginx:latest")   // diff registry
	imgCName := createImgName("docker.io/different/nginx:latest")   // diff remote
	imgDName := createImgName("example.com/different/nginx:latest") // diff registry and remote

	imgA := &storage.Image{Name: imgAName}
	imgAWithMeta := &storage.Image{Name: imgAName, Metadata: &storage.ImageMetadata{}}

	tcs := []struct {
		name         string
		existingImg  *storage.Image
		reqImgName   *storage.ImageName
		expectedName *storage.ImageName
		feature      bool
	}{
		{
			"feature disabled do not update name",
			imgA, imgBName, imgAName, false,
		},
		{
			"metadata exists do not update name",
			imgAWithMeta, imgBName, imgAName, true,
		},
		{
			"images are the same do not update name",
			imgA, imgAName, imgAName, true,
		},
		{
			"registry differs update name",
			imgA, imgBName, imgBName, true,
		},
		{
			"remote differs update name",
			imgA, imgCName, imgCName, true,
		},
		{
			"registry and remote differs update name",
			imgA, imgDName, imgDName, true,
		},
		{
			"image name nil do not update name",
			imgA, nil, imgAName, true,
		},
	}
	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			pkgTestUtils.MustUpdateFeature(t, features.UnqualifiedSearchRegistries, tc.feature)

			clone := tc.existingImg.CloneVT()
			updateImageFromRequest(clone, tc.reqImgName)
			protoassert.Equal(t, tc.expectedName, clone.GetName())
		})
	}
}

func TestScanExpired(t *testing.T) {
	tcs := []struct {
		desc    string
		image   *storage.Image
		expired bool
	}{
		{
			"expired scan",
			&storage.Image{
				Scan: &storage.ImageScan{
					ScanTime: timestamppb.New(time.Now().Add(-reprocessInterval * 2)),
				},
			},
			true,
		},
		{
			"not expired scan",
			&storage.Image{
				Scan: &storage.ImageScan{
					ScanTime: timestamppb.New(time.Now()),
				},
			},
			false,
		},
	}
	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			assert.Equal(t, tc.expired, scanExpired(tc.image.GetScan()))
		})
	}

}

// TestResetClusterLocal ensure that ScanImageInternal resets the cluster local flag.
func TestResetClusterLocal(t *testing.T) {
	name, _, err := utils.GenerateImageNameFromString("reg.invalid/some/image:latest")
	require.NoError(t, err)

	names := []*storage.ImageName{name}
	scanReq := &v1.ScanImageInternalRequest{Image: &storage.ContainerImage{Id: "id", Name: name}}
	curScan := &storage.ImageScan{ScanTime: timestamppb.New(time.Now())}
	expScan := &storage.ImageScan{ScanTime: timestamppb.New(time.Now().Add(-reprocessInterval * 2))}

	tcs := []struct {
		desc              string
		existingImg       *storage.Image
		existingImgV2     *storage.ImageV2
		expectedFetchOpt  enricher.FetchOption
		enrichErr         error
		finalClusterLocal bool
	}{
		{
			"do not reset flag when scan not expired",
			&storage.Image{IsClusterLocal: true, Name: name, Names: names, Scan: curScan},
			&storage.ImageV2{IsClusterLocal: true, Name: name, Scan: curScan},
			enricher.UseCachesIfPossible, nil, true,
		},
		{
			"reset flag when scan expired",
			&storage.Image{IsClusterLocal: true, Name: name, Names: names, Scan: expScan},
			&storage.ImageV2{IsClusterLocal: true, Name: name, Scan: expScan},
			enricher.IgnoreExistingImages, nil, false,
		},
		{
			"do not reset flag when scan not expired and existing name not found",
			&storage.Image{IsClusterLocal: true, Name: name, Names: nil, Scan: curScan},
			&storage.ImageV2{IsClusterLocal: true, Name: name, Scan: curScan},
			enricher.ForceRefetchSignaturesOnly, nil, true,
		},
		{
			"reset flag when scan expired and existing name not found",
			&storage.Image{IsClusterLocal: true, Name: name, Names: nil, Scan: expScan},
			&storage.ImageV2{IsClusterLocal: true, Name: name, Scan: expScan},
			enricher.IgnoreExistingImages, nil, false,
		},
		{
			"do not reset flag when scan not expired and new scan fails",
			&storage.Image{IsClusterLocal: true, Name: name, Names: names, Scan: curScan},
			&storage.ImageV2{IsClusterLocal: true, Name: name, Scan: curScan},
			enricher.IgnoreExistingImages, errors.New("broken"), true,
		},
		{
			"reset flag when scan expired and new scan fails",
			&storage.Image{IsClusterLocal: true, Name: name, Names: names, Scan: expScan},
			&storage.ImageV2{IsClusterLocal: true, Name: name, Scan: expScan},
			enricher.IgnoreExistingImages, errors.New("broken"), false,
		},
	}
	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			fetchOptMatcher := gomock.Cond(func(eCtx enricher.EnrichmentContext) bool {
				return eCtx.FetchOpt == tc.expectedFetchOpt
			})

			riskManagerMock := riskManagerMocks.NewMockManager(ctrl)

			var s *serviceImpl
			if features.FlattenImageData.Enabled() {
				imageEnricherV2Mock := enricherMocks.NewMockImageEnricherV2(ctrl)
				imageEnricherV2Mock.EXPECT().
					EnrichImage(gomock.Any(), fetchOptMatcher, gomock.Any()).
					Return(enricher.EnrichmentResult{}, tc.enrichErr).AnyTimes()

				riskManagerMock.EXPECT().
					CalculateRiskAndUpsertImageV2(gomock.Any()).
					Return(nil).AnyTimes()

				imageV2DSMock := imageV2DSMocks.NewMockDataStore(ctrl)
				imageV2DSMock.EXPECT().
					GetImage(gomock.Any(), gomock.Any()).
					Return(tc.existingImgV2, tc.existingImgV2 != nil, nil).AnyTimes()
				imageV2DSMock.EXPECT().
					GetImageNames(gomock.Any(), gomock.Any()).
					Return(names, nil).AnyTimes()

				connMgrMock := connMgrMocks.NewMockManager(ctrl)
				connMgrMock.EXPECT().AllSensorsHaveCapability(gomock.Any()).AnyTimes().Return(false)

				s = &serviceImpl{
					internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
					enricherV2:            imageEnricherV2Mock,
					datastoreV2:           imageV2DSMock,
					riskManager:           riskManagerMock,
					connManager:           connMgrMock,
				}
			} else {
				// TODO(ROX-30117): Remove this block when FlattenImageData feature flag is removed.
				imageEnricherMock := enricherMocks.NewMockImageEnricher(ctrl)
				imageEnricherMock.EXPECT().
					EnrichImage(gomock.Any(), fetchOptMatcher, gomock.Any()).
					Return(enricher.EnrichmentResult{}, tc.enrichErr).AnyTimes()

				riskManagerMock.EXPECT().
					CalculateRiskAndUpsertImage(gomock.Any()).
					Return(nil).AnyTimes()

				imageDSMock := imageDSMocks.NewMockDataStore(ctrl)
				imageDSMock.EXPECT().
					GetImage(gomock.Any(), gomock.Any()).
					Return(tc.existingImg, tc.existingImg != nil, nil).AnyTimes()

				s = &serviceImpl{
					internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
					enricher:              imageEnricherMock,
					datastore:             imageDSMock,
					riskManager:           riskManagerMock,
				}
			}

			resp, err := s.ScanImageInternal(context.Background(), scanReq)
			require.NoError(t, err)
			assert.Equal(t, tc.finalClusterLocal, resp.GetImage().GetIsClusterLocal())
		})
	}
}

// TestScanImageInternalForAdmission_FetchOpt verifies that the admission RPC
// uses ForceRefetchMetadataOnly for tag-only requests and behaves identically
// to ScanImageInternal for digest-based requests.
func TestScanImageInternalForAdmission_FetchOpt(t *testing.T) {
	name, _, err := utils.GenerateImageNameFromString("reg.invalid/some/image:latest")
	require.NoError(t, err)

	names := []*storage.ImageName{name}

	tcs := map[string]struct {
		request          *v1.ScanImageInternalRequest
		existingImg      *storage.Image
		existingImgV2    *storage.ImageV2
		expectedFetchOpt enricher.FetchOption
		expectEnrich     bool
	}{
		"tag-only uses ForceRefetchMetadataOnly": {
			request: &v1.ScanImageInternalRequest{
				Image: &storage.ContainerImage{Name: name},
			},
			expectedFetchOpt: enricher.ForceRefetchMetadataOnly,
			expectEnrich:     true,
		},
		"digest request, image in DB, skips enricher entirely": {
			request: &v1.ScanImageInternalRequest{
				Image: &storage.ContainerImage{Id: "sha256:abc", Name: name},
			},
			existingImg: &storage.Image{
				Id: "sha256:abc", Name: name, Names: names,
				Scan: &storage.ImageScan{},
			},
			existingImgV2: &storage.ImageV2{
				Id: utils.NewImageV2ID(name, "sha256:abc"), Digest: "sha256:abc",
				Name: name, Scan: &storage.ImageScan{},
			},
			expectEnrich: false,
		},
		"digest request, image NOT in DB, uses UseCachesIfPossible": {
			request: &v1.ScanImageInternalRequest{
				Image: &storage.ContainerImage{Id: "sha256:abc", Name: name},
			},
			expectedFetchOpt: enricher.UseCachesIfPossible,
			expectEnrich:     true,
		},
	}

	for desc, tc := range tcs {
		t.Run(desc, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			riskManagerMock := riskManagerMocks.NewMockManager(ctrl)

			var s *serviceImpl
			if features.FlattenImageData.Enabled() {
				imageEnricherV2Mock := enricherMocks.NewMockImageEnricherV2(ctrl)
				if tc.expectEnrich {
					fetchOptMatcher := gomock.Cond(func(eCtx enricher.EnrichmentContext) bool {
						return eCtx.FetchOpt == tc.expectedFetchOpt
					})
					imageEnricherV2Mock.EXPECT().
						EnrichImage(gomock.Any(), fetchOptMatcher, gomock.Any()).
						Return(enricher.EnrichmentResult{}, nil).Times(1)
				}

				riskManagerMock.EXPECT().
					CalculateRiskAndUpsertImageV2(gomock.Any()).
					Return(nil).AnyTimes()

				imageV2DSMock := imageV2DSMocks.NewMockDataStore(ctrl)
				imageV2DSMock.EXPECT().
					GetImage(gomock.Any(), gomock.Any()).
					Return(tc.existingImgV2, tc.existingImgV2 != nil, nil).AnyTimes()
				imageV2DSMock.EXPECT().
					GetImageNames(gomock.Any(), gomock.Any()).
					Return(names, nil).AnyTimes()

				connMgrMock := connMgrMocks.NewMockManager(ctrl)
				connMgrMock.EXPECT().AllSensorsHaveCapability(gomock.Any()).AnyTimes().Return(false)

				s = &serviceImpl{
					internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
					enricherV2:            imageEnricherV2Mock,
					datastoreV2:           imageV2DSMock,
					riskManager:           riskManagerMock,
					connManager:           connMgrMock,
				}
			} else {
				imageEnricherMock := enricherMocks.NewMockImageEnricher(ctrl)
				if tc.expectEnrich {
					fetchOptMatcher := gomock.Cond(func(eCtx enricher.EnrichmentContext) bool {
						return eCtx.FetchOpt == tc.expectedFetchOpt
					})
					imageEnricherMock.EXPECT().
						EnrichImage(gomock.Any(), fetchOptMatcher, gomock.Any()).
						Return(enricher.EnrichmentResult{}, nil).Times(1)
				}

				riskManagerMock.EXPECT().
					CalculateRiskAndUpsertImage(gomock.Any()).
					Return(nil).AnyTimes()

				imageDSMock := imageDSMocks.NewMockDataStore(ctrl)
				imageDSMock.EXPECT().
					GetImage(gomock.Any(), gomock.Any()).
					Return(tc.existingImg, tc.existingImg != nil, nil).AnyTimes()

				s = &serviceImpl{
					internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
					enricher:              imageEnricherMock,
					datastore:             imageDSMock,
					riskManager:           riskManagerMock,
				}
			}

			resp, err := s.ScanImageInternalForAdmission(context.Background(), tc.request)
			require.NoError(t, err)
			assert.NotNil(t, resp)
		})
	}
}

// TestScanImageInternalForAdmission_DigestParity ensures the admission RPC
// produces the same result as ScanImageInternal for digest-based requests.
func TestScanImageInternalForAdmission_DigestParity(t *testing.T) {
	name, _, err := utils.GenerateImageNameFromString("reg.invalid/some/image:latest")
	require.NoError(t, err)

	names := []*storage.ImageName{name}
	req := &v1.ScanImageInternalRequest{
		Image: &storage.ContainerImage{Id: "sha256:abc", Name: name},
	}

	curScan := &storage.ImageScan{ScanTime: timestamppb.New(time.Now())}

	buildService := func(ctrl *gomock.Controller) *serviceImpl {
		riskManagerMock := riskManagerMocks.NewMockManager(ctrl)
		if features.FlattenImageData.Enabled() {
			existingImgV2 := &storage.ImageV2{
				Id: utils.NewImageV2ID(name, "sha256:abc"), Digest: "sha256:abc",
				Name: name, Scan: curScan,
			}
			imageV2DSMock := imageV2DSMocks.NewMockDataStore(ctrl)
			imageV2DSMock.EXPECT().
				GetImage(gomock.Any(), gomock.Any()).
				Return(existingImgV2, true, nil).AnyTimes()
			imageV2DSMock.EXPECT().
				GetImageNames(gomock.Any(), gomock.Any()).
				Return(names, nil).AnyTimes()

			connMgrMock := connMgrMocks.NewMockManager(ctrl)
			connMgrMock.EXPECT().AllSensorsHaveCapability(gomock.Any()).AnyTimes().Return(false)

			return &serviceImpl{
				internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
				datastoreV2:           imageV2DSMock,
				riskManager:           riskManagerMock,
				connManager:           connMgrMock,
			}
		}
		existingImg := &storage.Image{
			Id: "sha256:abc", Name: name, Names: names, Scan: curScan,
		}
		imageDSMock := imageDSMocks.NewMockDataStore(ctrl)
		imageDSMock.EXPECT().
			GetImage(gomock.Any(), gomock.Any()).
			Return(existingImg, true, nil).AnyTimes()

		return &serviceImpl{
			internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
			datastore:             imageDSMock,
			riskManager:           riskManagerMock,
		}
	}

	ctrl1 := gomock.NewController(t)
	ctrl2 := gomock.NewController(t)

	s1 := buildService(ctrl1)
	s2 := buildService(ctrl2)

	resp1, err1 := s1.ScanImageInternal(context.Background(), req)
	resp2, err2 := s2.ScanImageInternalForAdmission(context.Background(), req)

	require.NoError(t, err1)
	require.NoError(t, err2)
	protoassert.Equal(t, resp1.GetImage(), resp2.GetImage())
}

// TestEnrichLocalImageInternal_ImageNames ensures that image names are
// populated from the existing image in Central DB when the image
// requires re-enrichment. (ie: when scan has expired)
func TestEnrichLocalImageInternal_ImageNames(t *testing.T) {
	pkgTestUtils.MustUpdateFeature(t, features.FlattenImageData, false)
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	genImageName := func(img string) *storage.ImageName {
		imgName, _, err := utils.GenerateImageNameFromString(img)
		require.NoError(t, err)
		return imgName
	}

	imageEnricherMock := enricherMocks.NewMockImageEnricher(ctrl)
	imageEnricherMock.EXPECT().EnrichWithVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).
		AnyTimes().
		Return(enricher.EnrichmentResult{}, nil)
	imageEnricherMock.EXPECT().EnrichWithSignatureVerificationData(gomock.Any(), gomock.Any()).
		AnyTimes().
		Return(enricher.EnrichmentResult{}, nil)

	imageDSMock := imageDSMocks.NewMockDataStore(ctrl)
	imageDSMock.EXPECT().GetImage(gomock.Any(), gomock.Any()).
		AnyTimes().
		Return(&storage.Image{
			Id:   "fake-id",
			Scan: nil, // A nil scan should trigger a re-scan.
			Names: []*storage.ImageName{
				genImageName("fake/image:A"),
				genImageName("fake/image:B"),
			},
		}, true, nil)

	riskManagerMock := riskManagerMocks.NewMockManager(ctrl)
	riskManagerMock.EXPECT().CalculateRiskAndUpsertImage(gomock.Any()).
		AnyTimes().
		Return(nil)

	s := serviceImpl{
		internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
		enricher:              imageEnricherMock,
		datastore:             imageDSMock,
		riskManager:           riskManagerMock,
	}

	resp, err := s.EnrichLocalImageInternal(ctx, &v1.EnrichLocalImageInternalRequest{
		ImageId:   "fake-id",
		ImageName: genImageName("fake/image:C"),
	})
	require.NoError(t, err)
	// Verify that the names from the cached image are carried forward.
	require.Len(t, resp.GetImage().GetNames(), 3)
}

// TestEnrichLocalImageV2Internal_ImageNames ensures that image names are
// populated from the existing images with the same SHA in Central DB when the image
// requires re-enrichment. (ie: when scan has expired)
func TestEnrichLocalImageV2Internal_ImageNames(t *testing.T) {
	pkgTestUtils.MustUpdateFeature(t, features.FlattenImageData, true)
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	genImageName := func(img string) *storage.ImageName {
		imgName, _, err := utils.GenerateImageNameFromString(img)
		require.NoError(t, err)
		return imgName
	}

	imageEnricherMock := enricherMocks.NewMockImageEnricherV2(ctrl)
	imageEnricherMock.EXPECT().EnrichWithVulnerabilities(gomock.Any(), gomock.Any(), gomock.Any()).
		AnyTimes().
		Return(enricher.EnrichmentResult{}, nil)
	imageEnricherMock.EXPECT().EnrichWithSignatureVerificationData(gomock.Any(), gomock.Any()).
		AnyTimes().
		Return(enricher.EnrichmentResult{}, nil)

	imageDSMock := imageV2DSMocks.NewMockDataStore(ctrl)
	imageDSMock.EXPECT().GetImage(gomock.Any(), gomock.Any()).
		AnyTimes().
		Return(&storage.ImageV2{
			Id:   "fake-id_1",
			Scan: nil, // A nil scan should trigger a re-scan.
		}, true, nil)
	imageDSMock.EXPECT().GetImageNames(gomock.Any(), gomock.Any()).
		AnyTimes().
		Return([]*storage.ImageName{genImageName("fake/image:A"), genImageName("fake/image:B")}, nil)

	riskManagerMock := riskManagerMocks.NewMockManager(ctrl)
	riskManagerMock.EXPECT().CalculateRiskAndUpsertImageV2(gomock.Any()).
		AnyTimes().
		Return(nil)

	connMgrMock := connMgrMocks.NewMockManager(ctrl)
	connMgrMock.EXPECT().AllSensorsHaveCapability(gomock.Any()).AnyTimes().Return(false)

	s := serviceImpl{
		internalScanSemaphore: semaphore.NewWeighted(int64(env.MaxParallelImageScanInternal.IntegerSetting())),
		enricherV2:            imageEnricherMock,
		datastoreV2:           imageDSMock,
		riskManager:           riskManagerMock,
		connManager:           connMgrMock,
	}

	resp, err := s.EnrichLocalImageInternal(ctx, &v1.EnrichLocalImageInternalRequest{
		ImageId:   "fake-id_1",
		ImageName: genImageName("fake/image:C"),
	})
	require.NoError(t, err)
	// Verify that the names from the cached image are carried forward.
	require.Len(t, resp.GetImage().GetNames(), 3)
}

// TestGetImage_IDNormalization ensures that GetImage passes UUID-based IDs through
// unchanged, while still normalizing plain SHA hashes with the "sha256:" prefix.
func TestGetImage_IDNormalization(t *testing.T) {
	cases := map[string]struct {
		requestID  string
		expectedID string
	}{
		"UUID is not mangled with sha256 prefix": {
			requestID:  "faa743bd-0365-54ad-9898-9650fa51b808",
			expectedID: "faa743bd-0365-54ad-9898-9650fa51b808",
		},
		"plain SHA hash is normalized with sha256 prefix": {
			requestID:  "72daaf46f11cc753c4eab981cbf869919bd1fee3d2170a2adeac12400f494728",
			expectedID: "sha256:72daaf46f11cc753c4eab981cbf869919bd1fee3d2170a2adeac12400f494728",
		},
		"sha256-prefixed digest is unchanged": {
			requestID:  "sha256:72daaf46f11cc753c4eab981cbf869919bd1fee3d2170a2adeac12400f494728",
			expectedID: "sha256:72daaf46f11cc753c4eab981cbf869919bd1fee3d2170a2adeac12400f494728",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			imageDSMock := imageDSMocks.NewMockDataStore(ctrl)
			imageDSMock.EXPECT().
				GetImage(gomock.Any(), tc.expectedID).
				Return(&storage.Image{Id: tc.expectedID}, true, nil)

			s := &serviceImpl{mappingDatastore: imageDSMock}

			resp, err := s.GetImage(context.Background(), &v1.GetImageRequest{Id: tc.requestID})
			require.NoError(t, err)
			assert.Equal(t, tc.expectedID, resp.GetId())
		})
	}
}

// TestDeleteImages_V2 ensures that DeleteImages correctly queries for ImageID and SHA
// and broadcasts InvalidateImageCache messages with both fields populated.
func TestDeleteImages_V2(t *testing.T) {
	pkgTestUtils.MustUpdateFeature(t, features.FlattenImageData, true)
	ctx := context.Background()
	ctrl := gomock.NewController(t)

	imageDSV2Mock := imageV2DSMocks.NewMockDataStore(ctrl)
	connMgrMock := connMgrMocks.NewMockManager(ctrl)

	// Expected search results with ImageID and SHA fields
	searchResults := []search.Result{
		{
			ID: "image-uuid-1",
			FieldValues: map[string]string{
				"image sha": "sha256:abc123",
				"image":     "docker.io/library/nginx:latest",
			},
		},
		{
			ID: "image-uuid-2",
			FieldValues: map[string]string{
				"image sha": "sha256:def456",
				"image":     "docker.io/library/redis:latest",
			},
		},
	}

	// Build expected query with selects
	expectedQuery := search.NewQueryBuilder().
		AddStrings(search.ImageName, "docker.io/library/nginx:latest", "docker.io/library/redis:latest").
		ForSearchResults(search.ImageSHA, search.ImageName).
		WithPagination(search.NewPagination().Limit(2)).
		ProtoQuery()

	// Expect Search to be called with the query containing selects
	imageDSV2Mock.EXPECT().Search(gomock.Any(), expectedQuery).Return(searchResults, nil)

	// Expect DeleteImages to be called with the IDs
	imageDSV2Mock.EXPECT().DeleteImages(gomock.Any(), "image-uuid-1", "image-uuid-2").Return(nil)

	// Build expected broadcast message
	expectedMsg := &central.MsgToSensor{
		Msg: &central.MsgToSensor_InvalidateImageCache{
			InvalidateImageCache: &central.InvalidateImageCache{
				ImageKeys: []*central.ImageKey{
					{
						ImageId:       "sha256:abc123",
						ImageIdV2:     "image-uuid-1",
						ImageFullName: "docker.io/library/nginx:latest",
					},
					{
						ImageId:       "sha256:def456",
						ImageIdV2:     "image-uuid-2",
						ImageFullName: "docker.io/library/redis:latest",
					},
				},
			},
		},
	}

	// Expect BroadcastMessage to be called with the expected message
	connMgrMock.EXPECT().BroadcastMessage(expectedMsg)

	s := &serviceImpl{
		datastoreV2: imageDSV2Mock,
		connManager: connMgrMock,
	}

	req := &v1.DeleteImagesRequest{
		Query: &v1.RawQuery{
			Query: "Image:docker.io/library/nginx:latest,docker.io/library/redis:latest",
			Pagination: &v1.Pagination{
				Limit: 2,
			},
		},
		Confirm: true,
	}

	resp, err := s.DeleteImages(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, uint32(2), resp.GetNumDeleted())
	assert.False(t, resp.GetDryRun())
}
