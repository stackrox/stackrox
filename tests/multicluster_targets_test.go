//go:build compliance && (compliance_multicluster || admission_multicluster)

package tests

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stackrox/rox/tests/k8sutil"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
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
			require.Equal(t, []multiClusterTarget{
				{name: "east", id: "east-id", clusterAccess: clusterAccess{Kubeconfig: "/cluster/config", Context: "east-context"}},
				{name: "west", id: "west-id", clusterAccess: clusterAccess{Kubeconfig: "/cluster/config", Context: "west-context"}},
			}, targets)
		})
	}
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

// loadMultiClusterTargets pairs the kind-ocp inventory with the Bats-verified
// Central IDs, refusing to run against IDs that the registration case did not
// anchor to the live kube-system UIDs.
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

// k8sClientForCluster returns a typed client bound to one inventory kubeconfig
// and context, so every test action names the cluster it targets.
func k8sClientForCluster(t *testing.T, target multiClusterTarget) *kubernetes.Clientset {
	t.Helper()
	restCfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: target.Kubeconfig},
		&clientcmd.ConfigOverrides{CurrentContext: target.Context},
	).ClientConfig()
	require.NoErrorf(t, err, "loading context %q for cluster %q from %s", target.Context, target.name, target.Kubeconfig)
	k8sutil.ConfigureRetryableTransport(t, restCfg)
	clientset, err := kubernetes.NewForConfig(restCfg)
	require.NoError(t, err, "creating Kubernetes client for cluster %q", target.name)
	return clientset
}
