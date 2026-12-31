package resources

import (
	"testing"

	"github.com/stackrox/rox/generated/internalapi/central"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stretchr/testify/assert"
)

func TestPodStoreRemoveResource(t *testing.T) {
	const (
		namespace    = "prod"
		deploymentID = "0c3bd0a4-1b1e-4c8c-9a5e-2f9d5f4f2f10"
	)

	newPod := func(id, name string) *storage.Pod {
		return &storage.Pod{
			Id:           id,
			Name:         name,
			DeploymentId: deploymentID,
			Namespace:    namespace,
		}
	}

	t.Run("clears the name mapping of the removed pod", func(t *testing.T) {
		store := NewPodStore()
		pod := newPod("pod-id-1", "web-6d4f79c9d8-abcde")

		store.ProcessEvent(central.ResourceAction_CREATE_RESOURCE, pod)
		assert.Equal(t, deploymentID, store.GetDeploymentID(namespace, pod.GetName()))

		store.ProcessEvent(central.ResourceAction_REMOVE_RESOURCE, pod)
		assert.Empty(t, store.GetDeploymentID(namespace, pod.GetName()))
	})

	t.Run("keeps the name mapping of the remaining pods", func(t *testing.T) {
		store := NewPodStore()
		removed := newPod("pod-id-1", "web-6d4f79c9d8-abcde")
		kept := newPod("pod-id-2", "web-6d4f79c9d8-fghij")

		store.ProcessEvent(central.ResourceAction_CREATE_RESOURCE, removed)
		store.ProcessEvent(central.ResourceAction_CREATE_RESOURCE, kept)
		store.ProcessEvent(central.ResourceAction_REMOVE_RESOURCE, removed)

		assert.Empty(t, store.GetDeploymentID(namespace, removed.GetName()))
		assert.Equal(t, deploymentID, store.GetDeploymentID(namespace, kept.GetName()))
	})

	t.Run("leaves nothing for OnDeploymentDelete to reclaim", func(t *testing.T) {
		store := NewPodStore()
		pod := newPod("pod-id-1", "web-6d4f79c9d8-abcde")

		store.ProcessEvent(central.ResourceAction_CREATE_RESOURCE, pod)
		store.ProcessEvent(central.ResourceAction_REMOVE_RESOURCE, pod)
		store.OnDeploymentDelete(namespace, deploymentID)

		assert.Empty(t, store.GetDeploymentID(namespace, pod.GetName()))
	})
}
