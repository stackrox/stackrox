package effectiveaccessscope

import (
	"slices"
	"testing"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func namespaceInventoryScope(known, included []string) *ScopeTree {
	group := MatchedNamespaceGroup{ClusterName: "cluster", Complete: true}
	for _, name := range known {
		namespace := MatchedNamespace{ID: name + "-id", Name: name}
		if slices.Contains(included, name) {
			group.Namespaces = append(group.Namespaces, namespace)
		} else {
			group.ExcludedNamespaces = append(group.ExcludedNamespaces, namespace)
		}
	}
	return FromMatchingScopes([]Cluster{&storage.Cluster{Id: "cluster-id", Name: "cluster"}}, nil, []MatchedNamespaceGroup{group})
}

func TestNamespaceExclusionMap(t *testing.T) {
	known := []string{"namespace1", "namespace2", "namespace3", "namespace4"}
	tree := namespaceInventoryScope(known, []string{"namespace1", "namespace2", "namespace4"})
	cluster := tree.GetClusterByID("cluster-id")
	require.NotNil(t, cluster)
	require.Equal(t, Partial, cluster.State)
	require.Equal(t, Included, cluster.namespaceDefault)
	require.Len(t, cluster.Namespaces, 1)
	assert.Equal(t, Excluded, cluster.Namespaces["namespace3"].State)
	assert.True(t, cluster.NamespaceAllowed("namespace1"))
	assert.False(t, cluster.NamespaceAllowed("namespace3"))
	assert.False(t, cluster.NamespaceAllowed("unknown"))
	assert.Nil(t, cluster.GetNamespaceByName("unknown"))
	assert.Equal(t, "namespace1-id", cluster.GetNamespaceByName("namespace1").Attributes.ID)
	assert.Equal(t, ScopeTreeCompacted{"cluster": {"namespace1", "namespace2", "namespace4"}}, tree.Compactify())
	response, err := ToEffectiveAccessScope(tree)
	require.NoError(t, err)
	expectedEffectiveScope := &storage.EffectiveAccessScope{
		Clusters: []*storage.EffectiveAccessScope_Cluster{{
			Id:    "cluster-id",
			State: storage.EffectiveAccessScope_PARTIAL,
			Namespaces: []*storage.EffectiveAccessScope_Namespace{
				{Id: "namespace1-id", State: storage.EffectiveAccessScope_INCLUDED},
				{Id: "namespace2-id", State: storage.EffectiveAccessScope_INCLUDED},
				{Id: "namespace4-id", State: storage.EffectiveAccessScope_INCLUDED},
			},
		}},
	}
	protoassert.Equal(t, expectedEffectiveScope, response)

	all := namespaceInventoryScope(known, known)
	assert.Equal(t, Partial, all.State)
	assert.Equal(t, Partial, all.GetClusterByID("cluster-id").State)
	assert.Empty(t, all.GetClusterByID("cluster-id").Namespaces)
	assert.True(t, all.GetClusterByID("cluster-id").HasNamespaceAccess())
	assert.False(t, all.GetClusterByID("cluster-id").NamespaceAllowed("unknown"))

	assert.Equal(t, Excluded, namespaceInventoryScope(known, nil).State)
}

func TestNamespaceExclusionMerge(t *testing.T) {
	known := []string{"namespace1", "namespace2", "namespace3", "namespace4"}
	except3 := func() *ScopeTree {
		return namespaceInventoryScope(known, []string{"namespace1", "namespace2", "namespace4"})
	}
	except4 := func() *ScopeTree {
		return namespaceInventoryScope(known, []string{"namespace1", "namespace2", "namespace3"})
	}
	namedOnly3 := func() *ScopeTree {
		return FromMatchingScopes([]Cluster{&storage.Cluster{Id: "cluster-id", Name: "cluster"}}, nil,
			[]MatchedNamespaceGroup{{ClusterName: "cluster", Namespaces: []MatchedNamespace{{Name: "namespace3"}}}})
	}
	tests := map[string]struct {
		left, right func() *ScopeTree
		allowed     []string
	}{
		"same exclusion":                {except3, except3, []string{"namespace1", "namespace2", "namespace4"}},
		"different exclusions":          {except3, except4, known},
		"inclusion overrides exclusion": {except3, namedOnly3, known},
		"reverse order":                 {namedOnly3, except3, known},
		"different inventories": {
			func() *ScopeTree {
				return namespaceInventoryScope([]string{"a", "b", "c", "d"}, []string{"a", "b", "c"})
			},
			func() *ScopeTree {
				return namespaceInventoryScope([]string{"b", "c", "d", "e"}, []string{"b", "c", "e"})
			},
			[]string{"a", "b", "c", "e"},
		},
		"full cluster overrides": {except3, func() *ScopeTree {
			return FromMatchingScopes([]Cluster{&storage.Cluster{Id: "cluster-id", Name: "cluster"}}, []string{"cluster-id"}, nil)
		}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			left, right := test.left(), test.right()
			leftBefore, rightBefore := left.Compactify(), right.Compactify()
			merged := DenyAllEffectiveAccessScope()
			merged.Merge(left)
			merged.Merge(right)
			cluster := merged.GetClusterByID("cluster-id")
			require.NotNil(t, cluster)
			if test.allowed == nil {
				assert.Equal(t, Included, cluster.State)
				assert.True(t, cluster.NamespaceAllowed("unknown"))
			} else {
				assert.ElementsMatch(t, test.allowed, slices.Collect(cluster.AllowedNamespaceNames()))
				assert.False(t, cluster.NamespaceAllowed("unknown"))
			}
			// A merged tree owns its maps, including the inventory snapshot.
			if cluster.namespaceUniverse != nil {
				cluster.namespaceUniverse["mutated"] = "mutated-id"
			}
			for _, namespace := range cluster.Namespaces {
				namespace.State = Included
			}
			cluster.Namespaces = nil
			assert.Equal(t, leftBefore, left.Compactify())
			assert.Equal(t, rightBefore, right.Compactify())
		})
	}
}

func TestNamespaceMergePreservesEnrichedAttributes(t *testing.T) {
	known := []string{"namespace1", "namespace2", "namespace3", "namespace4"}
	exclusion := func() *ScopeTree {
		return namespaceInventoryScope(known, []string{"namespace1", "namespace2", "namespace4"})
	}
	detailed := func(t *testing.T, allowed string) *ScopeTree {
		t.Helper()
		tree, err := ComputeEffectiveAccessScope(&storage.SimpleAccessScope_Rules{
			IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{{ClusterId: "cluster-id", NamespaceName: allowed}},
		}, []Cluster{&storage.Cluster{Id: "cluster-id", Name: "cluster"}}, []Namespace{
			&storage.NamespaceMetadata{
				Id:          "namespace1-id",
				Name:        "namespace1",
				ClusterName: "cluster",
				ClusterId:   "cluster-id",
				Labels:      map[string]string{"team": "payments"},
			},
			&storage.NamespaceMetadata{Id: "namespace2-id", Name: "namespace2", ClusterName: "cluster", ClusterId: "cluster-id"},
		}, v1.ComputeEffectiveAccessScopeRequest_HIGH)
		require.NoError(t, err)
		return tree
	}
	enriched := treeNodeAttributes{ID: "namespace1-id", Name: "namespace1", Labels: map[string]string{"team": "payments"}}
	tests := map[string]struct {
		trees    func(*testing.T) (*ScopeTree, *ScopeTree)
		expected treeNodeAttributes
	}{
		"detailed inclusion before implicit grant": {
			trees:    func(t *testing.T) (*ScopeTree, *ScopeTree) { return detailed(t, "namespace1"), exclusion() },
			expected: enriched,
		},
		"detailed inclusion after implicit grant": {
			trees:    func(t *testing.T) (*ScopeTree, *ScopeTree) { return exclusion(), detailed(t, "namespace1") },
			expected: enriched,
		},
		"excluded node cannot supply grant metadata": {
			trees:    func(t *testing.T) (*ScopeTree, *ScopeTree) { return detailed(t, "namespace2"), exclusion() },
			expected: treeNodeAttributes{ID: "namespace1-id"},
		},
		"right enriched snapshot replaces left snapshot": {
			trees: func(t *testing.T) (*ScopeTree, *ScopeTree) {
				left := exclusion()
				left.Merge(detailed(t, "namespace1"))
				right := detailed(t, "namespace1")
				right.GetClusterByID("cluster-id").Namespaces["namespace1"].Attributes.Labels = map[string]string{"env": "production"}
				return left, right
			},
			expected: treeNodeAttributes{ID: "namespace1-id", Name: "namespace1", Labels: map[string]string{"env": "production"}},
		},
		"recreated namespace cannot reuse old metadata": {
			trees: func(t *testing.T) (*ScopeTree, *ScopeTree) {
				right := exclusion()
				right.GetClusterByID("cluster-id").namespaceUniverse["namespace1"] = "recreated-id"
				return detailed(t, "namespace1"), right
			},
			expected: treeNodeAttributes{ID: "recreated-id"},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			left, right := test.trees(t)
			left.Merge(right)
			cluster := left.GetClusterByID("cluster-id")
			require.NotNil(t, cluster)
			require.True(t, cluster.NamespaceAllowed("namespace1"))
			namespace := cluster.GetNamespaceByName("namespace1")
			require.NotNil(t, namespace)
			assert.Equal(t, Included, namespace.State)
			assert.Equal(t, test.expected, namespace.Attributes)
		})
	}
}

func TestNamespaceMergeAllSubsets(t *testing.T) {
	leftKnown, rightKnown := []string{"a", "b", "c"}, []string{"b", "c", "d"}
	// Bit i selects namespace i from its inventory. Enumerate every subset on
	// each side (eight each, 64 pairs) and check that merging grants their union.
	for leftMask := range 1 << len(leftKnown) {
		for rightMask := range 1 << len(rightKnown) {
			var left, right []string
			for i, name := range leftKnown {
				if leftMask&(1<<i) != 0 {
					left = append(left, name)
				}
			}
			for i, name := range rightKnown {
				if rightMask&(1<<i) != 0 {
					right = append(right, name)
				}
			}
			tree := namespaceInventoryScope(leftKnown, left)
			tree.Merge(namespaceInventoryScope(rightKnown, right))
			cluster := tree.GetClusterByID("cluster-id")
			for _, name := range []string{"a", "b", "c", "d", "unknown"} {
				allowed := cluster != nil && cluster.NamespaceAllowed(name)
				assert.Equal(t, slices.Contains(left, name) || slices.Contains(right, name), allowed,
					"left=%v right=%v name=%s", left, right, name)
			}
		}
	}
}

func TestNamespaceExclusionDuplicateNames(t *testing.T) {
	tree := FromMatchingScopes([]Cluster{&storage.Cluster{Id: "cluster-id", Name: "cluster"}}, nil, []MatchedNamespaceGroup{{
		ClusterName: "cluster", Complete: true,
		Namespaces: []MatchedNamespace{
			{ID: "2", Name: "duplicate"},
			{ID: "1", Name: "duplicate"},
			{ID: "3", Name: "other"},
		},
		ExcludedNamespaces: []MatchedNamespace{{ID: "0", Name: "duplicate"}, {ID: "4", Name: "excluded"}},
	}})
	cluster := tree.GetClusterByID("cluster-id")
	require.Equal(t, Included, cluster.namespaceDefault)
	assert.True(t, cluster.NamespaceAllowed("duplicate"))
	assert.Equal(t, "1", cluster.GetNamespaceByName("duplicate").Attributes.ID)
	assert.False(t, cluster.NamespaceAllowed("excluded"))
}
