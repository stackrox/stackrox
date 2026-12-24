//go:build compliance && compliance_multicluster

package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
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

func TestLoadMultiClusterTargets(t *testing.T) {
	const inventory = `{"east":{"kubeconfig":"/cluster/config","context":"east-context"},` +
		`"west":{"kubeconfig":"/cluster/config","context":"west-context"}}`
	const ids = `{"west":"west-id","east":"east-id"}`
	cases := map[string]struct {
		inventory string
		ids       string
		wantError string
	}{
		"exact match":      {inventory, ids, ""},
		"one cluster":      {`{"east":{"kubeconfig":"/cluster/config","context":"east-context"}}`, ids, "exactly two clusters"},
		"missing context":  {`{"east":{"kubeconfig":"/cluster/config"},"west":{}}`, ids, "must have a name, kubeconfig, and context"},
		"partial IDs":      {inventory, `{"east":"east-id"}`, "expected 2 verified cluster IDs"},
		"extra ID":         {inventory, `{"east":"east-id","west":"west-id","other":"other-id"}`, "expected 2 verified cluster IDs"},
		"different name":   {inventory, `{"east":"east-id","West":"west-id"}`, `cluster "west" has no verified Central ID`},
		"blank ID":         {inventory, `{"east":"east-id","west":""}`, `cluster "west" has no verified Central ID`},
		"duplicate ID":     {inventory, `{"east":"east-id","west":"east-id"}`, "multiple clusters share Central ID"},
		"missing IDs file": {inventory, "", "no such file"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			inventoryPath := filepath.Join(dir, "clusters.json")
			idsPath := filepath.Join(dir, "cluster-ids.json")
			require.NoError(t, os.WriteFile(inventoryPath, []byte(tc.inventory), 0600))
			if tc.ids != "" {
				require.NoError(t, os.WriteFile(idsPath, []byte(tc.ids), 0600))
			}
			targets, err := loadMultiClusterTargets(inventoryPath, idsPath)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.Nil(t, targets)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []multiClusterTarget{
				{name: "east", id: "east-id", clusterAccess: clusterAccess{Kubeconfig: "/cluster/config", Context: "east-context"}},
				{name: "west", id: "west-id", clusterAccess: clusterAccess{Kubeconfig: "/cluster/config", Context: "west-context"}},
			}, targets)
		})
	}
}

func TestComplianceV2MultiClusterScanFanout(t *testing.T) {
	const realProfile = "ocp4-cis" // shipped by the real ocp4 ProfileBundle
	ctx := t.Context()

	inventoryPath := os.Getenv("CLUSTERS_FILE")
	workDir := os.Getenv("WORK")
	require.NotEmpty(t, inventoryPath, "CLUSTERS_FILE must point to the cluster inventory")
	require.NotEmpty(t, workDir, "WORK must point to the shared run directory")
	targets, err := loadMultiClusterTargets(inventoryPath, filepath.Join(workDir, "cluster-ids.json"))
	require.NoError(t, err)

	conn := centralgrpc.GRPCConnectionToCentral(t)
	integrationSvc := v2.NewComplianceIntegrationServiceClient(conn)
	profileSvc := v2.NewComplianceProfileServiceClient(conn)
	scanCfgSvc := v2.NewComplianceScanConfigurationServiceClient(conn)
	resultsSvc := v2.NewComplianceResultsServiceClient(conn)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		resp, err := integrationSvc.ListComplianceIntegrations(callCtx, &v2.RawQuery{})
		require.NoError(c, err)
		require.Len(c, resp.GetIntegrations(), len(targets), "expected one Compliance Operator integration per target cluster")
		integrations := make(map[string]*v2.ComplianceIntegration, len(targets))
		for _, in := range resp.GetIntegrations() {
			integrations[in.GetClusterId()] = in
		}
		for _, sc := range targets {
			in := integrations[sc.id]
			require.NotNilf(c, in, "no Compliance Operator integration for cluster %q (%s)", sc.name, sc.id)
			assert.Equalf(c, sc.name, in.GetClusterName(), "integration name for cluster ID %s", sc.id)
			assert.Equalf(c, v2.COStatus_HEALTHY, in.GetStatus(),
				"CO integration for cluster %q is not healthy: %v", sc.name, in.GetStatusErrors())
			profiles, err := profileSvc.ListComplianceProfiles(callCtx, &v2.ProfilesForClusterRequest{ClusterId: sc.id})
			if assert.NoErrorf(c, err, "listing profiles for cluster %q (%s)", sc.name, sc.id) {
				assert.Truef(c, slices.ContainsFunc(profiles.GetProfiles(), func(p *v2.ComplianceProfile) bool {
					return p.GetName() == realProfile && p.GetOperatorKind() == v2.ComplianceProfile_PROFILE
				}), "cluster %q (%s) does not expose Profile %q", sc.name, sc.id, realProfile)
			}
		}
	}, 10*time.Minute, 10*time.Second, "waiting for both Compliance Operator integrations and their profiles")

	clusterIDs := make([]string, 0, len(targets))
	clusterClients := make(map[string]ctrlClient.Client, len(targets))
	for _, sc := range targets {
		clusterIDs = append(clusterIDs, sc.id)
		clusterClients[sc.id] = dynamicClientForCluster(t, sc)
	}
	t.Logf("targeting cluster IDs %v with profile %q", clusterIDs, realProfile)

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
	setupCtx, cancelSetup := context.WithTimeout(ctx, 2*time.Minute)
	created, err := scanCfgSvc.CreateComplianceScanConfiguration(setupCtx, req)
	cancelSetup()
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// A leftover config keeps the profile bound and blocks a local rerun.
		if err := deleteScanConfig(cleanupCtx, created.GetId(), scanCfgSvc); err != nil {
			t.Logf("cleanup: deleting scan config %s failed: %v", created.GetId(), err)
		}
	})

	// The exact count also rejects rows for clusters outside the inventory.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ours, err := scanConfigStatus(ctx, scanCfgSvc, created.GetId())
		require.NoError(c, err)
		require.Len(c, ours.GetClusterStatus(), len(targets), "scan config status must list exactly the target clusters")
		terminal := make(map[string]string, len(ours.GetClusterStatus()))
		for _, cs := range ours.GetClusterStatus() {
			terminal[cs.GetClusterId()] = cs.GetSuiteStatus().GetPhase() + "/" + cs.GetSuiteStatus().GetResult()
		}
		for _, sc := range targets {
			require.Containsf(c, terminal, sc.id, "scan config status missing cluster %q (%s)", sc.name, sc.id)
			require.Equalf(c, string(complianceoperatorv1.PhaseDone)+"/"+string(complianceoperatorv1.ResultNonCompliant),
				terminal[sc.id],
				"cluster %q (%s) has not finished the scan (Central reports phase/result)", sc.name, sc.id)
		}
	}, 5*time.Minute, 30*time.Second)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		expectedByCluster := make(map[string]map[string]complianceoperatorv1.ComplianceCheckStatus, len(targets))
		checkUIDToClusterID := make(map[string]string, len(targets))
		for _, sc := range targets {
			client := clusterClients[sc.id]
			requireClusterSuiteCheck(c, client, scanName, sc)
			requireBindingProfileCheck(c, client, scanName, realProfile, sc)
			results := checkResultsByUID(c, client, scanName, sc)
			for uid := range results {
				other, dup := checkUIDToClusterID[uid]
				require.Falsef(c, dup,
					"check result uid %s exists on clusters %s and %s; attribution cannot be verified when clusters share check UIDs",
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
		for _, sc := range targets {
			require.Containsf(c, byCluster, sc.id, "no results yet for cluster %q (%s)", sc.name, sc.id)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_PASS], "cluster %q missing a real PASS result", sc.name)
			assert.Truef(c, byCluster[sc.id][v2.ComplianceCheckStatus_FAIL], "cluster %q missing a real FAIL result", sc.name)
		}
		mismatches := compliancemc.CompareCheckResults(expectedByCluster, centralRows)
		assert.Emptyf(c, mismatches,
			"Central's per-cluster results do not match the clusters' own Compliance Operator results")
	}, 15*time.Minute, 30*time.Second)
}

type clusterAccess struct {
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
}

type multiClusterTarget struct {
	name string
	id   string
	clusterAccess
}

func loadMultiClusterTargets(inventoryPath, idsPath string) ([]multiClusterTarget, error) {
	inventoryJSON, err := os.ReadFile(inventoryPath)
	if err != nil {
		return nil, err
	}
	var inventory map[string]clusterAccess
	if err := json.Unmarshal(inventoryJSON, &inventory); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", inventoryPath, err)
	}
	if len(inventory) != 2 {
		return nil, fmt.Errorf("expected exactly two clusters in %s, got %d", inventoryPath, len(inventory))
	}

	idsJSON, err := os.ReadFile(idsPath)
	if err != nil {
		return nil, err
	}
	var ids map[string]string
	if err := json.Unmarshal(idsJSON, &ids); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", idsPath, err)
	}
	if len(ids) != len(inventory) {
		return nil, fmt.Errorf("expected %d verified cluster IDs in %s, got %d", len(inventory), idsPath, len(ids))
	}

	targets := make([]multiClusterTarget, 0, len(inventory))
	seenIDs := make(map[string]bool, len(inventory))
	for _, name := range slices.Sorted(maps.Keys(inventory)) {
		access := inventory[name]
		if name == "" || access.Kubeconfig == "" || access.Context == "" {
			return nil, fmt.Errorf("cluster %q in %s must have a name, kubeconfig, and context", name, inventoryPath)
		}
		id := ids[name]
		if id == "" {
			return nil, fmt.Errorf("cluster %q has no verified Central ID in %s", name, idsPath)
		}
		if seenIDs[id] {
			return nil, fmt.Errorf("multiple clusters share Central ID %q in %s", id, idsPath)
		}
		seenIDs[id] = true
		targets = append(targets, multiClusterTarget{name: name, id: id, clusterAccess: access})
	}
	return targets, nil
}

func scanConfigStatus(ctx context.Context, svc v2.ComplianceScanConfigurationServiceClient, id string) (*v2.ComplianceScanConfigurationStatus, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return svc.GetComplianceScanConfiguration(callCtx, &v2.ResourceByID{Id: id})
}

func dynamicClientForCluster(t *testing.T, target multiClusterTarget) ctrlClient.Client {
	t.Helper()
	restCfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: target.Kubeconfig},
		&clientcmd.ConfigOverrides{CurrentContext: target.Context},
	).ClientConfig()
	require.NoErrorf(t, err, "loading context %q for cluster %q from %s", target.Context, target.name, target.Kubeconfig)
	k8sutil.ConfigureRetryableTransport(t, restCfg)
	return newDynamicClientForConfig(t, restCfg)
}

// The suite must reach the terminal state phase DONE and result
// NON-COMPLIANT, because this fixture's profile yields real FAIL checks;
// a bare phase check would let a DONE/ERROR suite with well-formed rows
// pass.
func requireClusterSuiteCheck(c *assert.CollectT, client ctrlClient.Client, scanName string, sc multiClusterTarget) {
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

// Sensor creates the live ScanSettingBinding from the Central scan config,
// named after the suite. It must reference only the requested profile: without
// this check, any installed profile yielding PASS and FAIL rows under the
// suite label would satisfy the UID-keyed comparison.
func requireBindingProfileCheck(c *assert.CollectT, client ctrlClient.Client, scanName, profile string, sc multiClusterTarget) {
	callCtx, cancel := context.WithTimeout(context.Background(), waitForDoneInterval)
	defer cancel()
	var binding complianceoperatorv1.ScanSettingBinding
	err := client.Get(callCtx, types.NamespacedName{Name: scanName, Namespace: coNamespaceV2}, &binding)
	require.NoErrorf(c, err, "getting ScanSettingBinding %s on cluster %q (%s)", scanName, sc.name, sc.id)
	require.Lenf(c, binding.Profiles, 1, "ScanSettingBinding %s on cluster %q (%s) must reference exactly one profile",
		scanName, sc.name, sc.id)
	require.Equalf(c, profile, binding.Profiles[0].Name, "ScanSettingBinding %s on cluster %q (%s) profile name",
		scanName, sc.name, sc.id)
	require.Equalf(c, "Profile", binding.Profiles[0].Kind, "ScanSettingBinding %s on cluster %q (%s) profile kind",
		scanName, sc.name, sc.id)
}

// Sensor forwards each ComplianceCheckResult object UID as the result id
// and Central exposes it as check_uid, so keying this map by UID and
// comparing Central's rows against it proves per-cluster attribution.
func checkResultsByUID(c *assert.CollectT, client ctrlClient.Client, scanName string,
	sc multiClusterTarget) map[string]complianceoperatorv1.ComplianceCheckStatus {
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

// SQL maps DocID to the unique result UID, so page offsets are deterministic.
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
