package metrics

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolverString(t *testing.T) {
	cases := map[Resolver]string{
		Cluster:            "Cluster",
		ClusterCVEs:        "ClusterCVEs",
		ComlianceControl:   "ComlianceControl",
		Compliance:         "Compliance",
		ContainerInstances: "ContainerInstances",
		CVEs:               "CVEs",
		Deployments:        "Deployments",
		Groups:             "Groups",
		ImageComponents:    "ImageComponents",
		ImageCVECore:       "ImageCVECore",
		ImageCVEs:          "ImageCVEs",
		Images:             "Images",
		K8sRoles:           "K8sRoles",
		Namespaces:         "Namespaces",
		NodeComponents:     "NodeComponents",
		NodeCVECore:        "NodeCVECore",
		NodeCVEs:           "NodeCVEs",
		Nodes:              "Nodes",
		Notifiers:          "Notifiers",
		PermissionSets:     "PermissionSets",
		PlatformCVECore:    "PlatformCVECore",
		Pods:               "Pods",
		Policies:           "Policies",
		Roles:              "Roles",
		Root:               "Root",
		Secrets:            "Secrets",
		ServiceAccounts:    "ServiceAccounts",
		Subjects:           "Subjects",
		Tokens:             "Tokens",
		Violations:         "Violations",
		// Out-of-range values must fall back to the generic representation.
		-1:                             "Resolver(-1)",
		Resolver(len(_Resolver_index)): fmt.Sprintf("Resolver(%d)", len(_Resolver_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
