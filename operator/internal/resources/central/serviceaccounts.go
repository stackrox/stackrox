package central

import (
	corev1 "k8s.io/api/core/v1"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// serviceAccount returns a ServiceAccount for the resource, using the chart's image pull secrets.
func serviceAccount(c *ResourceContext) *corev1.ServiceAccount {
	sa := &corev1.ServiceAccount{ObjectMeta: c.ObjectMeta(nil, nil)}
	for _, name := range c.Env.ImagePullSecrets {
		sa.ImagePullSecrets = append(sa.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
	}
	return sa
}

var centralDBServiceAccount = Resource{
	Kind: "serviceaccount",
	Name: "central-db",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		if centralDBExternal(c.CR) {
			return nil, nil
		}
		return serviceAccount(c), nil
	},
}

var configControllerServiceAccount = Resource{
	Kind: "serviceaccount",
	Name: "config-controller",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		if !configAsCodeEnabled(c.CR) {
			return nil, nil
		}
		return serviceAccount(c), nil
	},
}
