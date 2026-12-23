//go:build sql_integration

package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	administrationEventDS "github.com/stackrox/rox/central/administration/events/datastore"
	alertStore "github.com/stackrox/rox/central/alert/datastore"
	apitokenDS "github.com/stackrox/rox/central/apitoken/datastore"
	apitokenTestutils "github.com/stackrox/rox/central/apitoken/testutils"
	clusterStore "github.com/stackrox/rox/central/cluster/datastore"
	clusterHealthPostgresStore "github.com/stackrox/rox/central/cluster/store/clusterhealth/postgres"
	deploymentStore "github.com/stackrox/rox/central/deployment/datastore"
	discoveredClustersDS "github.com/stackrox/rox/central/discoveredclusters/datastore"
	imageV2Datastore "github.com/stackrox/rox/central/imagev2/datastore"
	workloadHistoryDS "github.com/stackrox/rox/central/imagev2/workloadhistory/datastore"
	podStore "github.com/stackrox/rox/central/pod/datastore"
	processIndicatorDatastore "github.com/stackrox/rox/central/processindicator/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stackrox/rox/pkg/fixtures/fixtureconsts"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/protoconv"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/suite"
)

const orphanWindow = 30 * time.Minute

type PostgresPruningSuite struct {
	suite.Suite
	ctx    context.Context
	testDB *pgtest.TestPostgres
}

func TestPruning(t *testing.T) {
	suite.Run(t, new(PostgresPruningSuite))
}

func (s *PostgresPruningSuite) SetupTest() {
	s.testDB = pgtest.ForT(s.T())
	s.ctx = sac.WithAllAccess(context.Background())
}

func (s *PostgresPruningSuite) TestPruneClusterHealthStatuses() {
	clusterDS, err := clusterStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Nil(err)

	clusterID, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testCluster", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	clusterHealthStore := clusterHealthPostgresStore.New(s.testDB.DB)
	healthStatuses := []*storage.ClusterHealthStatus{
		{
			Id:                 clusterID,
			SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY,
		},
		{
			Id:                    fixtureconsts.Cluster1,
			SensorHealthStatus:    storage.ClusterHealthStatus_HEALTHY,
			CollectorHealthStatus: storage.ClusterHealthStatus_HEALTHY,
		},
		{
			Id:                 fixtureconsts.Cluster2,
			SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY,
		},
	}

	err = clusterHealthStore.UpsertMany(s.ctx, healthStatuses)
	s.Nil(err)

	count, err := clusterHealthStore.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	s.Equal(count, 3)
	exists, err := clusterHealthStore.Exists(s.ctx, fixtureconsts.Cluster2)
	s.Nil(err)
	s.True(exists)

	PruneClusterHealthStatuses(s.ctx, s.testDB.DB)

	count, err = clusterHealthStore.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	s.Equal(count, 1)
	exists, err = clusterHealthStore.Exists(s.ctx, fixtureconsts.Cluster2)
	s.Nil(err)
	s.False(exists)
}

func (s *PostgresPruningSuite) TestGetOrphanedAlertIDs() {
	alertDS := alertStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)

	deploymentDS, err := deploymentStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Nil(err)

	deploymentID := "2c507da1-b882-48cc-8143-b74e14c5cd4f"
	s.NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: deploymentID}))

	now := protocompat.TimestampNow()
	old := protoconv.ConvertTimeToTimestamp(time.Now().Add(-2 * orphanWindow))

	cases := []struct {
		name           string
		alert          *storage.Alert
		shouldBePruned bool
	}{
		{
			name: "base",
			alert: &storage.Alert{
				Id:             uuid.NewV4().String(),
				LifecycleStage: storage.LifecycleStage_DEPLOY,
				State:          storage.ViolationState_ACTIVE,
				Time:           old,
				Entity: &storage.Alert_Deployment_{
					Deployment: &storage.Alert_Deployment{
						Id: "i-do-not-exist",
					},
				},
			},
			shouldBePruned: true,
		},
		{
			name: "matches deployment id",
			alert: &storage.Alert{
				Id:             uuid.NewV4().String(),
				LifecycleStage: storage.LifecycleStage_DEPLOY,
				State:          storage.ViolationState_ACTIVE,
				Time:           old,
				Entity: &storage.Alert_Deployment_{
					Deployment: &storage.Alert_Deployment{
						Id: deploymentID,
					},
				},
			},
			shouldBePruned: false,
		},
		{
			name: "not in orphan window",
			alert: &storage.Alert{
				Id:             uuid.NewV4().String(),
				LifecycleStage: storage.LifecycleStage_DEPLOY,
				State:          storage.ViolationState_ACTIVE,
				Time:           now,
				Entity: &storage.Alert_Deployment_{
					Deployment: &storage.Alert_Deployment{
						Id: "i-do-not-exist",
					},
				},
			},
			shouldBePruned: false,
		},
		{
			name: "not the right state",
			alert: &storage.Alert{
				Id:             uuid.NewV4().String(),
				LifecycleStage: storage.LifecycleStage_DEPLOY,
				State:          storage.ViolationState_RESOLVED,
				Time:           old,
				Entity: &storage.Alert_Deployment_{
					Deployment: &storage.Alert_Deployment{
						Id: "i-do-not-exist",
					},
				},
			},
			shouldBePruned: false,
		},
		{
			name: "not the right lifecycle",
			alert: &storage.Alert{
				Id:             uuid.NewV4().String(),
				LifecycleStage: storage.LifecycleStage_RUNTIME,
				State:          storage.ViolationState_RESOLVED,
				Time:           old,
				Entity: &storage.Alert_Deployment_{
					Deployment: &storage.Alert_Deployment{
						Id: "i-do-not-exist",
					},
				},
			},
			shouldBePruned: false,
		},
	}
	for _, c := range cases {
		s.Run(c.name, func() {
			s.NoError(alertDS.UpsertAlert(s.ctx, c.alert))
			idsToResolve, err := GetOrphanedAlertIDs(s.ctx, s.testDB.DB, orphanWindow)
			s.NoError(err)
			if c.shouldBePruned {
				s.Contains(idsToResolve, c.alert.GetId())
			} else {
				s.NotContains(idsToResolve, c.alert.GetId())
			}
			s.NoError(alertDS.DeleteAlerts(s.ctx, c.alert.GetId()))
		})
	}
}

func (s *PostgresPruningSuite) TestGetOrphanedPodIDs() {
	podDS := podStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)

	clusterDS, err := clusterStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Nil(err)

	clusterID1, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanPodCluster1", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	clusterID2, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanPodCluster2", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	// Add some pods to Cluster 1
	cluster1PodCount := 20
	cluster2PodCount := 15

	s.addSomePods(podDS, clusterID1, cluster1PodCount)
	s.addSomePods(podDS, clusterID2, cluster2PodCount)

	// No pods orphaned
	idsToPrune, err := GetOrphanedPodIDs(s.ctx, s.testDB.DB)
	s.Nil(err)
	s.Equal(len(idsToPrune), 0)

	// cluster 2 pods orphaned
	err = clusterDS.RemoveCluster(s.ctx, clusterID2, nil)
	s.Nil(err)
	idsToPrune, err = GetOrphanedPodIDs(s.ctx, s.testDB.DB)
	s.Nil(err)
	s.Equal(len(idsToPrune), cluster2PodCount)
}

func (s *PostgresPruningSuite) TestGetOrphanedDeploymentIDs() {
	deploymentDS, err := deploymentStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Require().NoError(err)

	clusterDS, err := clusterStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Require().NoError(err)

	liveClusterID, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanDeploymentCluster", MainImage: "docker.io/stackrox/rox:latest"})
	s.Require().NoError(err)

	// Deployment tied to a live cluster - never orphaned.
	liveDeploymentID := uuid.NewV4().String()
	s.Require().NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: liveDeploymentID, ClusterId: liveClusterID}))

	// Deployments whose clusterid has no matching cluster row - orphaned. This mirrors
	// the field scenario where a cluster is hard-deleted but its deployments survive.
	orphanClusterID := fixtureconsts.Cluster1
	orphanedIDs := set.NewStringSet()
	for range 3 {
		id := uuid.NewV4().String()
		orphanedIDs.Add(id)
		s.Require().NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: id, ClusterId: orphanClusterID}))
	}

	orphaned, err := GetOrphanedDeploymentIDs(s.ctx, s.testDB.DB)
	s.Require().NoError(err)

	got := set.NewStringSet()
	for _, d := range orphaned {
		got.Add(d.ID)
		s.Equal(orphanClusterID, d.ClusterID)
	}
	s.Equal(orphanedIDs, got)
	s.NotContains(got.AsSlice(), liveDeploymentID)
}

// A deployment with a NULL clusterid must not abort the sweep; it is orphaned (no matching
// cluster row) and must be returned with an empty ClusterID.
func (s *PostgresPruningSuite) TestGetOrphanedDeploymentIDsHandlesNullClusterID() {
	deploymentDS, err := deploymentStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Require().NoError(err)

	// Upsert with a non-matching cluster id, then null out the collumn, to verify
	// the pruning works in the unlikely case deployments without clusterid made it to the DB
	nullClusterDeploymentID := uuid.NewV4().String()
	s.Require().NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: nullClusterDeploymentID, ClusterId: fixtureconsts.Cluster1}))
	_, err = s.testDB.DB.Exec(s.ctx, "UPDATE deployments SET clusterid = NULL WHERE id = $1", nullClusterDeploymentID)
	s.Require().NoError(err)

	orphaned, err := GetOrphanedDeploymentIDs(s.ctx, s.testDB.DB)
	s.Require().NoError(err)

	got := set.NewStringSet()
	for _, d := range orphaned {
		got.Add(d.ID)
		if d.ID == nullClusterDeploymentID {
			s.Empty(d.ClusterID)
		}
	}
	s.Contains(got.AsSlice(), nullClusterDeploymentID)
}

func (s *PostgresPruningSuite) TestRemoveOrphanedProcesses() {
	cases := []struct {
		name              string
		initialProcesses  []*storage.ProcessIndicator
		initialPlops      []*storage.ProcessListeningOnPortStorage
		deployments       set.FrozenStringSet
		pods              set.FrozenStringSet
		expectedDeletions []string
	}{
		{
			name: "no deployments nor pods - remove all old indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 1*time.Hour, fixtureconsts.Deployment5, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				fixtures.GetPlopStorage1(),
				fixtures.GetPlopStorage2(),
				fixtures.GetPlopStorage3(),
				fixtures.GetPlopStorage4(),
				fixtures.GetPlopStorage5(),
				fixtures.GetPlopStorage6(),
			},
			deployments:       set.NewFrozenStringSet(),
			pods:              set.NewFrozenStringSet(),
			expectedDeletions: []string{fixtureconsts.ProcessIndicatorID1, fixtureconsts.ProcessIndicatorID2, fixtureconsts.ProcessIndicatorID3},
		},
		{
			name: "no deployments nor pods - remove no new orphaned indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 20*time.Minute, fixtureconsts.Deployment6, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 20*time.Minute, fixtureconsts.Deployment5, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 20*time.Minute, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				fixtures.GetPlopStorage1(),
				fixtures.GetPlopStorage2(),
				fixtures.GetPlopStorage3(),
			},
			deployments:       set.NewFrozenStringSet(),
			pods:              set.NewFrozenStringSet(),
			expectedDeletions: nil,
		},
		{
			name: "all pods separate deployments - remove no indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 1*time.Hour, fixtureconsts.Deployment5, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				fixtures.GetPlopStorage1(),
				fixtures.GetPlopStorage2(),
				fixtures.GetPlopStorage3(),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment6, fixtureconsts.Deployment5, fixtureconsts.Deployment3),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1, fixtureconsts.PodUID2, fixtureconsts.PodUID3),
			expectedDeletions: nil,
		},
		{
			name: "all pods same deployment - remove no indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment6),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1, fixtureconsts.PodUID2, fixtureconsts.PodUID3),
			expectedDeletions: nil,
		},
		{
			name: "some pods separate deployments - remove some indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 20*time.Minute, fixtureconsts.Deployment5, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				fixtures.GetPlopStorage1(),
				fixtures.GetPlopStorage2(),
				fixtures.GetPlopStorage3(),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment3),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID3),
			expectedDeletions: []string{fixtureconsts.ProcessIndicatorID1},
		},
		{
			name: "some pods same deployment - remove some indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 20*time.Minute, fixtureconsts.Deployment6, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment6, fixtureconsts.PodUID3),
			},
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				fixtures.GetPlopStorage1(),
				fixtures.GetPlopStorage2(),
				fixtures.GetPlopStorage3(),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment6),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID3),
			expectedDeletions: []string{fixtureconsts.ProcessIndicatorID1},
		},
	}
	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {

			s.testDB = pgtest.ForT(s.T())
			// Add deployments if necessary
			deploymentDS, err := deploymentStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
			s.Require().NoError(err)
			for deploymentID := range c.deployments.All() {
				s.Require().NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: deploymentID, ClusterId: fixtureconsts.Cluster1}))
			}

			podDS := podStore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
			for podID := range c.pods.All() {
				err := podDS.UpsertPod(s.ctx, &storage.Pod{Id: podID, ClusterId: fixtureconsts.Cluster1})
				s.Require().NoError(err)
			}

			processDatastore := processIndicatorDatastore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
			s.Require().NoError(processDatastore.AddProcessIndicators(s.ctx, c.initialProcesses...))
			countFromDB, err := processDatastore.Count(s.ctx, nil)
			s.Require().NoError(err)
			s.Require().Equal(len(c.initialProcesses), countFromDB)

			idsToDelete, err := GetOrphanedProcessIDsByDeployment(s.ctx, s.testDB.DB, orphanWindow)
			s.Require().NoError(err)
			idsByPod, err := GetOrphanedProcessIDsByPod(s.ctx, s.testDB.DB, orphanWindow)
			s.Require().NoError(err)
			idsToDelete = append(idsToDelete, idsByPod...)
			slices.Sort(idsToDelete)
			s.Require().ElementsMatch(c.expectedDeletions, slices.Compact(idsToDelete))

			// Cleanup
			var cleanupIDs []string
			for _, process := range c.initialProcesses {
				cleanupIDs = append(cleanupIDs, process.GetId())
			}
			s.Require().NoError(processDatastore.RemoveProcessIndicators(s.ctx, cleanupIDs, processIndicatorDatastore.RemovalReasonProcessFilter))

			for deploymentID := range c.deployments.All() {
				s.Require().NoError(deploymentDS.RemoveDeployment(s.ctx, fixtureconsts.Cluster1, deploymentID))
			}

			for podID := range c.pods.All() {
				s.Require().NoError(podDS.RemovePod(s.ctx, podID))
			}
		})
	}
}

func (s *PostgresPruningSuite) TestPruneDiscoveredClusters() {
	datastore := discoveredClustersDS.GetTestPostgresDataStore(s.T(), s.testDB)

	clusters := []*storage.DiscoveredCluster{
		// Should be subject to pruning.
		{
			Id:            "cd118b6d-0b2e-5ab1-b1fc-c992d58eda9f",
			LastUpdatedAt: protoconv.TimeBeforeDays(2),
		},
		// Should not be subject to pruning.
		{
			Id:            "460c8808-9f70-51e7-9f3a-973f44ab8595",
			LastUpdatedAt: protoconv.ConvertTimeToTimestamp(time.Now()),
		},
		// Should be subject to pruning.
		{
			Id:            "a10c6cae-c72f-58a3-bd86-dc0363990fe6",
			LastUpdatedAt: protoconv.ConvertTimeToTimestamp(time.Now().Add(-(24*time.Hour + 30*time.Minute))),
		},
		// Should not be subject to pruning.
		{
			Id:            "5e2ab54d-0a19-5f31-9093-136d49b6bd94",
			LastUpdatedAt: protoconv.ConvertTimeToTimestamp(time.Now().Add(-23 * time.Hour)),
		},
		// Should be subject to pruning.
		{
			Id:            "8e1876a3-a0c0-56c3-bccc-961d89f80220",
			LastUpdatedAt: protoconv.TimeBeforeDays(12),
		},
		// Should be subject to pruning.
		{
			Id:            "396ad8a4-1cd5-5c2d-9176-bd831c7cc0d7",
			LastUpdatedAt: protoconv.TimeBeforeDays(365),
		},
	}
	s.Require().NoError(discoveredClustersDS.UpsertTestDiscoveredClusters(s.ctx, s.T(),
		datastore, clusters...))

	PruneDiscoveredClusters(s.ctx, s.testDB, 24*time.Hour)

	storedClusters, err := datastore.ListDiscoveredClusters(s.ctx, search.EmptyQuery())
	s.NoError(err)
	protoassert.ElementsMatch(s.T(), []*storage.DiscoveredCluster{clusters[1], clusters[3]}, storedClusters)
}

func (s *PostgresPruningSuite) TestPruneAdministrationEvents() {
	datastore := administrationEventDS.GetTestPostgresDataStore(s.T(), s.testDB)

	events := []*storage.AdministrationEvent{
		// Should not be subject to pruning.
		{
			Id:             "cd118b6d-0b2e-5ab1-b1fc-c992d58eda9f",
			LastOccurredAt: protoconv.TimeBeforeDays(2),
		},
		// Should not be subject to pruning.
		{
			Id:             "460c8808-9f70-51e7-9f3a-973f44ab8595",
			LastOccurredAt: protoconv.ConvertTimeToTimestamp(time.Now()),
		},
		// Should be subject to pruning.
		{
			Id:             "a10c6cae-c72f-58a3-bd86-dc0363990fe6",
			LastOccurredAt: protoconv.ConvertTimeToTimestamp(time.Now().Add(-(96*24*time.Hour + 30*time.Minute))),
		},
		// Should not be subject to pruning.
		{
			Id:             "5e2ab54d-0a19-5f31-9093-136d49b6bd94",
			LastOccurredAt: protoconv.TimeBeforeDays(3),
		},
		// Should not be subject to pruning.
		{
			Id:             "13d24bd2-1373-57b3-af07-066cdd65d226",
			LastOccurredAt: protoconv.ConvertTimeToTimestamp(time.Now().Add(4 * 24 * time.Hour)),
		},
		// Should be subject to pruning.
		{
			Id:             "8e1876a3-a0c0-56c3-bccc-961d89f80220",
			LastOccurredAt: protoconv.TimeBeforeDays(12),
		},
		// Should be subject to pruning.
		{
			Id:             "396ad8a4-1cd5-5c2d-9176-bd831c7cc0d7",
			LastOccurredAt: protoconv.TimeBeforeDays(365),
		},
	}
	s.Require().NoError(administrationEventDS.UpsertTestEvents(s.ctx, s.T(),
		datastore, events...))

	PruneAdministrationEvents(s.ctx, s.testDB, 4*24*time.Hour)

	storedEvents, err := datastore.ListEvents(s.ctx, search.EmptyQuery())
	s.NoError(err)
	protoassert.ElementsMatch(s.T(), []*storage.AdministrationEvent{events[0], events[1], events[3], events[4]}, storedEvents)
}

func (s *PostgresPruningSuite) TestPruneAPITokens() {
	datastore := apitokenDS.NewTestPostgres(s.T(), s.testDB)
	now := time.Now()
	notExpired := now.Add(48 * time.Hour)
	isExpired := now.Add(-48 * time.Hour)
	tokens := []*storage.TokenMetadata{
		// Should be subject to pruning.
		apitokenTestutils.GenerateToken(s.T(), now, isExpired, false),
		// Should not be subject to pruning.
		apitokenTestutils.GenerateToken(s.T(), now, notExpired, false),
		// Should be subject to pruning.
		apitokenTestutils.GenerateToken(s.T(), now, notExpired, true),
		// Should not be subject to pruning.
		apitokenTestutils.GenerateToken(s.T(), now, notExpired, false),
	}
	for _, token := range tokens {
		err := datastore.AddToken(s.ctx, token)
		s.Require().NoError(err)
	}

	PruneInvalidAPITokens(s.ctx, s.testDB, 24*time.Hour)

	storedTokens, err := datastore.SearchRawTokens(s.ctx, search.EmptyQuery())
	s.Require().NoError(err)
	protoassert.ElementsMatch(s.T(), []*storage.TokenMetadata{tokens[1], tokens[3]}, storedTokens)
}

// Helper functions.

func (s *PostgresPruningSuite) addSomePods(podDS podStore.DataStore, clusterID string, numberPods int) {
	for range numberPods {
		pod := &storage.Pod{
			Id:        uuid.NewV4().String(),
			ClusterId: clusterID,
		}
		err := podDS.UpsertPod(s.ctx, pod)
		s.Nil(err)
	}
}

func newIndicatorWithDeployment(id string, age time.Duration, deploymentID string) *storage.ProcessIndicator {
	return &storage.ProcessIndicator{
		Id:            id,
		DeploymentId:  deploymentID,
		ContainerName: "",
		PodId:         "",
		Signal: &storage.ProcessSignal{
			Time: protoconv.NowMinus(age),
		},
	}
}

func newIndicatorWithDeploymentAndPod(id string, age time.Duration, deploymentID, podUID string) *storage.ProcessIndicator {
	indicator := newIndicatorWithDeployment(id, age, deploymentID)
	indicator.PodUid = podUID
	return indicator
}

func (s *PostgresPruningSuite) TestPruneImageWorkloadHistory() {
	ds := workloadHistoryDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	now := time.Now()
	oldest := newImageWorkloadHistory("image-1", now.Add(-2*time.Minute))
	middle := newImageWorkloadHistory("image-1", now.Add(-time.Minute))
	newest := newImageWorkloadHistory("image-1", now)
	otherImage := newImageWorkloadHistory("image-2", now.Add(-time.Hour))
	s.Require().NoError(ds.Upsert(s.ctx, oldest, middle, newest, otherImage))

	PruneImageWorkloadHistory(s.ctx, s.testDB.DB, 1)

	// Pruning should only leave the newest entry for each image.
	history, err := ds.GetByImageID(s.ctx, "image-1")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{newest}, history)

	// Pruning should only leave the newest entry for each image.
	history, err = ds.GetByImageID(s.ctx, "image-2")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{otherImage}, history)
}

func (s *PostgresPruningSuite) TestPruneImageWorkloadHistoryKeepsNewestK() {
	ds := workloadHistoryDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	now := time.Now()
	oldest := newImageWorkloadHistory("image-1", now.Add(-4*time.Minute))
	secondOldest := newImageWorkloadHistory("image-1", now.Add(-3*time.Minute))
	thirdOldest := newImageWorkloadHistory("image-1", now.Add(-2*time.Minute))
	newest := newImageWorkloadHistory("image-1", now.Add(-time.Minute))
	// Exactly K entries: unchanged.
	image2Older := newImageWorkloadHistory("image-2", now.Add(-2*time.Minute))
	image2Newer := newImageWorkloadHistory("image-2", now.Add(-time.Minute))
	// Fewer than K entries: unchanged.
	image3 := newImageWorkloadHistory("image-3", now)
	s.Require().NoError(ds.Upsert(s.ctx, oldest, secondOldest, thirdOldest, newest, image2Older, image2Newer, image3))

	PruneImageWorkloadHistory(s.ctx, s.testDB.DB, 2)

	// Pruning should keep the up-to K most recent history entries per image,
	// ordered by increasing age.
	history, err := ds.GetByImageID(s.ctx, "image-1")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{newest, thirdOldest}, history)

	// Pruning should keep the up-to K most recent history entries per image,
	// ordered by increasing age. (exact count match -> no change)
	history, err = ds.GetByImageID(s.ctx, "image-2")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{image2Newer, image2Older}, history)

	// Pruning should keep the up-to K most recent history entries per image,
	// ordered by increasing age. (less than K -> no change)
	history, err = ds.GetByImageID(s.ctx, "image-3")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{image3}, history)
}

func (s *PostgresPruningSuite) TestPruneImageWorkloadHistoryTieBreaksByID() {
	ds := workloadHistoryDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	removedAt := time.Now()
	first := newImageWorkloadHistory("image-1", removedAt)
	second := newImageWorkloadHistory("image-1", removedAt)
	// Ties on removed_at are ordered by id descending, so the larger id is kept.
	keep := first
	if second.GetId() > first.GetId() {
		keep = second
	}
	s.Require().NoError(ds.Upsert(s.ctx, first, second))

	PruneImageWorkloadHistory(s.ctx, s.testDB.DB, 1)

	history, err := ds.GetByImageID(s.ctx, "image-1")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{keep}, history)
}

func (s *PostgresPruningSuite) TestPruneOrphanedImageWorkloadHistory() {
	imageV2DS := imageV2Datastore.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	s.Require().NoError(imageV2DS.UpsertImage(s.ctx, &storage.ImageV2{Id: "image-1"}))

	ds := workloadHistoryDS.GetTestPostgresDataStore(s.T(), s.testDB.DB)
	existing := newImageWorkloadHistory("image-1", time.Now())
	orphaned := newImageWorkloadHistory("image-2", time.Now())
	s.Require().NoError(ds.Upsert(s.ctx, existing, orphaned))

	// Capture state of image workload history before
	historyBefore, err := ds.GetByImageIDs(s.ctx, []string{"image-1", "image-2"})
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{existing}, historyBefore["image-1"])
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{orphaned}, historyBefore["image-2"])

	PruneOrphanedImageWorkloadHistory(s.ctx, s.testDB.DB)

	history, err := ds.GetByImageID(s.ctx, "image-1")
	s.Require().NoError(err)
	protoassert.SlicesEqual(s.T(), []*storage.ImageWorkloadHistory{existing}, history)

	history, err = ds.GetByImageID(s.ctx, "image-2")
	s.Require().NoError(err)
	s.Empty(history)
}

func newImageWorkloadHistory(imageID string, removedAt time.Time) *storage.ImageWorkloadHistory {
	return &storage.ImageWorkloadHistory{
		Id:        uuid.NewV4().String(),
		ImageIdV2: imageID,
		RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&removedAt),
	}
}
