package central

import (
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

func appSelector(app string) metav1.LabelSelector {
	return metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}
}

var centralDBNetworkPolicy = Resource{
	Kind: "networkpolicy",
	Name: "central-db",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		if !networkPoliciesEnabled(c.CR) || centralDBExternal(c.CR) {
			return nil, nil
		}
		workerEnabled, err := centralWorkerEnabled(c.CR)
		if err != nil {
			return nil, err
		}
		peers := []networkingv1.NetworkPolicyPeer{{PodSelector: new(appSelector("central"))}}
		if workerEnabled {
			peers = append(peers, networkingv1.NetworkPolicyPeer{PodSelector: new(appSelector("central-worker"))})
		}
		return &networkingv1.NetworkPolicy{
			ObjectMeta: c.ObjectMeta(nil, nil),
			Spec: networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{
					From: peers,
					Ports: []networkingv1.NetworkPolicyPort{{
						Port:     new(intstr.FromInt32(5432)),
						Protocol: new(corev1.ProtocolTCP),
					}},
				}},
				PodSelector: appSelector("central-db"),
			},
		}, nil
	},
}

var configControllerNetworkPolicy = Resource{
	Kind: "networkpolicy",
	Name: "config-controller",
	Build: func(c *ResourceContext) (ctrlClient.Object, error) {
		// Note: like the template, this does not depend on whether config as code is enabled.
		if !networkPoliciesEnabled(c.CR) {
			return nil, nil
		}
		return &networkingv1.NetworkPolicy{
			ObjectMeta: c.ObjectMeta(nil, nil),
			Spec: networkingv1.NetworkPolicySpec{
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				PodSelector: appSelector("config-controller"),
			},
		}, nil
	},
}
