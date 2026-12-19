//go:build sql_integration

package datastore

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	nodeCVEDS "github.com/stackrox/rox/central/cve/node/datastore"
	nodeCVEPostgres "github.com/stackrox/rox/central/cve/node/datastore/store/postgres"
	pgStore "github.com/stackrox/rox/central/node/datastore/store/postgres"
	nodeComponentDS "github.com/stackrox/rox/central/nodecomponent/datastore"
	nodeComponentPostgres "github.com/stackrox/rox/central/nodecomponent/datastore/store/postgres"
	"github.com/stackrox/rox/central/ranking"
	mockRisks "github.com/stackrox/rox/central/risk/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/cve"
	pkgCVE "github.com/stackrox/rox/pkg/cve"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stackrox/rox/pkg/fixtures/fixtureconsts"
	"github.com/stackrox/rox/pkg/nodes/converter"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/scancomponent"
	pkgSearch "github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/scoped"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

func TestNodeDataStoreWithPostgres(t *testing.T) {
	suite.Run(t, new(NodePostgresDataStoreTestSuite))
}

type NodePostgresDataStoreTestSuite struct {
	suite.Suite

	ctx                context.Context
	db                 postgres.DB
	datastore          DataStore
	mockCtrl           *gomock.Controller
	mockRisk           *mockRisks.MockDataStore
	componentDataStore nodeComponentDS.DataStore
	nodeCVEDataStore   nodeCVEDS.DataStore
}

func (suite *NodePostgresDataStoreTestSuite) SetupSuite() {

	suite.ctx = context.Background()
}

func (suite *NodePostgresDataStoreTestSuite) SetupTest() {
	suite.db = pgtest.ForT(suite.T())

	suite.mockCtrl = gomock.NewController(suite.T())
	suite.mockRisk = mockRisks.NewMockDataStore(suite.mockCtrl)
	storage := pgStore.New(suite.db, false, concurrency.NewKeyFence())
	suite.datastore = NewWithPostgres(storage, suite.mockRisk, ranking.NewRanker(), ranking.NewRanker())

	componentStorage := nodeComponentPostgres.New(suite.db)
	suite.componentDataStore = nodeComponentDS.New(componentStorage, suite.mockRisk, ranking.NewRanker())

	cveStorage := nodeCVEPostgres.New(suite.db)
	cveDataStore, err := nodeCVEDS.New(cveStorage, concurrency.NewKeyFence())
	suite.NoError(err)
	suite.nodeCVEDataStore = cveDataStore
}

func (suite *NodePostgresDataStoreTestSuite) TearDownTest() {
	suite.mockCtrl.Finish()
	suite.db.Close()
}

// TestConcurrentUpsertNode_KeyedMutexPreventsRegression is the datastore-layer counterpart of
// store_test.go's TestStore_ConcurrentUpsert_BypassingOuterLock. That test proves the store layer alone has
// a check-then-act race in isUpdated(): the read-old-scan-and-decide step isn't covered by the store's own
// keyFence lock. This test drives the same workload through UpsertNode, the production call path, which
// wraps the entire read-decide-write sequence in a per-node-ID keyedMutex (see UpsertNode in
// datastore_impl.go). Every caller in this codebase reaches the store exclusively through UpsertNode, so
// this path determines whether concurrent upserts can regress scan_time; the test asserts scan_time never
// regresses even under heavy concurrency.
func (suite *NodePostgresDataStoreTestSuite) TestConcurrentUpsertNode_KeyedMutexPreventsRegression() {
	allowAllCtx := sac.WithAllAccess(context.Background())

	node := getTestNodeForPostgres(fixtureconsts.Node1, "concurrent-node")
	baseTime := time.Now().Add(-24 * time.Hour)
	node.Scan.ScanTime = protocompat.ConvertTimeToTimestampOrNil(&baseTime)
	suite.NoError(suite.datastore.UpsertNode(allowAllCtx, node))

	const iterations = 500
	const freshWriters = 4
	const metaWriters = 4
	var wg sync.WaitGroup
	// A writer that fails leaves the intended workload incomplete, so a zero regression count would be
	// meaningless. Track upsert failures and assert none happened.
	var upsertFailures atomic.Int64

	// Simulates the nodeindex pipeline: always a fresh, monotonically increasing ScanTime.
	for w := range freshWriters {
		wg.Go(func() {
			for i := range iterations {
				fresh := node.CloneVT()
				t := baseTime.Add(time.Duration(w*iterations+i+1) * time.Millisecond)
				fresh.Scan.ScanTime = protocompat.ConvertTimeToTimestampOrNil(&t)
				if err := suite.datastore.UpsertNode(allowAllCtx, fresh); err != nil {
					upsertFailures.Add(1)
				}
			}
		})
	}

	// Simulates the nodes pipeline: frequent metadata-only churn, Scan explicitly nil.
	for w := range metaWriters {
		wg.Go(func() {
			for i := range iterations {
				metaOnly := node.CloneVT()
				metaOnly.Scan = nil
				metaOnly.Labels = map[string]string{"writer": fmt.Sprintf("%d-%d", w, i)}
				if err := suite.datastore.UpsertNode(allowAllCtx, metaOnly); err != nil {
					upsertFailures.Add(1)
				}
			}
		})
	}

	var regressions atomic.Int64
	stop := make(chan struct{})
	var pollWG sync.WaitGroup
	for range 2 {
		pollWG.Go(func() {
			lastSeen := baseTime
			for {
				select {
				case <-stop:
					return
				default:
				}
				current, exists, err := suite.datastore.GetNode(allowAllCtx, node.GetId())
				if err == nil && exists {
					st := current.GetScan().GetScanTime().AsTime()
					if st.Before(lastSeen) {
						regressions.Add(1)
					} else {
						lastSeen = st
					}
				}
				// Yield between reads so the pollers don't hammer the DB in a tight busy-loop.
				time.Sleep(time.Millisecond)
			}
		})
	}

	wg.Wait()
	close(stop)
	pollWG.Wait()

	suite.Zero(upsertFailures.Load(),
		"every concurrent UpsertNode must succeed; a failure means the intended workload did not complete, "+
			"which would make the regression assertion below meaningless")
	suite.Zero(regressions.Load(),
		"scan_time must never regress through UpsertNode, since every real caller (nodeindex and nodes "+
			"pipelines alike) goes through the per-node-ID keyedMutex that wraps the entire read-decide-write "+
			"sequence; a non-zero count here would mean the keyedMutex itself has a bug, not just the store "+
			"layer's already-known gap")
}

func (suite *NodePostgresDataStoreTestSuite) TestGetNodeMetadata() {
	ctx := sac.WithAllAccess(context.Background())
	node := getTestNodeForPostgres(fixtureconsts.Node1, "name1")
	suite.Require().NoError(suite.datastore.UpsertNode(ctx, node))
	for _, id := range []string{fixtureconsts.Node2, "", "invalid"} {
		got, found, err := suite.datastore.GetNodeMetadata(ctx, id)
		suite.NoError(err)
		suite.False(found)
		suite.Nil(got)
	}

	metadata, found, err := suite.datastore.GetNodeMetadata(ctx, node.GetId())
	suite.Require().NoError(err)
	suite.Require().True(found)
	full, found, err := suite.datastore.GetNode(ctx, node.GetId())
	suite.Require().NoError(err)
	suite.Require().True(found)
	suite.Require().NotEmpty(full.GetScan().GetComponents())
	full.Scan.Components = nil
	protoassert.Equal(suite.T(), full, metadata)

	metadata.Scan = &storage.NodeScan{
		ScanTime:        protocompat.TimestampNow(),
		OperatingSystem: "ubuntu",
		Components:      []*storage.EmbeddedNodeScanComponent{{Name: "replacement", Version: "1"}},
	}
	suite.Require().NoError(suite.datastore.UpsertNode(ctx, metadata))
	full, found, err = suite.datastore.GetNode(ctx, node.GetId())
	suite.Require().NoError(err)
	suite.Require().True(found)
	suite.Require().Len(full.GetScan().GetComponents(), 1)
	suite.Equal("replacement", full.GetScan().GetComponents()[0].GetName())
	suite.Zero(full.GetCves())

	// A real empty scan with the same timestamp still replaces the previous scan.
	metadata.Scan = &storage.NodeScan{ScanTime: metadata.GetScan().GetScanTime()}
	suite.Require().NoError(suite.datastore.UpsertNode(ctx, metadata))
	full, found, err = suite.datastore.GetNode(ctx, node.GetId())
	suite.Require().NoError(err)
	suite.Require().True(found)
	suite.Empty(full.GetScan().GetComponents())
	suite.Zero(full.GetCves())
}

func (suite *NodePostgresDataStoreTestSuite) TestBasicOps() {
	node := getTestNodeForPostgres(fixtureconsts.Node1, "name1")
	allowAllCtx := sac.WithAllAccess(context.Background())

	// Upsert.
	suite.NoError(suite.datastore.UpsertNode(allowAllCtx, node))

	// Get node.
	storedNode, exists, err := suite.datastore.GetNode(allowAllCtx, node.GetId())
	suite.True(exists)
	suite.NoError(err)
	suite.NotNil(storedNode)
	for _, component := range node.GetScan().GetComponents() {
		for _, cve := range component.GetVulnerabilities() {
			cve.CveBaseInfo.CreatedAt = storedNode.GetLastUpdated()
		}
	}
	expectedNode := cloneAndUpdateRiskPriority(node)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Exists tests.
	exists, err = suite.datastore.Exists(allowAllCtx, fixtureconsts.Node1)
	suite.NoError(err)
	suite.True(exists)
	exists, err = suite.datastore.Exists(allowAllCtx, fixtureconsts.Node2)
	suite.NoError(err)
	suite.False(exists)

	// Upsert old scan should not change data (save for node.LastUpdated).
	olderNode := node.CloneVT()
	olderNode.GetScan().GetScanTime().Seconds = olderNode.GetScan().GetScanTime().GetSeconds() - 500
	suite.NoError(suite.datastore.UpsertNode(allowAllCtx, olderNode))
	storedNode, exists, err = suite.datastore.GetNode(allowAllCtx, olderNode.GetId())
	suite.True(exists)
	suite.NoError(err)
	// Node is updated.
	expectedNode.LastUpdated = storedNode.GetLastUpdated()
	// Scan data is unchanged.
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	newNode := node.CloneVT()
	newNode.Id = fixtureconsts.Node2

	// Upsert new node.
	suite.NoError(suite.datastore.UpsertNode(allowAllCtx, newNode))

	// Exists test.
	exists, err = suite.datastore.Exists(allowAllCtx, fixtureconsts.Node2)
	suite.NoError(err)
	suite.True(exists)

	// Get new node.
	storedNode, exists, err = suite.datastore.GetNode(allowAllCtx, newNode.GetId())
	suite.True(exists)
	suite.NoError(err)
	suite.NotNil(storedNode)
	newExpectedNode := cloneAndUpdateRiskPriority(newNode)
	protoassert.Equal(suite.T(), newExpectedNode, storedNode)

	// Count nodes.
	count, err := suite.datastore.CountNodes(allowAllCtx)
	suite.NoError(err)
	suite.Equal(2, count)

	// Get batch.
	nodes, err := suite.datastore.GetNodesBatch(allowAllCtx, []string{fixtureconsts.Node1, fixtureconsts.Node2})
	suite.NoError(err)
	suite.Len(nodes, 2)
	protoassert.ElementsMatch(suite.T(), []*storage.Node{expectedNode, newExpectedNode}, nodes)

	// Delete both nodes.
	suite.mockRisk.EXPECT().RemoveRisk(gomock.Any(), fixtureconsts.Node1, storage.RiskSubjectType_NODE).Return(nil)
	suite.mockRisk.EXPECT().RemoveRisk(gomock.Any(), fixtureconsts.Node2, storage.RiskSubjectType_NODE).Return(nil)
	suite.NoError(suite.datastore.DeleteNodes(allowAllCtx, fixtureconsts.Node1, fixtureconsts.Node2))

	// Exists tests.
	exists, err = suite.datastore.Exists(allowAllCtx, fixtureconsts.Node1)
	suite.NoError(err)
	suite.False(exists)
	exists, err = suite.datastore.Exists(allowAllCtx, fixtureconsts.Node2)
	suite.NoError(err)
	suite.False(exists)
}

func (suite *NodePostgresDataStoreTestSuite) TestBasicSearch() {
	node := getTestNodeForPostgres(fixtureconsts.Node1, "name1")
	allowAllCtx := sac.WithAllAccess(context.Background())

	// Basic unscoped search.
	results, err := suite.datastore.Search(allowAllCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)

	// Upsert node.
	suite.NoError(suite.datastore.UpsertNode(allowAllCtx, node))

	// Basic unscoped search.
	results, err = suite.datastore.Search(allowAllCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(results, 1)

	scopedCtx := scoped.Context(allowAllCtx, scoped.Scope{
		IDs:   []string{node.GetId()},
		Level: v1.SearchCategory_NODES,
	})

	// Basic scoped search.
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(results, 1)

	// Search Nodes.
	nodes, err := suite.datastore.SearchRawNodes(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.NotNil(nodes)
	suite.Len(nodes, 1)
	for _, component := range node.GetScan().GetComponents() {
		for _, cve := range component.GetVulnerabilities() {
			cve.CveBaseInfo.CreatedAt = nodes[0].GetLastUpdated()
		}
	}
	expectedNode := cloneAndUpdateRiskPriority(node)
	protoassert.Equal(suite.T(), expectedNode, nodes[0])

	// Upsert new node.
	newNode := getTestNodeForPostgres(fixtureconsts.Node2, "name2")
	newNode.GetScan().Components = append(newNode.GetScan().GetComponents(), &storage.EmbeddedNodeScanComponent{
		Name:    "comp3",
		Version: "ver1",
		Vulns: []*storage.EmbeddedVulnerability{
			{
				Cve:               "cve3",
				VulnerabilityType: storage.EmbeddedVulnerability_NODE_VULNERABILITY,
			},
		},
	})
	suite.NoError(suite.datastore.UpsertNode(allowAllCtx, newNode))

	// Search multiple nodes.
	nodes, err = suite.datastore.SearchRawNodes(allowAllCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(nodes, 2)

	// Search for just one node.
	nodes, err = suite.datastore.SearchRawNodes(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(nodes, 1)
	protoassert.Equal(suite.T(), expectedNode, nodes[0])

	suite.deleteTestNodes(allowAllCtx)

	// Ensure search does not find anything.
	results, err = suite.datastore.Search(allowAllCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)
}

func (suite *NodePostgresDataStoreTestSuite) TestSearchByVuln() {
	ctx := sac.WithAllAccess(context.Background())
	suite.upsertTestNodes(ctx)

	// Search by CVE.
	scopedCtx := scoped.Context(ctx, scoped.Scope{
		IDs:   []string{cve.ID("cve1", "ubuntu")},
		Level: v1.SearchCategory_NODE_VULNERABILITIES,
	})
	results, err := suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(results, 2)

	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{cve.ID("cve3", "ubuntu")},
		Level: v1.SearchCategory_NODE_VULNERABILITIES,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(results, 1)
	suite.Equal(fixtureconsts.Node2, results[0].ID)

	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{cve.ID("cve4", "ubuntu")},
		Level: v1.SearchCategory_NODE_VULNERABILITIES,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)

	suite.deleteTestNodes(ctx)

	// Ensure search does not find anything.
	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{cve.ID("cve1", "ubuntu")},
		Level: v1.SearchCategory_NODE_VULNERABILITIES,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)

	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{cve.ID("cve3", "ubuntu")},
		Level: v1.SearchCategory_NODE_VULNERABILITIES,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)

	suite.deleteTestNodes(ctx)

	// Ensure search does not find anything.
	results, err = suite.datastore.Search(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)
}

func (suite *NodePostgresDataStoreTestSuite) TestSearchByComponent() {
	ctx := sac.WithAllAccess(context.Background())
	suite.upsertTestNodes(ctx)

	// Search by Component.
	scopedCtx := scoped.Context(ctx, scoped.Scope{
		IDs:   []string{scancomponent.ComponentID("comp1", "ver1", "ubuntu")},
		Level: v1.SearchCategory_NODE_COMPONENTS,
	})
	results, err := suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(results, 2)

	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{scancomponent.ComponentID("comp3", "ver1", "ubuntu")},
		Level: v1.SearchCategory_NODE_COMPONENTS,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(results, 1)
	suite.Equal(fixtureconsts.Node2, results[0].ID)

	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{scancomponent.ComponentID("comp4", "ver1", "ubuntu")},
		Level: v1.SearchCategory_NODE_COMPONENTS,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)

	suite.deleteTestNodes(ctx)

	// Ensure search does not find anything.
	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{scancomponent.ComponentID("comp1", "ver1", "ubuntu")},
		Level: v1.SearchCategory_NODE_COMPONENTS,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)

	scopedCtx = scoped.Context(ctx, scoped.Scope{
		IDs:   []string{scancomponent.ComponentID("comp3", "ver1", "ubuntu")},
		Level: v1.SearchCategory_NODE_COMPONENTS,
	})
	results, err = suite.datastore.Search(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Empty(results)
}

func (suite *NodePostgresDataStoreTestSuite) TestSearchNodes() {
	ctx := sac.WithAllAccess(context.Background())

	// Test with nil query.
	searchResults, err := suite.datastore.SearchNodes(ctx, nil)
	suite.NoError(err)
	suite.Empty(searchResults)

	// Upsert test nodes.
	node1 := getTestNodeForPostgres(fixtureconsts.Node1, "name1")
	suite.NoError(suite.datastore.UpsertNode(ctx, node1))

	node2 := getTestNodeForPostgres(fixtureconsts.Node2, "name2")
	node2.GetScan().Components = append(node2.GetScan().GetComponents(), &storage.EmbeddedNodeScanComponent{
		Name:    "comp3",
		Version: "ver1",
		Vulnerabilities: []*storage.NodeVulnerability{
			{
				CveBaseInfo: &storage.CVEInfo{
					Cve: "cve3",
				},
			},
		},
	})
	suite.NoError(suite.datastore.UpsertNode(ctx, node2))

	// Search all nodes.
	searchResults, err = suite.datastore.SearchNodes(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(searchResults, 2)

	// Verify search result fields.
	resultMap := make(map[string]*v1.SearchResult)
	for _, result := range searchResults {
		resultMap[result.GetId()] = result
	}

	result1 := resultMap[fixtureconsts.Node1]
	suite.NotNil(result1)
	suite.Equal(v1.SearchCategory_NODES, result1.GetCategory())
	suite.Equal(fixtureconsts.Node1, result1.GetId())
	suite.Equal("name1", result1.GetName())
	suite.NotNil(result1.GetFieldToMatches())

	result2 := resultMap[fixtureconsts.Node2]
	suite.NotNil(result2)
	suite.Equal(v1.SearchCategory_NODES, result2.GetCategory())
	suite.Equal(fixtureconsts.Node2, result2.GetId())
	suite.Equal("name2", result2.GetName())
	suite.NotNil(result2.GetFieldToMatches())

	// Search with scoped context.
	scopedCtx := scoped.Context(ctx, scoped.Scope{
		IDs:   []string{node1.GetId()},
		Level: v1.SearchCategory_NODES,
	})
	searchResults, err = suite.datastore.SearchNodes(scopedCtx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Len(searchResults, 1)
	suite.Equal(fixtureconsts.Node1, searchResults[0].GetId())
	suite.Equal("name1", searchResults[0].GetName())
	suite.Equal(v1.SearchCategory_NODES, searchResults[0].GetCategory())

	// Search with query filter.
	query := pkgSearch.NewQueryBuilder().AddExactMatches(pkgSearch.Node, "name1").ProtoQuery()
	searchResults, err = suite.datastore.SearchNodes(ctx, query)
	suite.NoError(err)
	suite.Len(searchResults, 1)
	suite.Equal(fixtureconsts.Node1, searchResults[0].GetId())
	suite.Equal("name1", searchResults[0].GetName())

	// Clean up.
	suite.deleteTestNodes(ctx)
}

// Test sort by Component search label sorts by Component+Version to ensure backward compatibility.
func (suite *NodePostgresDataStoreTestSuite) TestSortByComponent() {
	ctx := sac.WithAllAccess(context.Background())
	node := fixtures.GetNodeWithUniqueComponents(5, 5)
	converter.FillV2NodeVulnerabilities(node)
	componentIDs := make([]string, 0, len(node.GetScan().GetComponents()))
	for _, component := range node.GetScan().GetComponents() {
		componentIDs = append(componentIDs,
			scancomponent.ComponentID(
				component.GetName(),
				component.GetVersion(),
				node.GetScan().GetOperatingSystem(),
			))
	}

	suite.NoError(suite.datastore.UpsertNode(ctx, node))

	// Verify sort by Component search label is transformed to sort by Component+Version.
	query := pkgSearch.EmptyQuery()
	query.Pagination = &v1.QueryPagination{
		SortOptions: []*v1.QuerySortOption{
			{
				Field: pkgSearch.Component.String(),
			},
		},
	}
	// Component ID is Name+Version+Operating System. Therefore, sort by ID is same as Component+Version.
	sort.SliceStable(componentIDs, func(i, j int) bool {
		return componentIDs[i] < componentIDs[j]
	})
	results, err := suite.componentDataStore.Search(ctx, query)
	suite.NoError(err)
	suite.Equal(componentIDs, pkgSearch.ResultsToIDs(results))

	// Verify reverse sort.
	sort.SliceStable(componentIDs, func(i, j int) bool {
		return componentIDs[i] > componentIDs[j]
	})
	query.Pagination.SortOptions[0].Reversed = true
	results, err = suite.componentDataStore.Search(ctx, query)
	suite.NoError(err)
	suite.Equal(componentIDs, pkgSearch.ResultsToIDs(results))

	// Verify sorting by fields of different table works correctly.
	results, err = suite.datastore.Search(ctx, query)
	suite.NoError(err)
	suite.Equal(1, len(results))

	query.Pagination = &v1.QueryPagination{
		SortOptions: []*v1.QuerySortOption{
			{
				Field: pkgSearch.CVE.String(),
			},
		},
	}
	results, err = suite.componentDataStore.Search(ctx, query)
	suite.NoError(err)
	suite.Equal(len(componentIDs), len(results))
}

func (suite *NodePostgresDataStoreTestSuite) upsertTestNodes(ctx context.Context) {
	node := getTestNodeForPostgres(fixtureconsts.Node1, "name1")

	// Upsert node.
	suite.NoError(suite.datastore.UpsertNode(ctx, node))

	// Upsert new node.
	newNode := getTestNodeForPostgres(fixtureconsts.Node2, "name2")
	newNode.GetScan().Components = append(newNode.GetScan().GetComponents(), &storage.EmbeddedNodeScanComponent{
		Name:    "comp3",
		Version: "ver1",
		Vulnerabilities: []*storage.NodeVulnerability{
			{
				CveBaseInfo: &storage.CVEInfo{
					Cve: "cve3",
				},
			},
		},
	})
	suite.NoError(suite.datastore.UpsertNode(ctx, newNode))
}

func (suite *NodePostgresDataStoreTestSuite) deleteTestNodes(ctx context.Context) {
	suite.mockRisk.EXPECT().RemoveRisk(gomock.Any(), fixtureconsts.Node1, storage.RiskSubjectType_NODE).Return(nil)
	suite.mockRisk.EXPECT().RemoveRisk(gomock.Any(), fixtureconsts.Node2, storage.RiskSubjectType_NODE).Return(nil)
	suite.NoError(suite.datastore.DeleteNodes(ctx, fixtureconsts.Node1, fixtureconsts.Node2))
}

func (suite *NodePostgresDataStoreTestSuite) TestOrphanedNodeTreeDeletion() {
	ctx := sac.WithAllAccess(context.Background())
	testNode := fixtures.GetNodeWithUniqueComponents(5, 5)
	converter.MoveNodeVulnsToNewField(testNode)
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode))

	storedNode, found, err := suite.datastore.GetNode(ctx, testNode.GetId())
	suite.NoError(err)
	suite.True(found)
	for _, component := range testNode.GetScan().GetComponents() {
		for _, cve := range component.GetVulnerabilities() {
			cve.CveBaseInfo.CreatedAt = storedNode.GetLastUpdated()
		}
	}
	expectedNode := cloneAndUpdateRiskPriority(testNode)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Verify that new scan with less components cleans up the old relations correctly.
	testNode.Scan.ScanTime = protocompat.TimestampNow()
	testNode.Scan.Components = testNode.GetScan().GetComponents()[:len(testNode.GetScan().GetComponents())-1]
	cveIDsSet := set.NewStringSet()
	for _, component := range testNode.GetScan().GetComponents() {
		for _, cve := range component.GetVulnerabilities() {
			cveIDsSet.Add(pkgCVE.ID(cve.GetCveBaseInfo().GetCve(), testNode.GetScan().GetOperatingSystem()))
		}
	}
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode))

	// Verify node is built correctly.
	storedNode, found, err = suite.datastore.GetNode(ctx, testNode.GetId())
	suite.NoError(err)
	suite.True(found)
	expectedNode = cloneAndUpdateRiskPriority(testNode)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Verify orphaned node components are removed.
	count, err := suite.componentDataStore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(len(testNode.GetScan().GetComponents()), count)

	// Verify orphaned node vulnerabilities are removed.
	// @TODO : This test expects ROX_ORPHANED_CVES_KEEP_ALIVE to be false. Refactor this test when the flag is turned on by default
	results, err := suite.nodeCVEDataStore.Search(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.ElementsMatch(cveIDsSet.AsSlice(), pkgSearch.ResultsToIDs(results))

	testNode2 := testNode.CloneVT()
	testNode2.Id = fixtureconsts.Node2
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode2))
	storedNode, found, err = suite.datastore.GetNode(ctx, testNode2.GetId())
	suite.NoError(err)
	suite.True(found)
	expectedNode = cloneAndUpdateRiskPriority(testNode2)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Verify that number of node components remains unchanged since both nodes have same components.
	count, err = suite.componentDataStore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(len(testNode.GetScan().GetComponents()), count)

	// Verify that number of node vulnerabilities remains unchanged since both nodes have same vulns.
	results, err = suite.nodeCVEDataStore.Search(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.ElementsMatch(cveIDsSet.AsSlice(), pkgSearch.ResultsToIDs(results))

	suite.mockRisk.EXPECT().RemoveRisk(gomock.Any(), testNode.GetId(), gomock.Any()).Return(nil)
	suite.NoError(suite.datastore.DeleteNodes(ctx, testNode.GetId()))

	// Verify that second node is still constructed correctly.
	storedNode, found, err = suite.datastore.GetNode(ctx, testNode2.GetId())
	suite.NoError(err)
	suite.True(found)
	expectedNode = cloneAndUpdateRiskPriority(testNode2)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Set all components to contain same cve.
	for _, component := range testNode2.GetScan().GetComponents() {
		component.Vulnerabilities = []*storage.NodeVulnerability{
			{CveBaseInfo: &storage.CVEInfo{Cve: "cve"}},
		}
	}
	testNode2.Scan.ScanTime = protocompat.TimestampNow()

	suite.NoError(suite.datastore.UpsertNode(ctx, testNode2))
	storedNode, found, err = suite.datastore.GetNode(ctx, testNode2.GetId())
	suite.NoError(err)
	suite.True(found)
	for _, component := range testNode2.GetScan().GetComponents() {
		// Components and Vulns are deduped, therefore, update testNode structure.
		for _, cve := range component.GetVulnerabilities() {
			cve.CveBaseInfo.CreatedAt = storedNode.GetLastUpdated()
		}
	}
	expectedNode = cloneAndUpdateRiskPriority(testNode2)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Verify orphaned node components are removed.
	count, err = suite.componentDataStore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(len(testNode2.GetScan().GetComponents()), count)

	// Verify orphaned node vulnerabilities are removed.
	// @TODO : This test expects ROX_ORPHANED_CVES_KEEP_ALIVE to be false. Refactor this test when the flag is turned on by default
	results, err = suite.nodeCVEDataStore.Search(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.ElementsMatch([]string{pkgCVE.ID("cve", "")}, pkgSearch.ResultsToIDs(results))

	// Verify that new scan with less components cleans up the old relations correctly.
	testNode2.Scan.ScanTime = protocompat.TimestampNow()
	testNode2.Scan.Components = testNode2.GetScan().GetComponents()[:len(testNode2.GetScan().GetComponents())-1]
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode2))

	// Verify node is built correctly.
	storedNode, found, err = suite.datastore.GetNode(ctx, testNode2.GetId())
	suite.NoError(err)
	suite.True(found)
	expectedNode = cloneAndUpdateRiskPriority(testNode2)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Verify orphaned node components are removed.
	count, err = suite.componentDataStore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(len(testNode2.GetScan().GetComponents()), count)

	// Verify no vulnerability is removed since all vulns are still connected.
	results, err = suite.nodeCVEDataStore.Search(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.ElementsMatch([]string{pkgCVE.ID("cve", "")}, pkgSearch.ResultsToIDs(results))

	// Verify that new scan with no components and vulns cleans up the old relations correctly.
	testNode2.Scan.ScanTime = protocompat.TimestampNow()
	testNode2.Scan.Components = nil
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode2))

	// Verify node is built correctly.
	storedNode, found, err = suite.datastore.GetNode(ctx, testNode2.GetId())
	suite.NoError(err)
	suite.True(found)
	expectedNode = cloneAndUpdateRiskPriority(testNode2)
	protoassert.Equal(suite.T(), expectedNode, storedNode)

	// Verify no components exist.
	count, err = suite.componentDataStore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(0, count)

	// Verify no vulnerabilities exist.
	// @TODO : This test expects ROX_ORPHANED_CVES_KEEP_ALIVE to be false. Refactor this test when the flag is turned on by default
	count, err = suite.nodeCVEDataStore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(0, count)

	// Delete node.
	suite.mockRisk.EXPECT().RemoveRisk(gomock.Any(), testNode2.GetId(), gomock.Any()).Return(nil)
	suite.NoError(suite.datastore.DeleteNodes(ctx, testNode2.GetId()))

	// Verify no node exist.
	count, err = suite.datastore.Count(ctx, pkgSearch.EmptyQuery())
	suite.NoError(err)
	suite.Equal(0, count)
}

func (suite *NodePostgresDataStoreTestSuite) TestGetManyNodeMetadata() {
	ctx := sac.WithAllAccess(context.Background())
	testNode1 := fixtures.GetNodeWithUniqueComponents(5, 5)
	converter.MoveNodeVulnsToNewField(testNode1)
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode1))

	testNode2 := testNode1.CloneVT()
	testNode2.Id = fixtureconsts.Node2
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode2))

	testNode3 := testNode1.CloneVT()
	testNode3.Id = fixtureconsts.Node3
	suite.NoError(suite.datastore.UpsertNode(ctx, testNode3))

	storedNodes, err := suite.datastore.GetManyNodeMetadata(ctx, []string{testNode1.GetId(), testNode2.GetId(), testNode3.GetId()})
	suite.NoError(err)
	suite.Len(storedNodes, 3)

	testNode1.Scan.Components = nil
	testNode1.Priority = 1
	testNode2.Scan.Components = nil
	testNode2.Priority = 1
	testNode3.Scan.Components = nil
	testNode3.Priority = 1
	protoassert.ElementsMatch(suite.T(), []*storage.Node{testNode1, testNode2, testNode3}, storedNodes)
}

func getTestNodeForPostgres(id, name string) *storage.Node {
	return &storage.Node{
		Id:        id,
		Name:      name,
		ClusterId: id,
		Scan: &storage.NodeScan{
			ScanTime:        protocompat.TimestampNow(),
			OperatingSystem: "ubuntu",
			Components: []*storage.EmbeddedNodeScanComponent{
				{
					Name:            "comp1",
					Version:         "ver1",
					Vulnerabilities: []*storage.NodeVulnerability{},
				},
				{
					Name:    "comp1",
					Version: "ver2",
					Vulnerabilities: []*storage.NodeVulnerability{
						{
							CveBaseInfo: &storage.CVEInfo{
								Cve: "cve1",
							},
						},
						{
							CveBaseInfo: &storage.CVEInfo{
								Cve: "cve2",
							},
							SetFixedBy: &storage.NodeVulnerability_FixedBy{
								FixedBy: "ver3",
							},
						},
					},
				},
				{
					Name:    "comp2",
					Version: "ver1",
					Vulnerabilities: []*storage.NodeVulnerability{
						{
							CveBaseInfo: &storage.CVEInfo{
								Cve: "cve1",
							},
							SetFixedBy: &storage.NodeVulnerability_FixedBy{
								FixedBy: "ver2",
							},
						},
						{
							CveBaseInfo: &storage.CVEInfo{
								Cve: "cve2",
							},
						},
					},
				},
			},
		},
		RiskScore: 30,
	}
}

func cloneAndUpdateRiskPriority(node *storage.Node) *storage.Node {
	cloned := node.CloneVT()
	cloned.Priority = 1
	for _, component := range cloned.GetScan().GetComponents() {
		component.Priority = 1
	}
	return cloned
}
