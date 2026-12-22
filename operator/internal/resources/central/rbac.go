package central

import (
	rbacv1 "k8s.io/api/rbac/v1"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// centralServiceAccountSubjects returns the subjects referring to Central's service account.
func centralServiceAccountSubjects(c *ResourceContext) []rbacv1.Subject {
	return []rbacv1.Subject{{
		Kind:      rbacv1.ServiceAccountKind,
		Name:      "central",
		Namespace: c.Namespace(),
	}}
}

// roleBindingForCentral returns a RoleBinding granting the Role with the same name to Central's service account.
func roleBindingForCentral(c *ResourceContext) (ctrlClient.Object, error) {
	return &rbacv1.RoleBinding{
		ObjectMeta: c.ObjectMeta(nil, nil),
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     c.Name,
		},
		Subjects: centralServiceAccountSubjects(c),
	}, nil
}

// diagnosticsRole allows Central to collect diagnostic information about its own namespace.
var diagnosticsRole = Resource{
	Kind: "role",
	Name: "stackrox-central-diagnostics",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		return &rbacv1.Role{
			ObjectMeta: c.ObjectMeta(nil, nil),
			Rules: []rbacv1.PolicyRule{{
				APIGroups: []string{"*"},
				Resources: []string{
					"deployments",
					"daemonsets",
					"replicasets",
					"configmaps",
					"services",
					"pods",
					"pods/log",
					"events",
					"namespaces",
				},
				Verbs: []string{"get", "list"},
			}},
		}, nil
	},
}

var diagnosticsRoleBinding = Resource{
	Kind:  "rolebinding",
	Name:  "stackrox-central-diagnostics",
	Build: roleBindingForCentral,
}

// cloudCredentialsRole allows Central to read the GCP cloud credentials used for short-term token (STS) auth.
var cloudCredentialsRole = Resource{
	Kind: "role",
	Name: "central-sts-config-reader",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		return &rbacv1.Role{
			ObjectMeta: c.ObjectMeta(nil, nil),
			Rules: []rbacv1.PolicyRule{{
				APIGroups:     []string{""},
				Resources:     []string{"secrets"},
				ResourceNames: []string{"gcp-cloud-credentials"},
				Verbs:         []string{"get", "list", "watch"},
			}},
		}, nil
	},
}

var cloudCredentialsRoleBinding = Resource{
	Kind:  "rolebinding",
	Name:  "central-sts-config-reader",
	Build: roleBindingForCentral,
}

var configControllerRole = Resource{
	Kind: "role",
	Name: "config-controller-manager-role",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		if !configAsCodeEnabled(c.CR) {
			return nil, nil
		}
		return &rbacv1.Role{
			ObjectMeta: c.ObjectMeta(nil, nil),
			Rules: []rbacv1.PolicyRule{{
				APIGroups: []string{"config.stackrox.io"},
				Resources: []string{"securitypolicies", "securitypolicies/status"},
				Verbs:     []string{"create", "delete", "get", "list", "patch", "update", "watch"},
			}},
		}, nil
	},
}

var configControllerRoleBinding = Resource{
	Kind: "rolebinding",
	Name: "config-controller-manager-rolebinding",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		if !configAsCodeEnabled(c.CR) {
			return nil, nil
		}
		return &rbacv1.RoleBinding{
			ObjectMeta: c.ObjectMeta(nil, nil),
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "Role",
				Name:     "config-controller-manager-role",
			},
			Subjects: []rbacv1.Subject{{
				Kind:      rbacv1.ServiceAccountKind,
				Name:      "config-controller",
				Namespace: c.Namespace(),
			}},
		}, nil
	},
}
