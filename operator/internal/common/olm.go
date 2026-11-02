package common

import (
	"context"
	"fmt"

	v1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// FindUnsafeRBAC returns an error if an unsafe RBAC resource exists, or if the lookup fails for a transient reason.
func FindUnsafeRBAC(ctx context.Context, client ctrlClient.Client, resource string) error {
	gvk := schema.GroupVersionKind{
		Group:   v1.SchemeGroupVersion.Group,
		Version: v1.SchemeGroupVersion.Version,
		Kind:    "ClusterRole",
	}
	key := ctrlClient.ObjectKey{Name: fmt.Sprintf("%s.platform.stackrox.io-v1alpha1-edit", resource)}
	return VerifyResourceNonExistence(ctx, client, gvk, "clusterroles", key)
}
