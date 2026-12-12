package postgres

//go:generate pg-table-bindings-wrapper --type=storage.ImageDeploymentHistory --table=image_deployment_histories --search-category IMAGE_DEPLOYMENT_HISTORY --default-sort search.HistoryRemovedAt.String() --reverse-default-sort --no-serialized --references=images_v2:storage.ImageV2
