//go:build compliance_multicluster

package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	complianceoperatorv1 "github.com/ComplianceAsCode/compliance-operator/pkg/apis/compliance/v1alpha1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/testutils/centralgrpc"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stackrox/rox/tests/compliancemc"
	"github.com/stackrox/rox/tests/k8sutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

func hasProfile(profiles []*v2.ComplianceProfile, name string) bool {
	for _, p := range profiles {
		if p.GetName() == name {
			return true
		}
	}
	return false
}

// stagedCluster is one secured cluster this harness run verified ready.
type stagedCluster struct {
	name string
	id   string
}

// proofRow is one cluster row of the framework's readiness artifact,
// proof.json: the framework's verify() rewrites it from scratch every run
// with one row per staged cluster (name, live-cluster kube-system UID, the
// Central cluster id the readiness gate resolved, the ready flag, and a
// reason when not ready), and returns nonzero unless every row is ready.
type proofRow struct {
	Name      string `json:"name"`
	Ready     bool   `json:"ready"`
	CentralID string `json:"centralId"`
	Error     string `json:"error"`
}

type proofFile struct {
	Clusters []proofRow `json:"clusters"`
}

// stagedClusters returns exactly the clusters this harness run verified
// ready, from the framework's proof.json passed in via MC_PROOF_FILE -- the
// single verified inventory. Every row must be ready: a not-ready row fails
// the test (with the row's reason) instead of being filtered out, so a
// 3-cluster run can never silently narrow to a passing 2-cluster subset.
// Reading proof.json (rewritten by verify() per run) also means the staged
// set cannot go stale across re-verifies.
func stagedClusters(t *testing.T) []stagedCluster {
	t.Helper()
	path := os.Getenv("MC_PROOF_FILE")
	require.NotEmpty(t, path,
		"MC_PROOF_FILE must point at the proof.json written by tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh 'up'")
	content, err := os.ReadFile(path)
	require.NoErrorf(t, err, "reading %s (did the harness 'up' step run?)", path)
	var proof proofFile
	require.NoErrorf(t, json.Unmarshal(content, &proof), "parsing %s", path)
	require.NotEmptyf(t, proof.Clusters, "%s has no cluster rows", path)
	for _, row := range proof.Clusters {
		reason := row.Error
		if reason == "" {
			reason = "no reason recorded"
		}
		require.Truef(t, row.Ready,
			"cluster %q was not verified ready by the harness: %s -- refusing to test a partial cluster set",
			row.Name, reason)
	}
	require.GreaterOrEqualf(t, len(proof.Clusters), 2,
		"multi-cluster scan fan-out needs >=2 clusters in %s, found %d", path, len(proof.Clusters))
	clusters := make([]stagedCluster, 0, len(proof.Clusters))
	seenIDs := make(map[string]bool, len(proof.Clusters))
	seenNames := make(map[string]bool, len(proof.Clusters))
	for _, row := range proof.Clusters {
		require.NotEmptyf(t, row.Name, "proof row without a cluster name in %s", path)
		require.NotEmptyf(t, row.CentralID, "proof row for cluster %q without a Central id in %s", row.Name, path)
		require.Falsef(t, seenIDs[row.CentralID], "two proof rows share Central cluster id %s in %s", row.CentralID, path)
		require.Falsef(t, seenNames[row.Name], "two proof rows share cluster name %q in %s", row.Name, path)
		seenIDs[row.CentralID] = true
		seenNames[row.Name] = true
		clusters = append(clusters, stagedCluster{name: row.Name, id: row.CentralID})
	}
	return clusters
}

func findScanConfigStatus(ctx context.Context, svc v2.ComplianceScanConfigurationServiceClient,
	scanName string) (*v2.ComplianceScanConfigurationStatus, error) {
	cfgs, err := svc.ListComplianceScanConfigurations(ctx, &v2.RawQuery{Query: ""})
	if err != nil {
		return nil, err
	}
	for _, cfg := range cfgs.GetConfigurations() {
		if cfg.GetScanName() == scanName {
			return cfg, nil
		}
	}
	return nil, nil
}

// dynamicClientForStagedCluster builds a controller-runtime client for one
// staged cluster, from the self-contained kubeconfig the framework stages
// per cluster under $MC_KUBECONFIG_DIR. Every call the test makes through
// it is bounded by a context timeout.
func dynamicClientForStagedCluster(t *testing.T, kubeconfigDir, name string) ctrlClient.Client {
	path := filepath.Join(kubeconfigDir, name)
	restCfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: path},
		&clientcmd.ConfigOverrides{},
	).ClientConfig()
	require.NoErrorf(t, err, "loading kubeconfig for staged cluster %q from %s", name, path)
	k8sutil.ConfigureRetryableTransport(t, restCfg)
	return newDynamicClientForConfig(t, restCfg)
}

// requireClusterSuiteDoneCheck asserts that the cluster's OWN ComplianceSuite
// for the scan configuration has already reached phase DONE, reading the
// object directly -- the on-cluster counterpart of the Central-side PhaseDone
// assertion. It runs inside the results comparison's retry loop, so a suite
// still RUNNING (or mid-rerun) just fails the attempt and retries.
func requireClusterSuiteDoneCheck(c *assert.CollectT, client ctrlClient.Client, scanName string, sc stagedCluster) {
	callCtx, cancel := context.WithTimeout(context.Background(), waitForDoneInterval)
	defer cancel()
	var suite complianceoperatorv1.ComplianceSuite
	err := client.Get(callCtx, types.NamespacedName{Name: scanName, Namespace: coNamespaceV2}, &suite)
	require.NoErrorf(c, err, "getting ComplianceSuite %s on cluster %q (%s)", scanName, sc.name, sc.id)
	require.Equalf(c, complianceoperatorv1.PhaseDone, suite.Status.Phase,
		"ComplianceSuite %s not DONE on cluster %q (%s) (current phase is %q)", scanName, sc.name, sc.id, suite.Status.Phase)
}

// checkResultsByUID lists the cluster's own ComplianceCheckResults for the
// suite, keyed by object UID -- the id sensor forwards as the result id and
// Central exposes as check_uid. This is the per-cluster truth the Central
// rows are compared against.
func checkResultsByUID(c *assert.CollectT, client ctrlClient.Client, scanName string,
	sc stagedCluster) map[string]complianceoperatorv1.ComplianceCheckStatus {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var list complianceoperatorv1.ComplianceCheckResultList
	err := client.List(ctx, &list,
		ctrlClient.InNamespace(coNamespaceV2),
		ctrlClient.MatchingLabels{complianceoperatorv1.SuiteLabel: scanName},
	)
	require.NoErrorf(c, err, "listing ComplianceCheckResults labeled %s=%s on cluster %q (%s)",
		complianceoperatorv1.SuiteLabel, scanName, sc.name, sc.id)
	require.NotEmptyf(c, list.Items, "cluster %q (%s) has no ComplianceCheckResults labeled %s=%s",
		sc.name, sc.id, complianceoperatorv1.SuiteLabel, scanName)
	results := make(map[string]complianceoperatorv1.ComplianceCheckStatus, len(list.Items))
	for _, item := range list.Items {
		results[string(item.GetUID())] = item.Status
	}
	return results
}

// centralRowsForScanConfig fetches ALL of Central's check-result rows for
// the scan configuration, paging through the results endpoint's 1000-row
// page cap (central's maxPaginationLimit) and failing explicitly on
// truncation rather than silently comparing a partial set. Offset paging
// assumes a stable server-side order, so every page is requested ordered by
// search.DocID ("_id"): the SQL pagination builder maps _id straight to the
// table's primary key (pkg/search/postgres/pagination.go) -- the check
// result's Id column, i.e. the result UID -- which makes the order
// deterministic even at volumes beyond the page cap, without depending on
// any field-label spelling.
func centralRowsForScanConfig(ctx context.Context, c *assert.CollectT,
	svc v2.ComplianceResultsServiceClient, scanName string) []*v2.ComplianceCheckData {
	const pageLimit = 1000
	var rows []*v2.ComplianceCheckData
	total := int32(-1)
	for offset := int32(0); ; offset += pageLimit {
		resp, err := svc.GetComplianceScanConfigurationResults(ctx, &v2.ComplianceScanResultsRequest{
			ScanConfigName: scanName,
			Query: &v2.RawQuery{Pagination: &v2.Pagination{
				Limit:      pageLimit,
				Offset:     offset,
				SortOption: &v2.SortOption{Field: search.DocID.String()},
			}},
		})
		if err != nil {
			require.NoErrorf(c, err, "fetching compliance scan results for config %s (offset %d)", scanName, offset)
			return nil
		}
		if total < 0 {
			total = resp.GetTotalCount()
		}
		rows = append(rows, resp.GetScanResults()...)
		if len(resp.GetScanResults()) == 0 || int32(len(rows)) >= total {
			break
		}
	}
	if int32(len(rows)) < total {
		require.Failf(c, "truncated results",
			"Central returned only %d of %d check result rows for scan config %s; refusing to compare a partial set",
			len(rows), total, scanName)
		return nil
	}
	return rows
}

// TestComplianceV2MultiClusterScanFanout exercises a scenario that has no
// automated coverage today: StackRox's compliance integration across MORE
// THAN ONE secured cluster. Prow only ever runs a single OpenShift cluster
// per job, so there is no existing single-cluster/kind test (and no Prow
// job) that can create one ComplianceScanConfiguration targeting several
// clusters and verify it fans out correctly, with real per-cluster results
// attributed back to the right cluster. This test fills that gap using the
// multi-cluster kind harness in tests/e2e/kind-compliance
// (setup-multicluster-compliance-ci.sh), which stands up Central plus N
// secured clusters, each running a real Compliance Operator at full
// OpenShift fidelity (real ocp4/rhcos4 ProfileBundles + kind-ocp's real
// OpenShift API surface and platform objects, so ocp4-cis checks produce
// real PASS/FAIL instead of NOT-APPLICABLE).
//
// It proves, end to end, that:
//  1. Central tracks exactly one HEALTHY Compliance Operator integration
//     per STAGED cluster (every staged cluster id present, none shared,
//     duplicated, or extra).
//  2. A SINGLE scan configuration targeting all staged clusters fans out
//     its status to every one of them, and every cluster's ComplianceSuite
//     for that configuration actually RUNS to completion (phase DONE, seen
//     both through Central and by reading the suite on the cluster itself).
//  3. Real OVAL-evaluated PASS and FAIL results round-trip from each staged
//     cluster and are attributed to that cluster in Central: Central's
//     per-cluster rows for the scan configuration are compared, keyed by
//     check UID (the ComplianceCheckResult object UID sensor forwards as
//     the result id), against each cluster's OWN live Compliance Operator
//     results -- so a result set swapped or copied between cluster ids
//     cannot pass.
//
// NOTE on attribution limits: the scan configuration carries no schedule,
// so CO creates no rerun controller and the initial scan runs exactly once
// (empty schedule -> suitererunner.go's handleRerunnerDelete); the poll
// still re-reads both sides every attempt as defense in depth. Result
// payloads copied onto the correct destination UIDs are undetectable by any
// comparison against the source clusters.
func TestComplianceV2MultiClusterScanFanout(t *testing.T) {
	const realProfile = "ocp4-cis" // shipped by the real ocp4 ProfileBundle
	ctx := context.Background()

	staged := stagedClusters(t)

	conn := centralgrpc.GRPCConnectionToCentral(t)
	integrationSvc := v2.NewComplianceIntegrationServiceClient(conn)
	profileSvc := v2.NewComplianceProfileServiceClient(conn)
	scanCfgSvc := v2.NewComplianceScanConfigurationServiceClient(conn)
	resultsSvc := v2.NewComplianceResultsServiceClient(conn)

	// 1. Central sees one HEALTHY Compliance Operator integration for every
	// staged cluster, and no two integrations share a cluster id.
	integrations, err := integrationSvc.ListComplianceIntegrations(ctx, &v2.RawQuery{Query: ""})
	require.NoError(t, err)
	integrationNames := make(map[string]string, len(integrations.GetIntegrations())) // id -> name
	for _, in := range integrations.GetIntegrations() {
		assert.NotEmpty(t, in.GetClusterId(), "integration missing cluster id")
		assert.NotEmpty(t, in.GetClusterName(), "integration missing cluster name")
		assert.Equalf(t, v2.COStatus_HEALTHY, in.GetStatus(),
			"CO integration for cluster %q is not healthy: %v", in.GetClusterName(), in.GetStatusErrors())
		_, dup := integrationNames[in.GetClusterId()]
		assert.Falsef(t, dup, "duplicate cluster id %s across integrations", in.GetClusterId())
		integrationNames[in.GetClusterId()] = in.GetClusterName()
	}
	require.Lenf(t, integrationNames, len(staged),
		"expected exactly the %d staged clusters to have compliance integrations, found %d: %v",
		len(staged), len(integrationNames), integrationNames)
	clusterIDs := make([]string, 0, len(staged))
	for _, sc := range staged {
		require.Containsf(t, integrationNames, sc.id,
			"staged cluster %q (%s) has no compliance integration; integrations: %v", sc.name, sc.id, integrationNames)
		clusterIDs = append(clusterIDs, sc.id)
	}

	// Every staged cluster must expose the real profile (also asserts the
	// ocp4 ProfileBundle synced per-cluster).
	for _, sc := range staged {
		profiles, err := profileSvc.ListComplianceProfiles(ctx, &v2.ProfilesForClusterRequest{ClusterId: sc.id})
		require.NoError(t, err)
		require.Truef(t, hasProfile(profiles.GetProfiles(), realProfile),
			"staged cluster %q (%s) does not expose profile %q", sc.name, sc.id, realProfile)
	}
	t.Logf("targeting %d staged clusters with profile %q: %v", len(staged), realProfile, staged)

	// 2. One scan configuration targeting every staged cluster. No schedule:
	// recurrence is not under test, and an unscheduled configuration runs its
	// initial scan exactly once -- CO creates no rerun cron for an empty
	// schedule (suitererunner.go routes empty schedules to
	// handleRerunnerDelete), so no rerun can replace the cluster-side
	// ComplianceCheckResult objects mid-poll. (Do not set OneTimeScan=true:
	// the create path hardcodes the stored field to false --
	// central/complianceoperator/v2/scanconfigurations/service/convert.go.)
	scanName := fmt.Sprintf("mc-fanout-%s", uuid.NewV4().String())
	req := &v2.ComplianceScanConfiguration{
		ScanName: scanName,
		Clusters: clusterIDs,
		ScanConfig: &v2.BaseComplianceScanConfigurationSettings{
			OneTimeScan: false,
			Profiles:    []string{realProfile},
			Description: "multi-cluster ocp4-cis scan fan-out",
		},
	}
	created, err := scanCfgSvc.CreateComplianceScanConfiguration(ctx, req)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = deleteScanConfig(context.Background(), created.GetId(), scanCfgSvc)
	})

	// The configuration should fan out its status to every staged cluster.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ours, err := findScanConfigStatus(ctx, scanCfgSvc, scanName)
		require.NoError(c, err)
		require.NotNil(c, ours, "scan config %s not found", scanName)
		statusClusters := make(map[string]bool)
		for _, cs := range ours.GetClusterStatus() {
			statusClusters[cs.GetClusterId()] = true
		}
		for _, sc := range staged {
			assert.Truef(c, statusClusters[sc.id], "scan config status missing cluster %q (%s)", sc.name, sc.id)
		}
	}, 2*time.Minute, 10*time.Second)

	// 2b. Every staged cluster actually RAN the scan: its ComplianceSuite for
	// this configuration reached phase DONE. Central derives the per-cluster
	// suite phase from what the cluster's Compliance Operator reported, so a
	// cluster that received the fan-out but never executed the suite never
	// reaches DONE here.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ours, err := findScanConfigStatus(ctx, scanCfgSvc, scanName)
		require.NoError(c, err)
		require.NotNil(c, ours, "scan config %s not found", scanName)
		for _, sc := range staged {
			var found bool
			for _, cs := range ours.GetClusterStatus() {
				if cs.GetClusterId() != sc.id {
					continue
				}
				found = true
				// Central's v2 API reports the phase as a plain string; cast the
				// typed CO constant or testify's Equal fails on the type alone.
				require.Equalf(c, string(complianceoperatorv1.PhaseDone), cs.GetSuiteStatus().GetPhase(),
					"cluster %q (%s) has not finished running the scan", sc.name, sc.id)
			}
			require.Truef(c, found, "scan config status missing cluster %q (%s)", sc.name, sc.id)
		}
	}, 5*time.Minute, 30*time.Second)

	// 3. Each staged cluster should produce real results (at least one PASS
	// and one FAIL from the real ocp4-cis OVAL evaluation, not
	// NOT-APPLICABLE), attributed to that cluster in Central, and Central's
	// per-cluster rows for this scan configuration must match the cluster's
	// own Compliance Operator results exactly: same check UIDs, same
	// statuses, no duplicates, no rows for unstaged clusters. Check UIDs are
	// per-cluster Kubernetes object identities, so a result set swapped or
	// copied between cluster ids cannot match. Every attempt re-reads BOTH
	// sides fresh -- the clusters' own ComplianceCheckResult objects and
	// Central's rows -- as defense in depth (the unscheduled configuration
	// cannot rerun, but a fresh pair of snapshots is also the cheapest way
	// to ride out any transient inconsistency while Central ingests).
	// ocp4-cis platform checks are real OVAL evaluations against kind-ocp's
	// real OpenShift API surface and platform objects, and Central needs
	// time to ingest them, so give it a generous window.
	kubeconfigDir := os.Getenv("MC_KUBECONFIG_DIR")
	require.NotEmpty(t, kubeconfigDir,
		"MC_KUBECONFIG_DIR must point at the per-cluster kubeconfig dir staged by tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh")
	clusterClients := make(map[string]ctrlClient.Client, len(staged))
	for _, sc := range staged {
		clusterClients[sc.id] = dynamicClientForStagedCluster(t, kubeconfigDir, sc.name)
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		expectedByCluster := make(map[string]map[string]complianceoperatorv1.ComplianceCheckStatus, len(staged))
		uidOwner := make(map[string]string, len(staged)) // check uid -> cluster id that produced it
		for _, sc := range staged {
			client := clusterClients[sc.id]
			requireClusterSuiteDoneCheck(c, client, scanName, sc)
			results := checkResultsByUID(c, client, scanName, sc)
			for uid := range results {
				other, dup := uidOwner[uid]
				require.Falsef(c, dup,
					"check result uid %s exists on staged clusters %s and %s; attribution cannot be verified when clusters share check UIDs",
					uid, other, sc.id)
				uidOwner[uid] = sc.id
			}
			expectedByCluster[sc.id] = results
		}
		rows := centralRowsForScanConfig(ctx, c, resultsSvc, scanName)
		byCluster := make(map[string]map[v2.ComplianceCheckStatus]bool)
		centralRows := make([]compliancemc.CentralRow, 0, len(rows))
		for _, r := range rows {
			centralRows = append(centralRows, compliancemc.CentralRow{
				ClusterID: r.GetClusterId(),
				CheckUID:  r.GetResult().GetCheckUid(),
				Status:    r.GetResult().GetStatus(),
			})
			if byCluster[r.GetClusterId()] == nil {
				byCluster[r.GetClusterId()] = make(map[v2.ComplianceCheckStatus]bool)
			}
			byCluster[r.GetClusterId()][r.GetResult().GetStatus()] = true
		}
		for _, sc := range staged {
			require.Containsf(c, byCluster, sc.id, "no results yet for cluster %q (%s)", sc.name, sc.id)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_PASS], "cluster %q missing a real PASS result (ocp4-cis would be all N/A without kind-ocp's OpenShift platform objects)", sc.name)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_FAIL], "cluster %q missing a real FAIL result (ocp4-cis would be all N/A without kind-ocp's OpenShift platform objects)", sc.name)
		}
		mismatches := compliancemc.CompareCheckResults(expectedByCluster, centralRows)
		assert.Emptyf(c, mismatches,
			"Central's per-cluster results do not match the clusters' own Compliance Operator results (staged clusters: %s)", staged)
	}, 15*time.Minute, 30*time.Second)
}
