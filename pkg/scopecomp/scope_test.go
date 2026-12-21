package scopecomp

import (
	"context"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/scopecomp/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestWithinScope(t *testing.T) {
	subtests := []struct {
		name            string
		scope           *storage.Scope
		deployment      *storage.Deployment
		clusterLabels   map[string]string
		namespaceLabels map[string]string
		result          bool
	}{
		{
			name:       "empty scope",
			scope:      &storage.Scope{},
			deployment: &storage.Deployment{},
			result:     true,
		},
		{
			name: "matching cluster",
			scope: &storage.Scope{
				Cluster: "cluster",
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
			},
			result: true,
		},
		{
			name: "not matching cluster",
			scope: &storage.Scope{
				Cluster: "cluster1",
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
			},
			result: false,
		},
		{
			name: "matching namespace",
			scope: &storage.Scope{
				Namespace: "namespace",
			},
			deployment: &storage.Deployment{
				Namespace: "namespace",
			},
			result: true,
		},
		{
			name: "not matching namespace",
			scope: &storage.Scope{
				Namespace: "namespace1",
			},
			deployment: &storage.Deployment{
				Namespace: "namespace",
			},
			result: false,
		},
		{
			name: "matching cluster with no namespace scope",
			scope: &storage.Scope{
				Cluster: "cluster",
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
				Namespace: "namespace",
			},
			result: true,
		},
		{
			name: "matching label",
			scope: &storage.Scope{
				Label: &storage.Scope_Label{
					Key:   "key",
					Value: "value",
				},
			},
			deployment: &storage.Deployment{
				Labels: map[string]string{
					"key":  "value",
					"key2": "value2",
				},
			},
			result: true,
		},
		{
			name: "not matching label value",
			scope: &storage.Scope{
				Label: &storage.Scope_Label{
					Key:   "key",
					Value: "value",
				},
			},
			deployment: &storage.Deployment{
				Labels: map[string]string{
					"key":  "value1",
					"key2": "value2",
				},
			},
			result: false,
		},
		{
			name: "not matching key value",
			scope: &storage.Scope{
				Label: &storage.Scope_Label{
					Key:   "key",
					Value: "value",
				},
			},
			deployment: &storage.Deployment{
				Labels: map[string]string{
					"key":  "value1",
					"key2": "value2",
				},
			},
			result: false,
		},
		{
			name: "match all",
			scope: &storage.Scope{
				Cluster:   "cluster",
				Namespace: "namespace",
				Label: &storage.Scope_Label{
					Key:   "key",
					Value: "value",
				},
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
				Namespace: "namespace",
				Labels: map[string]string{
					"key":  "value",
					"key2": "value2",
				},
			},
			result: true,
		},
		{
			name: "scope with cluster_label",
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
			},
			clusterLabels: map[string]string{"env": "prod"},
			result:        true,
		},
		{
			name: "scope with namespace_label",
			scope: &storage.Scope{
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			deployment: &storage.Deployment{
				Namespace: "default",
			},
			namespaceLabels: map[string]string{"team": "backend"},
			result:          true,
		},
		{
			name: "scope with cluster_label and namespace_label",
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
				Namespace: "default",
			},
			clusterLabels:   map[string]string{"env": "prod"},
			namespaceLabels: map[string]string{"team": "backend"},
			result:          true,
		},
		{
			name: "cluster_label mismatch fails",
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
			},
			clusterLabels: map[string]string{"env": "dev"},
			result:        false,
		},
		{
			name: "namespace_label mismatch fails",
			scope: &storage.Scope{
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			deployment: &storage.Deployment{
				Namespace: "default",
			},
			namespaceLabels: map[string]string{"team": "frontend"},
			result:          false,
		},
		// Test cases for nil provider handling
		{
			name: "nil providers with no label matchers should pass",
			scope: &storage.Scope{
				Cluster:   "cluster",
				Namespace: "namespace",
			},
			deployment: &storage.Deployment{
				ClusterId: "cluster",
				Namespace: "namespace",
			},
			clusterLabels:   nil,
			namespaceLabels: nil,
			result:          true,
		},
	}
	for _, test := range subtests {
		// Create gomock controller and mock providers
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		var clusterProvider ClusterLabelProvider
		var namespaceProvider NamespaceLabelProvider
		if test.clusterLabels != nil {
			mockCluster := mocks.NewMockClusterLabelProvider(ctrl)
			mockCluster.EXPECT().
				GetClusterLabels(gomock.Any(), gomock.Eq(test.deployment.GetClusterId())).
				Return(test.clusterLabels, nil).
				AnyTimes()
			clusterProvider = mockCluster
		}
		if test.namespaceLabels != nil {
			mockNamespace := mocks.NewMockNamespaceLabelProvider(ctrl)
			mockNamespace.EXPECT().
				GetNamespaceLabels(gomock.Any(), gomock.Eq(test.deployment.GetClusterId()), gomock.Eq(test.deployment.GetNamespace())).
				Return(test.namespaceLabels, nil).
				AnyTimes()
			namespaceProvider = mockNamespace
		}

		cs, err := CompileScope(test.scope, clusterProvider, namespaceProvider)
		require.NoError(t, err)
		assert.Equalf(t, test.result, cs.MatchesDeployment(context.Background(), test.deployment), "Failed test '%s'", test.name)
	}
}

func TestMatchesAuditEventWithLabels(t *testing.T) {
	subtests := map[string]struct {
		scope           *storage.Scope
		auditEvent      *storage.KubernetesEvent
		clusterLabels   map[string]string
		namespaceLabels map[string]string
		result          bool
	}{
		"cluster label match": {
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "default",
				},
			},
			clusterLabels: map[string]string{"env": "prod"},
			result:        true,
		},
		"cluster label mismatch": {
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "default",
				},
			},
			clusterLabels: map[string]string{"env": "dev"},
			result:        false,
		},
		"namespace label match": {
			scope: &storage.Scope{
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "test-backend",
				},
			},
			namespaceLabels: map[string]string{"team": "backend"},
			result:          true,
		},
		"namespace label mismatch": {
			scope: &storage.Scope{
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "test-frontend",
				},
			},
			namespaceLabels: map[string]string{"team": "frontend"},
			result:          false,
		},
		"combined cluster and namespace label match": {
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "test-backend",
				},
			},
			clusterLabels:   map[string]string{"env": "prod"},
			namespaceLabels: map[string]string{"team": "backend"},
			result:          true,
		},
		"cluster matches but namespace does not": {
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "test-frontend",
				},
			},
			clusterLabels:   map[string]string{"env": "prod"},
			namespaceLabels: map[string]string{"team": "frontend"},
			result:          false,
		},
		"no label scope matches any audit event": {
			scope: &storage.Scope{
				Cluster:   "cluster1",
				Namespace: "default",
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "default",
				},
			},
			result: true,
		},
		"cluster-scoped resource with namespace_label scope still fires": {
			scope: &storage.Scope{
				NamespaceLabel: &storage.Scope_Label{
					Key:   "team",
					Value: "backend",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "",
				},
			},
			result: true,
		},
		"cluster-scoped resource with namespace scope still fires": {
			scope: &storage.Scope{
				Namespace: "some-namespace",
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "",
				},
			},
			result: true,
		},
		"cluster-scoped resource with cluster_label scope respects labels": {
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "",
				},
			},
			clusterLabels: map[string]string{"env": "prod"},
			result:        true,
		},
		"cluster-scoped resource with cluster_label mismatch does not fire": {
			scope: &storage.Scope{
				ClusterLabel: &storage.Scope_Label{
					Key:   "env",
					Value: "prod",
				},
			},
			auditEvent: &storage.KubernetesEvent{
				Object: &storage.KubernetesEvent_Object{
					ClusterId: "cluster1",
					Namespace: "",
				},
			},
			clusterLabels: map[string]string{"env": "dev"},
			result:        false,
		},
	}
	for name, test := range subtests {
		t.Run(name, func(_ *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			var clusterProvider ClusterLabelProvider
			var namespaceProvider NamespaceLabelProvider
			if test.clusterLabels != nil {
				mockCluster := mocks.NewMockClusterLabelProvider(ctrl)
				mockCluster.EXPECT().
					GetClusterLabels(gomock.Any(), gomock.Eq(test.auditEvent.GetObject().GetClusterId())).
					Return(test.clusterLabels, nil).
					AnyTimes()
				clusterProvider = mockCluster
			}
			if test.namespaceLabels != nil {
				mockNamespace := mocks.NewMockNamespaceLabelProvider(ctrl)
				mockNamespace.EXPECT().
					GetNamespaceLabels(gomock.Any(), gomock.Eq(test.auditEvent.GetObject().GetClusterId()), gomock.Eq(test.auditEvent.GetObject().GetNamespace())).
					Return(test.namespaceLabels, nil).
					AnyTimes()
				namespaceProvider = mockNamespace
			}

			cs, err := CompileScope(test.scope, clusterProvider, namespaceProvider)
			require.NoError(t, err)
			assert.Equalf(t, test.result, cs.MatchesAuditEvent(context.Background(), test.auditEvent), "Failed test '%s'", name)
		})
	}
}
