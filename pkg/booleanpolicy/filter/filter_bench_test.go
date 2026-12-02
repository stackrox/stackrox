package filter

import (
	"fmt"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stretchr/testify/require"
)

func makeBenchImage(numComponents, vulnsPerComp, numLayers int) *storage.Image {
	components := make([]*storage.EmbeddedImageScanComponent, 0, numComponents)
	for i := range numComponents {
		vulns := make([]*storage.EmbeddedVulnerability, 0, vulnsPerComp)
		for j := range vulnsPerComp {
			vulns = append(vulns, &storage.EmbeddedVulnerability{
				Cve:      fmt.Sprintf("CVE-2025-%04d-%d", i, j),
				Cvss:     7.5,
				Summary:  "A realistic vulnerability summary string describing an issue in a system library",
				Link:     "https://access.redhat.com/security/cve/CVE-2025-0001",
				Severity: storage.VulnerabilitySeverity_IMPORTANT_VULNERABILITY_SEVERITY,
			})
		}
		components = append(components, &storage.EmbeddedImageScanComponent{
			Name:          fmt.Sprintf("component-%d", i),
			Version:       fmt.Sprintf("1.%d.0", i),
			HasLayerIndex: &storage.EmbeddedImageScanComponent_LayerIndex{LayerIndex: int32(i % numLayers)},
			Vulns:         vulns,
		})
	}
	layers := make([]*storage.ImageLayer, 0, numLayers)
	for i := range numLayers {
		layers = append(layers, &storage.ImageLayer{
			Instruction: "RUN",
			Value:       fmt.Sprintf("apt-get install -y pkg-%d", i),
		})
	}
	return &storage.Image{
		Id: "sha256:bench-image",
		Name: &storage.ImageName{
			Registry: "docker.io",
			Remote:   "library/nginx",
			Tag:      "1.25",
			FullName: "docker.io/library/nginx:1.25",
		},
		Metadata: &storage.ImageMetadata{
			V1: &storage.V1Metadata{Layers: layers},
		},
		Scan: &storage.ImageScan{Components: components},
		BaseImageInfo: []*storage.BaseImageInfo{
			{
				BaseImageId:        "sha256:base",
				SetMaxHistoryIndex: &storage.BaseImageInfo_MaxHistoryIndex{MaxHistoryIndex: int32(numLayers / 2)},
			},
		},
	}
}

func TestFiltersDoNotMutateInputs(t *testing.T) {
	img := makeBenchImage(20, 2, 10)
	origCompLen := len(img.GetScan().GetComponents())
	origLayerLen := len(img.GetMetadata().GetV1().GetLayers())

	filteredImg := filterSingleImageByLayer(img, storage.SkipImageLayers_SKIP_BASE)
	require.NotSame(t, img, filteredImg)
	require.Len(t, img.GetScan().GetComponents(), origCompLen, "caller Image.Scan.Components must not be mutated")
	require.Len(t, img.GetMetadata().GetV1().GetLayers(), origLayerLen, "caller Image.Metadata.V1.Layers must not be mutated")
	require.Less(t, len(filteredImg.GetScan().GetComponents()), origCompLen)
	require.Less(t, len(filteredImg.GetMetadata().GetV1().GetLayers()), origLayerLen)

	dep := &storage.Deployment{
		Id:   "deploy-1",
		Name: "app",
		Containers: []*storage.Container{
			{Name: "init", Type: storage.ContainerType_INIT},
			{Name: "main", Type: storage.ContainerType_REGULAR},
		},
	}
	f := newContainerTypeFilter([]storage.ContainerType{storage.ContainerType_INIT})
	filteredDep, _ := f.Apply(dep, []*storage.Image{img, img})
	require.NotSame(t, dep, filteredDep)
	require.Len(t, dep.GetContainers(), 2, "caller Deployment.Containers must not be mutated")
	require.Len(t, filteredDep.GetContainers(), 1)
}

func BenchmarkFilterSingleImageByLayer(b *testing.B) {
	img := makeBenchImage(200, 5, 20)
	b.ReportAllocs()
	for b.Loop() {
		_ = filterSingleImageByLayer(img, storage.SkipImageLayers_SKIP_BASE)
	}
}

func BenchmarkNewContainerTypeFilter(b *testing.B) {
	img := makeBenchImage(50, 2, 10)
	containers := make([]*storage.Container, 0, 10)
	imgs := make([]*storage.Image, 0, 10)
	containers = append(containers, &storage.Container{Name: "init-0", Type: storage.ContainerType_INIT})
	imgs = append(imgs, img)
	for i := 1; i < 10; i++ {
		containers = append(containers, &storage.Container{Name: fmt.Sprintf("c-%d", i), Type: storage.ContainerType_REGULAR})
		imgs = append(imgs, img)
	}
	dep := &storage.Deployment{
		Id:          "deploy-bench",
		Name:        "bench-app",
		Namespace:   "default",
		Labels:      map[string]string{"app": "bench", "env": "prod"},
		Annotations: map[string]string{"owner": "sec", "team": "acs"},
		Containers:  containers,
	}
	f := newContainerTypeFilter([]storage.ContainerType{storage.ContainerType_INIT})
	b.ReportAllocs()
	for b.Loop() {
		_, _ = f.Apply(dep, imgs)
	}
}
