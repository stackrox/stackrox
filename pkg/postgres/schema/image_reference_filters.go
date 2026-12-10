package schema

import "github.com/stackrox/rox/pkg/search"

func init() {
	ImagesV2Schema.AddUnreferencedFilter(search.InactiveImage, DeploymentsContainersTableName)
	ImagesSchema.AddUnreferencedFilter(search.InactiveImage, DeploymentsContainersTableName)
}
