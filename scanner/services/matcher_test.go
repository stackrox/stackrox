package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/quay/claircore"
	"github.com/quay/claircore/test"
	"github.com/quay/claircore/toolkit/types/cpe"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/pkg/grpc/testutils"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	indexermocks "github.com/stackrox/rox/scanner/indexer/mocks"
	matchermocks "github.com/stackrox/rox/scanner/matcher/mocks"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type matcherServiceTestSuite struct {
	suite.Suite
	ctx         context.Context
	matcherMock *matchermocks.MockMatcher
	indexerMock *indexermocks.MockIndexer
	mockCtrl    *gomock.Controller
}

func TestMatcherServiceSuite(t *testing.T) {
	suite.Run(t, new(matcherServiceTestSuite))
}
func (s *matcherServiceTestSuite) SetupTest() {
	s.mockCtrl = gomock.NewController(s.T())
	s.ctx = test.Logging(s.T())
	s.matcherMock = matchermocks.NewMockMatcher(s.mockCtrl)
	s.indexerMock = indexermocks.NewMockIndexer(s.mockCtrl)
}

func (s *matcherServiceTestSuite) TearDownTest() {
	s.mockCtrl.Finish()
}

func (s *matcherServiceTestSuite) TestAuthz() {
	testutils.AssertAuthzWorks(s.T(), &matcherService{})
}

func (s *matcherServiceTestSuite) Test_matcherService_NewMatcherService() {
	// when Indexer is nil, empty content is disabled
	srv := NewMatcherService(s.matcherMock, nil)
	s.True(srv.disableEmptyContents)
	// when Indexer is nil, empty content is disabled
	srv = NewMatcherService(s.matcherMock, s.indexerMock)
	s.False(srv.disableEmptyContents)
}

func (s *matcherServiceTestSuite) Test_matcherService_GetVulnerabilities_empty_contents_disabled() {
	// when empty content is disabled and empty contents then error
	srv := NewMatcherService(s.matcherMock, nil)
	s.matcherMock.
		EXPECT().
		Initialized(gomock.Any()).
		Return(nil)
	res, err := srv.GetVulnerabilities(s.ctx, &v4.GetVulnerabilitiesRequest{
		HashId:   "/v4/containerimage/sample-hash-id",
		Contents: nil,
	})
	s.ErrorContains(err, "empty contents is disabled")
	s.Nil(res)
}

func (s *matcherServiceTestSuite) Test_matcherService_GetVulnerabilities_not_initialized() {
	// when matcher is not initialized then error
	srv := NewMatcherService(s.matcherMock, nil)
	s.matcherMock.
		EXPECT().
		Initialized(gomock.Any()).
		Return(errors.New("not initialized"))
	res, err := srv.GetVulnerabilities(s.ctx, &v4.GetVulnerabilitiesRequest{
		HashId:   "/v4/containerimage/sample-hash-id",
		Contents: nil,
	})
	s.ErrorContains(err, "not initialized")
	s.Nil(res)
}

func (s *matcherServiceTestSuite) Test_matcherService_GetVulnerabilities_empty_contents_enabled() {
	emptyCPE := "cpe:2.3:*:*:*:*:*:*:*:*:*:*:*"
	emptyNormalizedVersion := v4.NormalizedVersion{
		Kind: "",
		V:    []int32{0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}

	s.Run("when empty content is enable and empty contents then retrieve index report", func() {
		ir := &claircore.IndexReport{Success: true}
		s.indexerMock.
			EXPECT().
			GetIndexReport(gomock.Any(), gomock.Eq(hashID), false).
			Return(ir, true, nil)
		s.matcherMock.
			EXPECT().
			GetVulnerabilities(gomock.Any(), gomock.Eq(ir)).
			Return(&claircore.VulnerabilityReport{
				Packages: map[string]*claircore.Package{
					"1": {ID: "1", Name: "Foobar"},
				},
			}, nil)
		s.matcherMock.
			EXPECT().
			Initialized(gomock.Any()).
			Return(nil)
		srv := NewMatcherService(s.matcherMock, s.indexerMock)
		res, err := srv.GetVulnerabilities(s.ctx, &v4.GetVulnerabilitiesRequest{
			HashId:   hashID,
			Contents: nil,
		})
		s.NoError(err)
		protoassert.Equal(s.T(), &v4.VulnerabilityReport{
			HashId: hashID,
			Contents: &v4.Contents{
				Packages: map[string]*v4.Package{
					"1": {Id: "1", Name: "Foobar", Kind: "unknown", Cpe: emptyCPE, NormalizedVersion: &emptyNormalizedVersion},
				},
				PackagesDEPRECATED: []*v4.Package{
					{Id: "1", Name: "Foobar", Kind: "unknown", Cpe: emptyCPE, NormalizedVersion: &emptyNormalizedVersion},
				},
			},
			Notes: []v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNKNOWN},
		}, res)

	})

	s.Run("when contents is provided then parse index report and return", func() {
		s.matcherMock.
			EXPECT().
			GetVulnerabilities(gomock.Any(), gomock.Eq(&claircore.IndexReport{
				Packages: map[string]*claircore.Package{
					"1": {ID: "1", Name: "Foobar", CPE: cpe.MustUnbind(emptyCPE)},
				},
			})).
			Return(&claircore.VulnerabilityReport{
				Packages: map[string]*claircore.Package{
					"1": {ID: "1", Name: "Foobar", CPE: cpe.MustUnbind(emptyCPE)},
				},
			}, nil)
		s.matcherMock.
			EXPECT().
			Initialized(gomock.Any()).
			Return(nil)
		srv := NewMatcherService(s.matcherMock, nil)
		res, err := srv.GetVulnerabilities(s.ctx, &v4.GetVulnerabilitiesRequest{
			HashId: hashID,
			Contents: &v4.Contents{
				Packages: map[string]*v4.Package{
					"1": {Id: "1", Name: "Foobar", Cpe: emptyCPE},
				},
			},
		})
		s.NoError(err)
		protoassert.Equal(s.T(), &v4.VulnerabilityReport{
			HashId: hashID,
			Contents: &v4.Contents{
				Packages: map[string]*v4.Package{
					"1": {Id: "1", Name: "Foobar", Kind: "unknown", Cpe: emptyCPE, NormalizedVersion: &emptyNormalizedVersion},
				},
				PackagesDEPRECATED: []*v4.Package{
					{Id: "1", Name: "Foobar", Kind: "unknown", Cpe: emptyCPE, NormalizedVersion: &emptyNormalizedVersion},
				},
			},
			Notes: []v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNKNOWN},
		}, res)

	})
}

func (s *matcherServiceTestSuite) Test_matcherService_GetMetadata() {
	now := time.Now()
	protoNow, err := protocompat.ConvertTimeToTimestampOrError(now)
	s.Require().NoError(err)

	older := now.Add(-time.Hour)
	protoOlder, err := protocompat.ConvertTimeToTimestampOrError(older)
	s.Require().NoError(err)

	s.matcherMock.
		EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(older, nil)
	s.matcherMock.
		EXPECT().
		GetVulnerabilityUpdates(gomock.Any()).
		Return(map[string]time.Time{
			"rhel-vex": now,
			"nvd":      older,
		}, nil)

	srv := NewMatcherService(s.matcherMock, nil)
	res, err := srv.GetMetadata(s.ctx, protocompat.ProtoEmpty())
	s.NoError(err)
	protoassert.Equal(s.T(), &v4.Metadata{
		LastVulnerabilityUpdate: protoOlder,
		VulnerabilityBundleUpdates: []*v4.VulnerabilityBundleUpdate{
			{Name: "nvd", LastUpdate: protoOlder},
			{Name: "rhel-vex", LastUpdate: protoNow},
		},
	}, res)
}

func (s *matcherServiceTestSuite) Test_matcherService_GetMetadata_noBundles() {
	s.matcherMock.
		EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(time.Time{}, nil)
	s.matcherMock.
		EXPECT().
		GetVulnerabilityUpdates(gomock.Any()).
		Return(map[string]time.Time{}, nil)

	srv := NewMatcherService(s.matcherMock, nil)
	res, err := srv.GetMetadata(s.ctx, protocompat.ProtoEmpty())
	s.NoError(err)
	s.Empty(res.GetVulnerabilityBundleUpdates())
}

func (s *matcherServiceTestSuite) Test_matcherService_GetMetadata_bundleUpdatesError() {
	s.matcherMock.
		EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(time.Now(), nil)
	s.matcherMock.
		EXPECT().
		GetVulnerabilityUpdates(gomock.Any()).
		Return(nil, errors.New("some error"))

	srv := NewMatcherService(s.matcherMock, nil)
	res, err := srv.GetMetadata(s.ctx, protocompat.ProtoEmpty())
	s.Error(err)
	s.Nil(res)
}

func (s *matcherServiceTestSuite) Test_matcherService_GetMetadata_error() {
	s.matcherMock.
		EXPECT().
		GetLastVulnerabilityUpdate(gomock.Any()).
		Return(time.Time{}, errors.New("some error"))

	srv := NewMatcherService(s.matcherMock, nil)
	res, err := srv.GetMetadata(s.ctx, protocompat.ProtoEmpty())
	s.Error(err)
	s.Nil(res)
}

func (s *matcherServiceTestSuite) Test_matcherService_notes() {
	dists := []claircore.Distribution{
		{
			DID:       "rhel",
			VersionID: "8",
			Version:   "8",
		},
		{
			DID:       "rhel",
			VersionID: "9",
			Version:   "9",
		},
		{
			DID:       "ubuntu",
			VersionID: "22.04",
			Version:   "22.04 (Jammy)",
		},
		{
			DID:       "debian",
			VersionID: "10",
			Version:   "10 (buster)",
		},
		{
			DID:       "alpine",
			VersionID: "",
			Version:   "3.17",
		},
		{
			DID:       "alpine",
			VersionID: "",
			Version:   "3.18",
		},
		{
			DID:       "alpine",
			VersionID: "3.19",
			Version:   "",
		},
		{
			DID: "hummingbird",
		},
	}

	srv := NewMatcherService(s.matcherMock, nil)

	// Empty notes.
	s.matcherMock.
		EXPECT().
		GetKnownDistributions(gomock.Any()).
		Return(dists)
	notes := srv.notes(s.ctx, &v4.VulnerabilityReport{
		Contents: &v4.Contents{
			Distributions: map[string]*v4.Distribution{
				"0": {
					Did:       "alpine",
					VersionId: "3.18",
				},
			},
		},
	})
	s.Empty(notes)

	// Hummingbird supported via DID-only match (no VersionID in known dist).
	s.matcherMock.
		EXPECT().
		GetKnownDistributions(gomock.Any()).
		Return(dists)
	notes = srv.notes(s.ctx, &v4.VulnerabilityReport{
		Contents: &v4.Contents{
			Distributions: map[string]*v4.Distribution{
				"0": {
					Did:       "hummingbird",
					VersionId: "20251124",
				},
			},
		},
	})
	s.Empty(notes)

	// Unsupported OS.
	s.matcherMock.
		EXPECT().
		GetKnownDistributions(gomock.Any()).
		Return(dists)
	notes = srv.notes(s.ctx, &v4.VulnerabilityReport{
		Contents: &v4.Contents{
			Distributions: map[string]*v4.Distribution{
				"1": {
					Did:       "debian",
					VersionId: "8",
				},
			},
		},
	})
	s.ElementsMatch([]v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNSUPPORTED}, notes)

	// No known OSes is the same as unsupported.
	s.matcherMock.
		EXPECT().
		GetKnownDistributions(gomock.Any()).
		Return([]claircore.Distribution{})
	notes = srv.notes(s.ctx, &v4.VulnerabilityReport{
		Contents: &v4.Contents{
			Distributions: map[string]*v4.Distribution{
				"2": {
					Did:       "alpine",
					VersionId: "3.18",
				},
			},
		},
	})
	s.ElementsMatch([]v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNSUPPORTED}, notes)

	// Unknown OS.
	notes = srv.notes(s.ctx, &v4.VulnerabilityReport{
		Contents: &v4.Contents{
			Distributions: map[string]*v4.Distribution{
				"2": {
					Did:       "alpine",
					VersionId: "3.18",
				},
				"3": {
					Did:       "alpine",
					VersionId: "3.19",
				},
			},
		},
	})
	s.ElementsMatch([]v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNKNOWN}, notes)
}

func (s *matcherServiceTestSuite) Test_matcherService_GetSBOM() {
	s.Run("error on empty request", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.GetSBOM(s.ctx, nil)
		s.ErrorContains(err, "empty request")
	})

	s.Run("error on no id", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.GetSBOM(s.ctx, &v4.GetSBOMRequest{})
		s.ErrorContains(err, "id is required")
	})

	s.Run("error on no name", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.GetSBOM(s.ctx, &v4.GetSBOMRequest{
			Id: "id",
		})
		s.ErrorContains(err, "name is required")
	})

	s.Run("error on no uri", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.GetSBOM(s.ctx, &v4.GetSBOMRequest{
			Id:   "id",
			Name: "name",
		})
		s.ErrorContains(err, "uri is required")
	})

	s.Run("error on empty contents", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.GetSBOM(s.ctx, &v4.GetSBOMRequest{
			Id:   "id",
			Name: "name",
			Uri:  "uri",
		})
		s.ErrorContains(err, "contents are required")

	})

	s.Run("error when sbom generation fails", func() {
		s.matcherMock.EXPECT().GetSBOM(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("broken"))
		srv := NewMatcherService(s.matcherMock, nil)
		_, err := srv.GetSBOM(s.ctx, &v4.GetSBOMRequest{
			Id:       "id",
			Name:     "name",
			Uri:      "uri",
			Contents: &v4.Contents{},
		})
		s.ErrorContains(err, "broken")
	})

	s.Run("success", func() {
		fakeSbomB := []byte("fake sbom")
		s.matcherMock.EXPECT().GetSBOM(gomock.Any(), gomock.Any(), gomock.Any()).Return(fakeSbomB, nil)
		srv := NewMatcherService(s.matcherMock, nil)
		res, err := srv.GetSBOM(s.ctx, &v4.GetSBOMRequest{
			Id:       "id",
			Name:     "name",
			Uri:      "uri",
			Contents: &v4.Contents{},
		})
		s.Require().NoError(err)
		s.Equal(res.GetSbom(), fakeSbomB)
	})
}

func (s *matcherServiceTestSuite) Test_matcherService_ScanSBOM() {
	// Minimal valid SPDX 2.3 JSON document.
	validSPDX := []byte(`{
		"spdxVersion": "SPDX-2.3",
		"dataLicense": "CC0-1.0",
		"SPDXID": "SPDXRef-DOCUMENT",
		"name": "test",
		"documentNamespace": "https://example.com/test",
		"creationInfo": {
			"created": "2024-01-01T00:00:00Z",
			"creators": ["Tool: test"]
		}
	}`)

	s.Run("error on nil request", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.ScanSBOM(s.ctx, nil)
		s.ErrorContains(err, "empty request")
	})

	s.Run("error on empty sbom", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.ScanSBOM(s.ctx, &v4.ScanSBOMRequest{})
		s.ErrorContains(err, "sbom is required")
	})

	s.Run("error on unsupported media type", func() {
		srv := NewMatcherService(nil, nil)
		_, err := srv.ScanSBOM(s.ctx, &v4.ScanSBOMRequest{
			Sbom:      []byte("data"),
			MediaType: "application/json",
		})
		s.ErrorContains(err, "unsupported media type")
	})

	s.Run("error when matcher not initialized", func() {
		s.matcherMock.EXPECT().Initialized(gomock.Any()).Return(errors.New("not initialized"))
		srv := NewMatcherService(s.matcherMock, nil)
		_, err := srv.ScanSBOM(s.ctx, &v4.ScanSBOMRequest{
			Sbom:      validSPDX,
			MediaType: "application/spdx+json",
		})
		st, ok := status.FromError(err)
		s.Require().True(ok)
		s.Equal(codes.FailedPrecondition, st.Code())
	})

	s.Run("error on invalid sbom content", func() {
		s.matcherMock.EXPECT().Initialized(gomock.Any()).Return(nil)
		s.matcherMock.EXPECT().
			DecodeSBOM(gomock.Any(), gomock.Any()).
			Return(nil, errors.New("decode error"))
		srv := NewMatcherService(s.matcherMock, nil)
		_, err := srv.ScanSBOM(s.ctx, &v4.ScanSBOMRequest{
			Sbom:      []byte("not valid json"),
			MediaType: "application/spdx+json",
		})
		s.Error(err)
	})

	s.Run("success", func() {
		s.matcherMock.EXPECT().Initialized(gomock.Any()).Return(nil)
		s.matcherMock.EXPECT().
			DecodeSBOM(gomock.Any(), gomock.Any()).
			Return(&claircore.IndexReport{}, nil)
		s.matcherMock.EXPECT().
			GetVulnerabilities(gomock.Any(), gomock.Any()).
			Return(&claircore.VulnerabilityReport{}, nil)
		srv := NewMatcherService(s.matcherMock, nil)
		res, err := srv.ScanSBOM(s.ctx, &v4.ScanSBOMRequest{
			Sbom:      validSPDX,
			MediaType: "application/spdx+json",
		})
		s.Require().NoError(err)
		s.NotNil(res.GetVulnerabilityReport())
	})
}
