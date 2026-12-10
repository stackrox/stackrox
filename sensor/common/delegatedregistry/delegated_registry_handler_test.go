package delegatedregistry

import (
	"testing"

	"github.com/stackrox/rox/generated/internalapi/central"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/sensor/common/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHandlerReprocessesAfterEffectiveConfigChange asserts that an effective delegated
// registry config change triggers the deployment reprocessing callback (so published
// IsClusterLocal metadata converges), while an identical config re-delivery does not.
// The config is applied before the callback, on the same goroutine, so the resolver
// observes the new config.
func TestHandlerReprocessesAfterEffectiveConfigChange(t *testing.T) {
	regStore := registry.NewRegistryStore(nil)
	quayImg := &storage.ImageName{
		Registry: "quay.io",
		Remote:   "test-ns/nginx",
		Tag:      "1.18.0",
		FullName: "quay.io/test-ns/nginx:1.18.0",
	}

	// The callback's own view of the store proves the config is applied before the
	// reprocessing pass is requested.
	var reprocessCalls int
	var localityWhenReprocessed []bool
	h := NewHandler(clusterIDPeekerStub{}, regStore, nil, func() {
		reprocessCalls++
		localityWhenReprocessed = append(localityWhenReprocessed, regStore.IsLocal(quayImg))
	})
	d := h.(*delegatedRegistryImpl)

	none := &central.DelegatedRegistryConfig{EnabledFor: central.DelegatedRegistryConfig_NONE}
	require.NoError(t, d.processUpdatedDelegatedRegistryConfig(none))
	assert.Equal(t, 1, reprocessCalls, "the first delivered config must trigger deployment reprocessing")
	require.Len(t, localityWhenReprocessed, 1)
	assert.False(t, localityWhenReprocessed[0])

	// Re-delivering the same config (e.g. the initial sync on sensor reconnect) must not
	// re-resolve every deployment again.
	require.NoError(t, d.processUpdatedDelegatedRegistryConfig(none))
	assert.Equal(t, 1, reprocessCalls, "an identical config must not trigger reprocessing")

	all := &central.DelegatedRegistryConfig{EnabledFor: central.DelegatedRegistryConfig_ALL}
	require.NoError(t, d.processUpdatedDelegatedRegistryConfig(all))
	assert.Equal(t, 2, reprocessCalls, "a changed config must trigger reprocessing")
	require.Len(t, localityWhenReprocessed, 2)
	assert.True(t, localityWhenReprocessed[1], "the new config must be visible when the pass is requested")
}

type clusterIDPeekerStub struct{}

func (clusterIDPeekerStub) GetNoWait() string { return "test-cluster" }
