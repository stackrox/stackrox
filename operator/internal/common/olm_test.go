package common

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestDetectUnsafeOLMRoleAggregation(t *testing.T) {
	sch := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(sch))

	makeCR := func(name string, labels map[string]string, rules ...rbacv1.PolicyRule) *rbacv1.ClusterRole {
		return &rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
			Rules:      rules,
		}
	}

	scRule := rbacv1.PolicyRule{
		APIGroups: []string{"platform.stackrox.io"},
		Resources: []string{"securedclusters"},
		Verbs:     []string{"create", "update", "patch", "delete"},
	}
	centralRule := rbacv1.PolicyRule{
		APIGroups: []string{"platform.stackrox.io"},
		Resources: []string{"centrals"},
		Verbs:     []string{"create", "update", "patch", "delete"},
	}

	tests := map[string]struct {
		objects      []ctrlClient.Object
		wantSecured  []string
		wantCentrals []string
	}{
		"empty cluster (OLMv1 / Helm / vanilla k8s)": {},
		"patched OCP keeps ClusterRole without aggregate-to-edit/admin labels": {
			objects: []ctrlClient.Object{
				makeCR("securedclusters.platform.stackrox.io-v1alpha1-edit",
					map[string]string{OLMManagedLabelKey: "true"}, scRule),
				makeCR("centrals.platform.stackrox.io-v1alpha1-edit",
					map[string]string{OLMManagedLabelKey: "true", AggregateToEditLabelKey: "false", AggregateToAdminLabelKey: "false"},
					centralRule),
			},
		},
		"view-only aggregation is not flagged": {
			objects: []ctrlClient.Object{
				makeCR("securedclusters.platform.stackrox.io-v1alpha1-view",
					map[string]string{OLMManagedLabelKey: "true", "rbac.authorization.k8s.io/aggregate-to-view": "true"},
					scRule),
			},
		},
		"non-OLM ClusterRole is not flagged": {
			objects: []ctrlClient.Object{
				makeCR("custom-edit-role", map[string]string{AggregateToEditLabelKey: "true"}, scRule),
			},
		},
		"detects edit and admin aggregated roles sorted": {
			objects: []ctrlClient.Object{
				makeCR("securedclusters.platform.stackrox.io-v1alpha1-edit",
					map[string]string{OLMManagedLabelKey: "true", AggregateToEditLabelKey: "true"}, scRule),
				makeCR("securedclusters.platform.stackrox.io-v1alpha1-admin",
					map[string]string{OLMManagedLabelKey: "true", AggregateToAdminLabelKey: "true"}, scRule),
				makeCR("centrals.platform.stackrox.io-v1alpha1-edit",
					map[string]string{OLMManagedLabelKey: "true", AggregateToEditLabelKey: "true"}, centralRule),
			},
			wantSecured: []string{
				"securedclusters.platform.stackrox.io-v1alpha1-admin",
				"securedclusters.platform.stackrox.io-v1alpha1-edit",
			},
			wantCentrals: []string{"centrals.platform.stackrox.io-v1alpha1-edit"},
		},
		"wildcard rule matches both resources": {
			objects: []ctrlClient.Object{
				makeCR("wildcard-olm-role",
					map[string]string{OLMManagedLabelKey: "true", AggregateToAdminLabelKey: "true"},
					rbacv1.PolicyRule{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}),
			},
			wantSecured:  []string{"wildcard-olm-role"},
			wantCentrals: []string{"wildcard-olm-role"},
		},
		"read-only verbs even with aggregate-to-edit are not flagged": {
			objects: []ctrlClient.Object{
				makeCR("readonly-edit-role",
					map[string]string{OLMManagedLabelKey: "true", AggregateToEditLabelKey: "true"},
					rbacv1.PolicyRule{APIGroups: []string{"platform.stackrox.io"}, Resources: []string{"securedclusters"}, Verbs: []string{"get", "list", "watch"}}),
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			client := fake.NewClientBuilder().WithScheme(sch).WithObjects(tc.objects...).Build()
			report, err := DetectUnsafeOLMRoleAggregation(context.Background(), client)
			require.NoError(t, err)
			assert.Equal(t, tc.wantSecured, report[ResourceSecuredClusters])
			assert.Equal(t, tc.wantCentrals, report[ResourceCentrals])
		})
	}
}
