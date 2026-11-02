package common

import (
	"context"
	"testing"

	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	apiErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/scale/scheme"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type testCaseResourceNonExistence struct {
	name                  string
	existingObjects       []ctrlClient.Object
	gvk                   schema.GroupVersionKind
	resource              string
	resourceName          string
	resourceNamespace     string
	expectedAlreadyExists bool
}

const (
	someNamespace = "some-namespace"
	someName      = "some-name"
	otherName     = "other-name"
)

func TestVerifyResourceNonExistence(t *testing.T) {
	testCases := []testCaseResourceNonExistence{
		{
			name:              "central-check-plain",
			gvk:               platform.CentralGVK,
			resource:          "centrals",
			resourceName:      someName,
			resourceNamespace: someNamespace,
		},
		{
			name:              "central-check-conflicting",
			gvk:               platform.CentralGVK,
			resource:          "centrals",
			resourceName:      someName,
			resourceNamespace: someNamespace,
			existingObjects: []ctrlClient.Object{&platform.Central{
				ObjectMeta: metav1.ObjectMeta{
					Name:      someName,
					Namespace: someNamespace,
				},
			}},
			expectedAlreadyExists: true,
		},
		{
			name:              "central-check-other-name",
			gvk:               platform.CentralGVK,
			resource:          "centrals",
			resourceName:      someName,
			resourceNamespace: someNamespace,
			existingObjects: []ctrlClient.Object{&platform.Central{
				ObjectMeta: metav1.ObjectMeta{
					Name:      otherName,
					Namespace: someNamespace,
				},
			}},
		},
		{
			name:              "central-check-other-kind",
			gvk:               platform.CentralGVK,
			resource:          "centrals",
			resourceName:      someName,
			resourceNamespace: someNamespace,
			existingObjects: []ctrlClient.Object{&platform.SecuredCluster{
				ObjectMeta: metav1.ObjectMeta{
					Name:      someName,
					Namespace: someNamespace,
				},
			}},
		},
		{
			name:         "cluster-role-exists",
			gvk:          schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"},
			resource:     "clusterroles",
			resourceName: someName,
			existingObjects: []ctrlClient.Object{&rbacv1.ClusterRole{
				ObjectMeta: metav1.ObjectMeta{
					Name: someName,
				},
			}},
			expectedAlreadyExists: true,
		},
		{
			name:         "cluster-role-other",
			gvk:          schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"},
			resource:     "clusterroles",
			resourceName: someName,
			existingObjects: []ctrlClient.Object{&rbacv1.ClusterRole{
				ObjectMeta: metav1.ObjectMeta{
					Name: otherName,
				},
			}},
		},
		{
			name:         "cluster-role-missing",
			gvk:          schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"},
			resource:     "clusterroles",
			resourceName: someName,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			executeTestCase(t, testCase)
		})
	}
}

func executeTestCase(t *testing.T, testCase testCaseResourceNonExistence) {
	ctx := context.Background()
	client := buildClientWithObjects(t, testCase.existingObjects)

	key := ctrlClient.ObjectKey{Namespace: testCase.resourceNamespace, Name: testCase.resourceName}
	err := VerifyResourceNonExistence(ctx, client, testCase.gvk, testCase.resource, key)
	if testCase.expectedAlreadyExists {
		assertIsAlreadyExistsError(t, err)
	} else {
		assert.NoError(t, err)
	}
}

func assertIsAlreadyExistsError(t *testing.T, err error) {
	assert.Condition(t, func() bool { return apiErrors.IsAlreadyExists(err) }, "expected AlreadyExists error, got: %v", err)
}

func buildClientWithObjects(t *testing.T, objects []ctrlClient.Object) ctrlClient.Client {
	sch := runtime.NewScheme()
	require.NoError(t, platform.AddToScheme(sch))
	require.NoError(t, scheme.AddToScheme(sch))
	require.NoError(t, rbacv1.AddToScheme(sch))
	return fake.NewClientBuilder().
		WithScheme(sch).
		WithObjects(objects...).
		Build()
}
