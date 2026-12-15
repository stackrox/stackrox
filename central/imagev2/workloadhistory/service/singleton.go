package service

import (
	"github.com/stackrox/rox/central/globaldb"
	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	imageV2Views "github.com/stackrox/rox/central/imagev2/views"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	once sync.Once

	svc Service
)

func initialize() {
	svc = New(imageV2DS.Singleton(), workloadhistory.Singleton(), imageV2Views.NewImageIdentityView(globaldb.GetPostgres()))
}

// Singleton provides the image workload history service.
func Singleton() Service {
	once.Do(initialize)
	return svc
}
