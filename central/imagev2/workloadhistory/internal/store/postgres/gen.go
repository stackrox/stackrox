package postgres

//go:generate pg-table-bindings-wrapper --type=storage.ImageWorkloadHistory --table=image_workload_histories --search-category IMAGE_WORKLOAD_HISTORY --default-sort search.HistoryRemovedAt.String() --reverse-default-sort --no-serialized --references=images_v2:storage.ImageV2
