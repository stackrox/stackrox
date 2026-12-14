package datastore

import (
	"time"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/uuid"
)

func imageIDsFromDeployment(deployment *storage.Deployment) []string {
	ids := set.NewStringSet()
	for _, container := range deployment.GetContainers() {
		if imageID := container.GetImage().GetIdV2(); imageID != "" {
			ids.Add(imageID)
		}
	}
	return ids.AsSlice()
}

func removedImageIDs(oldDeployment, newDeployment *storage.Deployment) []string {
	oldIDs := set.NewStringSet(imageIDsFromDeployment(oldDeployment)...)
	newIDs := set.NewStringSet(imageIDsFromDeployment(newDeployment)...)
	return oldIDs.Difference(newIDs).AsSlice()
}

func buildHistoryEntries(deployment *storage.Deployment, imageIDs []string, removedAt time.Time) []*storage.ImageDeploymentHistory {
	entries := make([]*storage.ImageDeploymentHistory, 0, len(imageIDs))
	for _, imageID := range imageIDs {
		entries = append(entries, &storage.ImageDeploymentHistory{
			Id:             uuid.NewV4().String(),
			ImageIdV2:      imageID,
			DeploymentName: deployment.GetName(),
			DeploymentId:   deployment.GetId(),
			DeploymentType: deployment.GetType(),
			Namespace:      deployment.GetNamespace(),
			NamespaceId:    deployment.GetNamespaceId(),
			Cluster:        deployment.GetClusterName(),
			ClusterId:      deployment.GetClusterId(),
			RemovedAt:      protocompat.ConvertTimeToTimestampOrNil(&removedAt),
		})
	}
	return entries
}
