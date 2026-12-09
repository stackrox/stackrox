//go:build sql_integration

package matcher

import (
	"context"
	"testing"

	"github.com/stackrox/rox/central/baseimage/datastore"
	baseImageStore "github.com/stackrox/rox/central/baseimage/store/postgres"
	repoStore "github.com/stackrox/rox/central/baseimage/store/repository/postgres"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/suite"
)

func TestMatcherIntegration(t *testing.T) {
	suite.Run(t, new(MatcherIntegrationSuite))
}

type MatcherIntegrationSuite struct {
	suite.Suite

	pool      *pgtest.TestPostgres
	datastore datastore.DataStore
	repoStore repoStore.Store
	matcher   Matcher
	ctx       context.Context
}

func (s *MatcherIntegrationSuite) SetupSuite() {
	s.ctx = sac.WithAllAccess(context.Background())
	s.pool = pgtest.ForT(s.T())
	s.datastore = datastore.New(baseImageStore.New(s.pool), s.pool)
	s.repoStore = repoStore.New(s.pool)
	s.matcher = New(s.datastore)
}

func (s *MatcherIntegrationSuite) TearDownSuite() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// TestCrossArchitectureMatching verifies the end-to-end multi-arch result: a tag
// promoted to one BaseImage per platform (each with its own layers) matches a
// workload against the base image for the workload's own architecture, and not
// another architecture's. The architecture-specific first_layer_digest index is
// what keeps the two apart, so this exercises the real datastore path.
func (s *MatcherIntegrationSuite) TestCrossArchitectureMatching() {
	repoID := uuid.NewV4().String()
	s.Require().NoError(s.repoStore.Upsert(s.ctx, &storage.BaseImageRepository{
		Id:             repoID,
		RepositoryPath: "registry.redhat.io/ubi8/ubi",
		TagPattern:     "8.*",
	}))

	// Two platforms of the same tag, each with its own distinct layers. os/arch are
	// set but FirstLayerDigest/Layers are derived by the datastore from the digests,
	// mirroring how the watcher promotes tags.
	amd := &storage.BaseImage{
		Id:                    uuid.NewV4().String(),
		BaseImageRepositoryId: repoID,
		Repository:            "registry.redhat.io/ubi8/ubi",
		Tag:                   "8.10",
		Os:                    "linux",
		Architecture:          "amd64",
		Active:                true,
	}
	arm := &storage.BaseImage{
		Id:                    uuid.NewV4().String(),
		BaseImageRepositoryId: repoID,
		Repository:            "registry.redhat.io/ubi8/ubi",
		Tag:                   "8.10",
		Os:                    "linux",
		Architecture:          "arm64",
		Active:                true,
	}
	amdLayers := []string{"sha256:amd-base-1", "sha256:amd-base-2"}
	armLayers := []string{"sha256:arm-base-1", "sha256:arm-base-2"}

	s.Require().NoError(s.datastore.ReplaceByRepository(s.ctx, repoID, map[*storage.BaseImage][]string{
		amd: amdLayers,
		arm: armLayers,
	}, nil))

	// An arm64 workload (the arm base layers plus its own app layer) matches the
	// arm64 base image only.
	armWorkload := append(append([]string{}, armLayers...), "sha256:arm-app")
	armMatches, err := s.matcher.MatchWithBaseImages(s.ctx, armWorkload)
	s.Require().NoError(err)
	s.Require().Len(armMatches, 1)
	s.Equal(arm.GetId(), armMatches[0].GetId())
	s.Equal("arm64", armMatches[0].GetArchitecture())

	// An amd64 workload matches the amd64 base image only.
	amdWorkload := append(append([]string{}, amdLayers...), "sha256:amd-app")
	amdMatches, err := s.matcher.MatchWithBaseImages(s.ctx, amdWorkload)
	s.Require().NoError(err)
	s.Require().Len(amdMatches, 1)
	s.Equal(amd.GetId(), amdMatches[0].GetId())
	s.Equal("amd64", amdMatches[0].GetArchitecture())
}
