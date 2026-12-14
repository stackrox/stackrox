package resources

import (
	"testing"

	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

type centralResource = Resource[*platform.Central]
type centralResourceContext = ResourceContext[*platform.Central]

func testRole(c *centralResourceContext) (ctrlClient.Object, error) {
	return &rbacv1.Role{ObjectMeta: c.ObjectMeta(nil, nil)}, nil
}

func TestRender(t *testing.T) {
	rc := newTestResourceContext(nil, "").RenderContext
	components := []Component[*platform.Central]{
		{
			Name: "central",
			Resources: []centralResource{
				{Kind: "role", Name: "my-role", Build: testRole},
				{Kind: "serviceaccount", Name: "skipped", Build: func(c *centralResourceContext) (ctrlClient.Object, error) {
					var sa *corev1.ServiceAccount // typed nil: not rendered
					return sa, nil
				}},
			},
		},
		{
			Name: "",
			Resources: []centralResource{
				{Kind: "serviceaccount", Name: "my-sa", Build: func(c *centralResourceContext) (ctrlClient.Object, error) {
					return &corev1.ServiceAccount{ObjectMeta: c.ObjectMeta(nil, nil)}, nil
				}},
			},
		},
	}

	objs, err := Render(rc, components)
	require.NoError(t, err)
	require.Len(t, objs, 2)

	role := objs[0]
	assert.Equal(t, "rbac.authorization.k8s.io/v1", role.GetObjectKind().GroupVersionKind().GroupVersion().String())
	assert.Equal(t, "Role", role.GetObjectKind().GroupVersionKind().Kind)
	assert.Equal(t, "my-role", role.GetName())
	assert.Equal(t, "central", role.GetLabels()["app.kubernetes.io/component"])

	sa := objs[1]
	assert.Equal(t, "ServiceAccount", sa.GetObjectKind().GroupVersionKind().Kind)
	assert.NotContains(t, sa.GetLabels(), "app.kubernetes.io/component")
}

func TestRenderVerifiesDeclaration(t *testing.T) {
	rc := newTestResourceContext(nil, "").RenderContext
	cases := map[string]centralResource{
		"wrong kind": {Kind: "rolebinding", Name: "my-role", Build: testRole},
		"wrong name": {Kind: "role", Name: "other-role", Build: func(c *centralResourceContext) (ctrlClient.Object, error) {
			obj, _ := testRole(c)
			obj.SetName("my-role")
			return obj, nil
		}},
		"build error": {Kind: "role", Name: "my-role", Build: func(*centralResourceContext) (ctrlClient.Object, error) {
			return nil, assert.AnError
		}},
	}
	for name, res := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Render(rc, []Component[*platform.Central]{{Name: "central", Resources: []centralResource{res}}})
			assert.Error(t, err)
		})
	}
}
