package common

import (
	"context"
	"slices"

	"github.com/pkg/errors"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	rbacv1 "k8s.io/api/rbac/v1"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// OLMManagedLabelKey is set by OLMv0 on generated ClusterRoles.
	OLMManagedLabelKey = "olm.managed"
	// AggregateToEditLabelKey causes Kubernetes to aggregate a ClusterRole into the built-in edit ClusterRole.
	AggregateToEditLabelKey = "rbac.authorization.k8s.io/aggregate-to-edit"
	// AggregateToAdminLabelKey causes Kubernetes to aggregate a ClusterRole into the built-in admin ClusterRole.
	AggregateToAdminLabelKey = "rbac.authorization.k8s.io/aggregate-to-admin"

	// ResourceSecuredClusters is the plural resource name for SecuredCluster CRs.
	ResourceSecuredClusters = "securedclusters"
	// ResourceCentrals is the plural resource name for Central CRs.
	ResourceCentrals = "centrals"
)

var (
	trackedResources = []string{ResourceSecuredClusters, ResourceCentrals}
	mutatingVerbs    = []string{"create", "update", "patch", "*"}
)

// DetectUnsafeOLMRoleAggregation queries OLMv0-managed ClusterRoles via the provided
// (uncached) reader and returns a map from plural resource name ("securedclusters",
// "centrals") to sorted ClusterRole names that carry active edit/admin aggregation
// labels and grant mutating verbs on platform.stackrox.io CRs.
func DetectUnsafeOLMRoleAggregation(ctx context.Context, reader ctrlClient.Reader) (map[string][]string, error) {
	crList := &rbacv1.ClusterRoleList{}
	if err := reader.List(ctx, crList, ctrlClient.MatchingLabels{OLMManagedLabelKey: "true"}); err != nil {
		return nil, errors.Wrap(err, "listing OLM-managed ClusterRoles")
	}

	byResource := make(map[string][]string, len(trackedResources))
	for i := range crList.Items {
		cr := &crList.Items[i]
		if cr.Labels[AggregateToEditLabelKey] != "true" && cr.Labels[AggregateToAdminLabelKey] != "true" {
			continue
		}
		for _, res := range trackedResources {
			if grantsMutatingAccess(cr.Rules, platform.GroupVersion.Group, res) {
				byResource[res] = append(byResource[res], cr.Name)
			}
		}
	}

	for res := range byResource {
		slices.Sort(byResource[res])
	}
	return byResource, nil
}

func grantsMutatingAccess(rules []rbacv1.PolicyRule, apiGroup, resource string) bool {
	for i := range rules {
		r := &rules[i]
		if !(slices.Contains(r.APIGroups, apiGroup) || slices.Contains(r.APIGroups, "*")) {
			continue
		}
		if !(slices.Contains(r.Resources, resource) || slices.Contains(r.Resources, "*")) {
			continue
		}
		if slices.ContainsFunc(r.Verbs, func(v string) bool { return slices.Contains(mutatingVerbs, v) }) {
			return true
		}
	}
	return false
}
