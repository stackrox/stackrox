package testutils

import (
	"context"
	"reflect"
	"testing"

	configv1 "github.com/openshift/api/config/v1"
	consolev1 "github.com/openshift/api/console/v1"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// NewFakeClientBuilder returns a new fake client builder with registered custom resources,
// simulating a non-OpenShift cluster.
func NewFakeClientBuilder(t *testing.T, objects ...ctrlClient.Object) *fake.ClientBuilder {
	return NewFakeClientBuilderWithClusterListError(t, noMatchError("config.openshift.io", "APIServer"), noMatchError("console.openshift.io", "ConsolePlugin"), objects...)
}

// NewFakeClientBuilderWithConsolePluginListError returns a fake client builder with configurable error
// when listing ConsolePlugins.
// Pass nil to simulate ConsolePlugin API being available.
// Pass a NoKindMatchError to simulate the API not being present (non-OpenShift).
// Pass other errors to simulate API failures (e.g., RBAC errors).
func NewFakeClientBuilderWithConsolePluginListError(t *testing.T, consolePluginListError error, objects ...ctrlClient.Object) *fake.ClientBuilder {
	return NewFakeClientBuilderWithClusterListError(t, noMatchError("config.openshift.io", "APIServer"), consolePluginListError, objects...)
}

// NewFakeClientBuilderWithClusterListError returns a fake client builder with configurable
// errors when listing config.openshift.io/v1 APIServer and console.openshift.io/v1
// ConsolePlugin resources, which the secured cluster translation probes for OpenShift
// detection. Pass nil for the APIServer error to simulate an OpenShift cluster (its
// config.openshift.io API group is served); pass a NoKindMatchError to simulate a
// cluster without it; pass other errors to simulate API failures. The console plugin
// error follows NewFakeClientBuilderWithConsolePluginListError.
func NewFakeClientBuilderWithClusterListError(t *testing.T, apiserverListError error, consolePluginListError error, objects ...ctrlClient.Object) *fake.ClientBuilder {
	testutils.MustBeInTest(t)
	scheme := runtime.NewScheme()
	require.NoError(t, platform.AddToScheme(scheme))
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, consolev1.Install(scheme))
	// A simulated OpenShift cluster serves the config.openshift.io API group, so
	// its types must be registered for the probe list to succeed.
	if apiserverListError == nil {
		require.NoError(t, configv1.Install(scheme))
	}

	builder := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...)

	if apiserverListError == nil && consolePluginListError == nil {
		return builder
	}
	listErrors := map[ctrlClient.ObjectList]error{}
	if apiserverListError != nil {
		listErrors[&configv1.APIServerList{}] = apiserverListError
	}
	if consolePluginListError != nil {
		listErrors[&consolev1.ConsolePluginList{}] = consolePluginListError
	}
	// WithInterceptorFuncs replaces previously set funcs, so both probes share one interceptor.
	return builder.WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, client ctrlClient.WithWatch, list ctrlClient.ObjectList, opts ...ctrlClient.ListOption) error {
			for listType, listErr := range listErrors {
				if reflect.TypeOf(list) == reflect.TypeOf(listType) {
					return listErr
				}
			}
			return client.List(ctx, list, opts...)
		},
	})
}

func noMatchError(group, kind string) error {
	return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: group, Kind: kind}}
}
