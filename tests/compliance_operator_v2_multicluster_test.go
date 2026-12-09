//go:build compliance_multicluster

package tests

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	complianceoperatorv1 "github.com/ComplianceAsCode/compliance-operator/pkg/apis/compliance/v1alpha1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/pkg/testutils/centralgrpc"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hasProfile(profiles []*v2.ComplianceProfile, name string) bool {
	for _, p := range profiles {
		if p.GetName() == name {
			return true
		}
	}
	return false
}

// stagedCluster is one secured cluster staged by the harness: the cluster
// name kind-ocp created, plus the id Central assigned it, captured by
// setup-multicluster-compliance-ci.sh when the cluster passed its readiness
// gate (one file per cluster under $MC_CLUSTER_IDS_DIR).
type stagedCluster struct {
	name string
	id   string
}

// stagedClusters returns exactly the clusters this harness run stood up.
// Reading the staged ids -- instead of targeting whatever integrations
// Central happens to list -- pins the test to the harness's cluster set, so
// a stale or missing cluster registration fails loudly instead of silently
// substituting some other cluster.
func stagedClusters(t *testing.T) []stagedCluster {
	t.Helper()
	dir := os.Getenv("MC_CLUSTER_IDS_DIR")
	require.NotEmpty(t, dir,
		"MC_CLUSTER_IDS_DIR must point at the cluster-ids state dir written by tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh")
	entries, err := os.ReadDir(dir)
	require.NoErrorf(t, err, "reading staged cluster ids in %s (did the harness 'up' step run?)", dir)
	clusters := make([]stagedCluster, 0, len(entries))
	for _, e := range entries {
		content, err := os.ReadFile(filepath.Join(dir, e.Name()))
		require.NoError(t, err)
		id := strings.TrimSpace(string(content))
		require.NotEmptyf(t, id, "staged cluster %q has an empty id", e.Name())
		clusters = append(clusters, stagedCluster{name: e.Name(), id: id})
	}
	require.GreaterOrEqualf(t, len(clusters), 2,
		"multi-cluster scan fan-out needs >=2 staged clusters, found %d in %s", len(clusters), dir)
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
//     for that configuration actually RUNS to completion (phase DONE).
//  3. Real OVAL-evaluated PASS and FAIL results round-trip from each staged
//     cluster and are attributed to that cluster in Central.
//
// NOTE on attribution: both staged clusters run the same profile on
// near-identical clusters, so identical-looking result sets per cluster are
// expected; this test cannot distinguish a result set that Central copied
// or swapped between cluster ids from a correctly attributed one. Closing
// that gap needs per-cluster distinguishable expectations (see the suite
// README's known limitations).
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

	// 2. One scan configuration targeting every staged cluster.
	scanName := fmt.Sprintf("mc-fanout-%s", uuid.NewV4().String())
	req := &v2.ComplianceScanConfiguration{
		ScanName: scanName,
		Clusters: clusterIDs,
		ScanConfig: &v2.BaseComplianceScanConfigurationSettings{
			OneTimeScan:  false,
			Profiles:     []string{realProfile},
			Description:  "multi-cluster ocp4-cis scan fan-out",
			ScanSchedule: initialSchedule,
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
				require.Equalf(c, complianceoperatorv1.PhaseDone, cs.GetSuiteStatus().GetPhase(),
					"cluster %q (%s) has not finished running the scan", sc.name, sc.id)
			}
			require.Truef(c, found, "scan config status missing cluster %q (%s)", sc.name, sc.id)
		}
	}, 5*time.Minute, 30*time.Second)

	// 3. Each staged cluster should produce real results (at least one PASS
	// and one FAIL from the real ocp4-cis OVAL evaluation, not
	// NOT-APPLICABLE), attributed to that cluster in Central. ocp4-cis
	// platform checks are real OVAL evaluations against kind-ocp's real
	// OpenShift API surface and platform objects, so give it a generous
	// window.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		results, err := resultsSvc.GetComplianceScanResults(ctx, &v2.RawQuery{Query: ""})
		require.NoError(c, err)
		byCluster := make(map[string]map[v2.ComplianceCheckStatus]bool)
		for _, r := range results.GetScanResults() {
			if r.GetScanName() != scanName {
				continue
			}
			cid := r.GetClusterId()
			if byCluster[cid] == nil {
				byCluster[cid] = make(map[v2.ComplianceCheckStatus]bool)
			}
			byCluster[cid][r.GetResult().GetStatus()] = true
		}
		for _, sc := range staged {
			require.Containsf(c, byCluster, sc.id, "no results yet for cluster %q (%s)", sc.name, sc.id)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_PASS], "cluster %q missing a real PASS result (ocp4-cis would be all N/A without kind-ocp's OpenShift platform objects)", sc.name)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_FAIL], "cluster %q missing a real FAIL result (ocp4-cis would be all N/A without kind-ocp's OpenShift platform objects)", sc.name)
		}
	}, 15*time.Minute, 30*time.Second)
}
