package common

import (
	"context"

	"github.com/pkg/errors"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/component-helpers/auth/rbac/validation"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// defaultUserFacingClusterRoles are the built-in ClusterRoles into which OLMv0 role aggregation
// folds permissions for operator-provided APIs.
var defaultUserFacingClusterRoles = []string{"edit", "admin"}

// FindUnsafeRBAC reports whether any of the default user-facing ClusterRoles grants permission
// to create the given platform.stackrox.io resource. Such a grant lets namespace-scoped editors
// and admins create custom resources in namespaces they control, e.g. via OLMv0 role aggregation.
// A non-nil error means the check could not be completed.
func FindUnsafeRBAC(ctx context.Context, reader ctrlClient.Reader, resource string) (bool, error) {
	createRule := rbacv1.PolicyRule{
		APIGroups: []string{platform.GroupVersion.Group},
		Resources: []string{resource},
		Verbs:     []string{"create"},
	}
	for _, name := range defaultUserFacingClusterRoles {
		role := &rbacv1.ClusterRole{}
		if err := reader.Get(ctx, ctrlClient.ObjectKey{Name: name}, role); err != nil {
			if apiErrors.IsNotFound(err) {
				continue
			}
			return false, errors.Wrapf(err, "getting ClusterRole %q", name)
		}
		if covered, _ := validation.Covers(role.Rules, []rbacv1.PolicyRule{createRule}); covered {
			return true, nil
		}
	}
	return false, nil
}
