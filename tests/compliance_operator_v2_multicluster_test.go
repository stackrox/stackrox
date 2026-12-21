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

type stagedCluster struct {
	name string
	id   string
}

// proofRow is one cluster row of the framework's readiness artifact,
// proof.json (see tests/e2e/kind-multicluster): name, ready flag, and the
// Central cluster id the readiness gate resolved.
type proofRow struct {
	Name      string `json:"name"`
	Ready     bool   `json:"ready"`
	CentralID string `json:"centralId"`
	Error     string `json:"error"`
}

type proofFile struct {
	Clusters []proofRow `json:"clusters"`
}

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

// scanConfigStatus fetches the scan configuration's status by the id
// CreateComplianceScanConfiguration returned, instead of listing every
// config. Each call gets its own deadline so a stalled RPC cannot wedge the
// surrounding poll past its budget.
func scanConfigStatus(ctx context.Context, svc v2.ComplianceScanConfigurationServiceClient, id string) (*v2.ComplianceScanConfigurationStatus, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return svc.GetComplianceScanConfiguration(callCtx, &v2.ResourceByID{Id: id})
}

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

// requireClusterSuiteCheck asserts on the cluster itself that the suite ran
// to the expected terminal state: phase DONE and -- because this fixture's
// profile yields real FAIL checks -- result NON-COMPLIANT. A bare phase
// check would let a DONE/ERROR suite with well-formed rows pass.
func requireClusterSuiteCheck(c *assert.CollectT, client ctrlClient.Client, scanName string, sc stagedCluster) {
	callCtx, cancel := context.WithTimeout(context.Background(), waitForDoneInterval)
	defer cancel()
	var suite complianceoperatorv1.ComplianceSuite
	err := client.Get(callCtx, types.NamespacedName{Name: scanName, Namespace: coNamespaceV2}, &suite)
	require.NoErrorf(c, err, "getting ComplianceSuite %s on cluster %q (%s)", scanName, sc.name, sc.id)
	require.Equalf(c, complianceoperatorv1.PhaseDone, suite.Status.Phase,
		"ComplianceSuite %s not DONE on cluster %q (%s) (current phase is %q)", scanName, sc.name, sc.id, suite.Status.Phase)
	require.Equalf(c, complianceoperatorv1.ResultNonCompliant, suite.Status.Result,
		"ComplianceSuite %s on cluster %q (%s) has terminal result %q, want NON-COMPLIANT (the profile must produce real FAIL checks; error: %q)",
		scanName, sc.name, sc.id, suite.Status.Result, suite.Status.ErrorMessage)
}

// requireBindingProfileCheck asserts the live ScanSettingBinding (which
// Sensor creates from the Central scan config, named after the suite)
// references the requested profile: without it, any installed profile
// yielding PASS and FAIL rows under the suite label would satisfy the
// UID-keyed comparison.
func requireBindingProfileCheck(c *assert.CollectT, client ctrlClient.Client, scanName, profile string, sc stagedCluster) {
	callCtx, cancel := context.WithTimeout(context.Background(), waitForDoneInterval)
	defer cancel()
	var binding complianceoperatorv1.ScanSettingBinding
	err := client.Get(callCtx, types.NamespacedName{Name: scanName, Namespace: coNamespaceV2}, &binding)
	require.NoErrorf(c, err, "getting ScanSettingBinding %s on cluster %q (%s)", scanName, sc.name, sc.id)
	var found bool
	for _, p := range binding.Profiles {
		if p.Name == profile && p.Kind == "Profile" {
			found = true
		}
	}
	require.Truef(c, found, "ScanSettingBinding %s on cluster %q (%s) does not reference profile %q (profiles: %v)",
		scanName, sc.name, sc.id, profile, binding.Profiles)
}

// checkResultsByUID returns the cluster's own check results keyed by
// ComplianceCheckResult object UID: Sensor forwards that UID as the result
// id and Central exposes it as check_uid, so comparing Central's rows by
// UID against this map proves per-cluster attribution.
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

// centralRowsForScanConfig fetches all of Central's check-result rows for
// the scan configuration, paging past the endpoint's 1000-row page cap and
// failing on truncation instead of comparing a partial set. Pages are
// sorted by _id because the SQL pagination builder maps DocID to the
// primary key (the result UID), making offsets deterministic.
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

// TestComplianceV2MultiClusterScanFanout verifies compliance over more than
// one secured cluster -- a scenario no Prow job or single-cluster kind test
// can cover -- using the multi-cluster kind harness in
// tests/e2e/kind-compliance: one scan configuration targeting every staged
// cluster must fan out, every cluster's ComplianceSuite must run to its
// terminal state (phase DONE, result NON-COMPLIANT -- the profile yields
// real FAIL checks), the ScanSettingBinding must reference the requested
// profile, and real per-cluster PASS/FAIL results must round-trip to Central
// attributed to the cluster that produced them.
func TestComplianceV2MultiClusterScanFanout(t *testing.T) {
	const realProfile = "ocp4-cis" // shipped by the real ocp4 ProfileBundle
	ctx := context.Background()

	// The pre-poll setup RPCs are quick when healthy; a 2-minute budget
	// makes a stalled call fail fast instead of wedging the test until go
	// test's own -timeout kills it.
	setupCtx, cancelSetup := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelSetup()

	staged := stagedClusters(t)

	conn := centralgrpc.GRPCConnectionToCentral(t)
	integrationSvc := v2.NewComplianceIntegrationServiceClient(conn)
	profileSvc := v2.NewComplianceProfileServiceClient(conn)
	scanCfgSvc := v2.NewComplianceScanConfigurationServiceClient(conn)
	resultsSvc := v2.NewComplianceResultsServiceClient(conn)

	integrations, err := integrationSvc.ListComplianceIntegrations(setupCtx, &v2.RawQuery{Query: ""})
	require.NoError(t, err)
	clusterIDToName := make(map[string]string, len(integrations.GetIntegrations()))
	for _, in := range integrations.GetIntegrations() {
		assert.NotEmpty(t, in.GetClusterId(), "integration missing cluster id")
		assert.NotEmpty(t, in.GetClusterName(), "integration missing cluster name")
		assert.Equalf(t, v2.COStatus_HEALTHY, in.GetStatus(),
			"CO integration for cluster %q is not healthy: %v", in.GetClusterName(), in.GetStatusErrors())
		_, dup := clusterIDToName[in.GetClusterId()]
		assert.Falsef(t, dup, "duplicate cluster id %s across integrations", in.GetClusterId())
		clusterIDToName[in.GetClusterId()] = in.GetClusterName()
	}
	require.Lenf(t, clusterIDToName, len(staged),
		"expected exactly the %d staged clusters to have compliance integrations, found %d: %v",
		len(staged), len(clusterIDToName), clusterIDToName)
	clusterIDs := make([]string, 0, len(staged))
	for _, sc := range staged {
		require.Containsf(t, clusterIDToName, sc.id,
			"staged cluster %q (%s) has no compliance integration; integrations: %v", sc.name, sc.id, clusterIDToName)
		clusterIDs = append(clusterIDs, sc.id)
	}

	for _, sc := range staged {
		profiles, err := profileSvc.ListComplianceProfiles(setupCtx, &v2.ProfilesForClusterRequest{ClusterId: sc.id})
		require.NoError(t, err)
		require.Truef(t, hasProfile(profiles.GetProfiles(), realProfile),
			"staged cluster %q (%s) does not expose profile %q", sc.name, sc.id, realProfile)
	}
	t.Logf("targeting %d staged clusters with profile %q: %v", len(staged), realProfile, staged)

	// No schedule: with an empty suite schedule CO creates no rerunner, so
	// no scheduled rescan can replace the cluster-side results mid-poll.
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
	created, err := scanCfgSvc.CreateComplianceScanConfiguration(setupCtx, req)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// A leftover config keeps the profile bound and blocks a local rerun.
		if err := deleteScanConfig(cleanupCtx, created.GetId(), scanCfgSvc); err != nil {
			t.Logf("cleanup: deleting scan config %s failed: %v", created.GetId(), err)
		}
	})

	// One poll, by the created config's id: Central must report exactly the
	// staged clusters, each with the suite in its terminal state. The exact
	// count also rejects rows for clusters that were never staged.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ours, err := scanConfigStatus(ctx, scanCfgSvc, created.GetId())
		require.NoError(c, err)
		require.Lenf(c, ours.GetClusterStatus(), len(staged),
			"scan config status must list exactly the %d staged clusters, got %d", len(staged), len(ours.GetClusterStatus()))
		terminal := make(map[string]string, len(ours.GetClusterStatus()))
		for _, cs := range ours.GetClusterStatus() {
			terminal[cs.GetClusterId()] = cs.GetSuiteStatus().GetPhase() + "/" + cs.GetSuiteStatus().GetResult()
		}
		for _, sc := range staged {
			require.Containsf(c, terminal, sc.id, "scan config status missing cluster %q (%s)", sc.name, sc.id)
			require.Equalf(c, string(complianceoperatorv1.PhaseDone)+"/"+string(complianceoperatorv1.ResultNonCompliant),
				terminal[sc.id],
				"cluster %q (%s) has not finished the scan (Central reports phase/result)", sc.name, sc.id)
		}
	}, 5*time.Minute, 30*time.Second)

	kubeconfigDir := os.Getenv("MC_KUBECONFIG_DIR")
	require.NotEmpty(t, kubeconfigDir,
		"MC_KUBECONFIG_DIR must point at the per-cluster kubeconfig dir staged by tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh")
	clusterClients := make(map[string]ctrlClient.Client, len(staged))
	for _, sc := range staged {
		clusterClients[sc.id] = dynamicClientForStagedCluster(t, kubeconfigDir, sc.name)
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		expectedByCluster := make(map[string]map[string]complianceoperatorv1.ComplianceCheckStatus, len(staged))
		checkUIDToClusterID := make(map[string]string, len(staged))
		for _, sc := range staged {
			client := clusterClients[sc.id]
			requireClusterSuiteCheck(c, client, scanName, sc)
			requireBindingProfileCheck(c, client, scanName, realProfile, sc)
			results := checkResultsByUID(c, client, scanName, sc)
			for uid := range results {
				other, dup := checkUIDToClusterID[uid]
				require.Falsef(c, dup,
					"check result uid %s exists on staged clusters %s and %s; attribution cannot be verified when clusters share check UIDs",
					uid, other, sc.id)
				checkUIDToClusterID[uid] = sc.id
			}
			expectedByCluster[sc.id] = results
		}
		rowsCtx, cancelRows := context.WithTimeout(ctx, 60*time.Second)
		defer cancelRows()
		rows := centralRowsForScanConfig(rowsCtx, c, resultsSvc, scanName)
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
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_PASS], "cluster %q missing a real PASS result", sc.name)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_FAIL], "cluster %q missing a real FAIL result", sc.name)
		}
		mismatches := compliancemc.CompareCheckResults(expectedByCluster, centralRows)
		assert.Emptyf(c, mismatches,
			"Central's per-cluster results do not match the clusters' own Compliance Operator results (staged clusters: %s)", staged)
	}, 15*time.Minute, 30*time.Second)
}
