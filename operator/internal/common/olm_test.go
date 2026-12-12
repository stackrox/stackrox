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
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func clusterRole(name string, rules ...rbacv1.PolicyRule) *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Rules:      rules,
	}
}

func TestFindUnsafeRBAC(t *testing.T) {
	unrelatedRule := rbacv1.PolicyRule{
		APIGroups: []string{"apps"},
		Resources: []string{"deployments"},
		Verbs:     []string{"create", "update", "patch", "delete"},
	}
	securedClusterWriteRule := rbacv1.PolicyRule{
		APIGroups: []string{"platform.stackrox.io"},
		Resources: []string{"securedclusters"},
		Verbs:     []string{"create", "update", "patch", "delete"},
	}
	tests := map[string]struct {
		roles      []ctrlClient.Object
		resource   string
		wantUnsafe bool
	}{
		"no roles": {
			resource: "securedclusters",
		},
		"roles without stackrox rules": {
			roles:    []ctrlClient.Object{clusterRole("edit", unrelatedRule), clusterRole("admin", unrelatedRule)},
			resource: "securedclusters",
		},
		"read-only access": {
			roles: []ctrlClient.Object{clusterRole("edit", rbacv1.PolicyRule{
				APIGroups: []string{"platform.stackrox.io"},
				Resources: []string{"securedclusters"},
				Verbs:     []string{"get", "list", "watch"},
			})},
			resource: "securedclusters",
		},
		"edit grants create": {
			roles:      []ctrlClient.Object{clusterRole("edit", unrelatedRule, securedClusterWriteRule)},
			resource:   "securedclusters",
			wantUnsafe: true,
		},
		"admin grants create": {
			roles:      []ctrlClient.Object{clusterRole("edit", unrelatedRule), clusterRole("admin", securedClusterWriteRule)},
			resource:   "securedclusters",
			wantUnsafe: true,
		},
		"grant for other resource only": {
			roles:    []ctrlClient.Object{clusterRole("edit", securedClusterWriteRule)},
			resource: "centrals",
		},
		"wildcard verbs": {
			roles: []ctrlClient.Object{clusterRole("edit", rbacv1.PolicyRule{
				APIGroups: []string{"platform.stackrox.io"},
				Resources: []string{"centrals"},
				Verbs:     []string{"*"},
			})},
			resource:   "centrals",
			wantUnsafe: true,
		},
		"wildcard resources and groups": {
			roles: []ctrlClient.Object{clusterRole("admin", rbacv1.PolicyRule{
				APIGroups: []string{"*"},
				Resources: []string{"*"},
				Verbs:     []string{"create"},
			})},
			resource:   "centrals",
			wantUnsafe: true,
		},
		"restricted by resource names": {
			roles: []ctrlClient.Object{clusterRole("edit", rbacv1.PolicyRule{
				APIGroups:     []string{"platform.stackrox.io"},
				Resources:     []string{"securedclusters"},
				ResourceNames: []string{"some-name"},
				Verbs:         []string{"create"},
			})},
			resource: "securedclusters",
		},
		"grant in non-default role is ignored": {
			roles:    []ctrlClient.Object{clusterRole("securedclusters.platform.stackrox.io-v1alpha1-edit", securedClusterWriteRule)},
			resource: "securedclusters",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			client := buildRBACClient(t, interceptor.Funcs{}, tt.roles...)
			unsafe, err := FindUnsafeRBAC(context.Background(), client, tt.resource)
			require.NoError(t, err)
			assert.Equal(t, tt.wantUnsafe, unsafe)
		})
	}
}

func TestFindUnsafeRBACLookupError(t *testing.T) {
	client := buildRBACClient(t, interceptor.Funcs{
		Get: func(ctx context.Context, c ctrlClient.WithWatch, key ctrlClient.ObjectKey, obj ctrlClient.Object, opts ...ctrlClient.GetOption) error {
			return assert.AnError
		},
	})
	unsafe, err := FindUnsafeRBAC(context.Background(), client, "securedclusters")
	assert.ErrorIs(t, err, assert.AnError)
	assert.False(t, unsafe)
}

func buildRBACClient(t *testing.T, funcs interceptor.Funcs, objects ...ctrlClient.Object) ctrlClient.Client {
	sch := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(sch))
	return fake.NewClientBuilder().
		WithScheme(sch).
		WithObjects(objects...).
		WithInterceptorFuncs(funcs).
		Build()
}
