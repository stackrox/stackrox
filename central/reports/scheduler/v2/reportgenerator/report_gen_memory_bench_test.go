//go:build sql_integration

package reportgenerator

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	blobDS "github.com/stackrox/rox/central/blob/datastore"
	clusterDSMocks "github.com/stackrox/rox/central/cluster/datastore/mocks"
	"github.com/stackrox/rox/central/graphql/resolvers"
	"github.com/stackrox/rox/central/graphql/resolvers/loaders"
	imageMapperDS "github.com/stackrox/rox/central/imagev2/datastore/mapper/datastore"
	namespaceDS "github.com/stackrox/rox/central/namespace/datastore"
	"github.com/stackrox/rox/central/reports/common"
	reportConfigDS "github.com/stackrox/rox/central/reports/config/datastore"
	reportSnapshotDS "github.com/stackrox/rox/central/reports/snapshot/datastore"
	collectionDS "github.com/stackrox/rox/central/resourcecollection/datastore"
	collectionPostgres "github.com/stackrox/rox/central/resourcecollection/datastore/store/postgres"
	deploymentsView "github.com/stackrox/rox/central/views/deployments"
	imagesView "github.com/stackrox/rox/central/views/images"
	watchedImageDS "github.com/stackrox/rox/central/watchedimage/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	imageUtils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// memoryBenchSuite holds shared test infrastructure for the memory benchmarks.
type memoryBenchSuite struct {
	b          *testing.B
	ctx        context.Context
	testDB     *pgtest.TestPostgres
	rg         *reportGeneratorImpl
	collection *storage.ResourceCollection
	snap       *storage.ReportSnapshot
	rowCount   int
	baseRows   int
}

type memoryBenchOptions struct {
	cvesPerImage            int
	containersPerDeployment int
	baseImagePercentage     int
}

func setupMemoryBench(b *testing.B, numNamespacesPerCluster, numDeploymentsPerNamespace, numWatchedImages int, options ...memoryBenchOptions) *memoryBenchSuite {
	b.Helper()
	opts := memoryBenchOptions{cvesPerImage: 2, containersPerDeployment: 1}
	if len(options) > 0 {
		opts = options[0]
	}

	ctx := loaders.WithLoaderContext(sac.WithAllAccess(context.Background()))
	mockCtrl := gomock.NewController(b)
	testDB := pgtest.ForT(b)

	watchedImageDatastore := watchedImageDS.GetTestPostgresDataStore(b, testDB.DB)

	var resolver *resolvers.Resolver
	if features.FlattenImageData.Enabled() {
		imgV2DataStore := resolvers.CreateTestImageV2Datastore(b, testDB, mockCtrl)
		resolver, _ = resolvers.SetupTestResolver(b,
			imagesView.NewImageView(testDB.DB),
			imgV2DataStore,
			resolvers.CreateTestImageComponentV2Datastore(b, testDB, mockCtrl),
			resolvers.CreateTestImageCVEV2Datastore(b, testDB),
			resolvers.CreateTestDeploymentDatastoreWithImageV2(b, testDB, mockCtrl, imgV2DataStore),
			deploymentsView.NewDeploymentView(testDB.DB),
		)
	} else {
		imageDataStore := resolvers.CreateTestImageDatastore(b, testDB, mockCtrl)
		resolver, _ = resolvers.SetupTestResolver(b,
			imagesView.NewImageView(testDB.DB),
			imageDataStore,
			resolvers.CreateTestImageComponentV2Datastore(b, testDB, mockCtrl),
			resolvers.CreateTestImageCVEV2Datastore(b, testDB),
			resolvers.CreateTestDeploymentDatastore(b, testDB, mockCtrl, imageDataStore),
			deploymentsView.NewDeploymentView(testDB.DB),
		)
	}

	collectionStore := collectionPostgres.New(testDB)
	_, collectionQueryResolver, err := collectionDS.New(collectionStore)
	require.NoError(b, err)

	clusterDatastore := clusterDSMocks.NewMockDataStore(mockCtrl)
	nsDatastore, err := namespaceDS.GetTestPostgresDataStore(b, testDB.DB)
	require.NoError(b, err)

	blobStore := blobDS.NewTestDatastore(b, testDB.DB)
	reportSnapshotStore := reportSnapshotDS.GetTestPostgresDataStore(b, testDB.DB)

	rg := newReportGeneratorImpl(testDB, reportSnapshotStore, resolver.DeploymentDataStore,
		watchedImageDatastore, collectionQueryResolver, nil, blobStore, clusterDatastore,
		nsDatastore, resolver.ImageCVEV2DataStore,
		imageMapperDS.New(resolver.ImageDataStore, resolver.ImageV2DataStore), nil)

	// pgtest limits all pools to pool_max_conns=1 which is too restrictive for
	// report generation. Use a shared pool with enough connections.
	multiConnCfg := testDB.DB.Config().Copy()
	multiConnCfg.Config.MaxConns = 4
	multiConnPool, err := postgres.New(context.Background(), multiConnCfg)
	require.NoError(b, err)
	b.Cleanup(func() { multiConnPool.Close() })
	rg.db = multiConnPool
	rg.blobStore = blobDS.NewTestDatastore(b, multiConnPool)

	clusters := []*storage.Cluster{
		{Id: uuid.NewV4().String(), Name: "c1"},
		{Id: uuid.NewV4().String(), Name: "c2"},
	}
	namespaces := testNamespaces(clusters, numNamespacesPerCluster)
	for _, ns := range namespaces {
		require.NoError(b, nsDatastore.AddNamespace(ctx, ns))
	}

	deployments, images := testDeploymentsWithImages(namespaces, numDeploymentsPerNamespace)
	baseImageCount := 0
	for i, img := range images {
		if opts.cvesPerImage > 2 {
			addBenchmarkCVEs(img, opts.cvesPerImage)
		}
		if i%100 < opts.baseImagePercentage {
			img.BaseImageInfo = benchmarkBaseImageInfo(i)
			baseImageCount++
		}
	}
	for _, dep := range deployments {
		if opts.containersPerDeployment > 1 {
			addBenchmarkContainers(dep, opts.containersPerDeployment)
		}
	}
	if features.FlattenImageData.Enabled() {
		for i, img := range images {
			require.NoError(b, resolver.ImageV2DataStore.UpsertImage(ctx, imageUtils.ConvertToV2(img)))
			if opts.baseImagePercentage > 0 && (i+1)%1000 == 0 {
				b.Logf("upserted %d/%d benchmark images", i+1, len(images))
			}
		}
	} else {
		for _, img := range images {
			require.NoError(b, resolver.ImageDataStore.UpsertImage(ctx, img))
		}
	}
	for _, dep := range deployments {
		require.NoError(b, resolver.DeploymentDataStore.UpsertDeployment(ctx, dep))
	}

	watchedImages := testWatchedImages(numWatchedImages)
	for _, img := range watchedImages {
		if opts.cvesPerImage > 2 {
			addBenchmarkCVEs(img, opts.cvesPerImage)
		}
	}
	if features.FlattenImageData.Enabled() {
		for _, img := range watchedImages {
			require.NoError(b, resolver.ImageV2DataStore.UpsertImage(ctx, imageUtils.ConvertToV2(img)))
		}
	} else {
		for _, img := range watchedImages {
			require.NoError(b, resolver.ImageDataStore.UpsertImage(ctx, img))
		}
	}
	for _, img := range watchedImages {
		require.NoError(b, watchedImageDatastore.UpsertWatchedImage(ctx, img.GetName().GetFullName()))
	}

	clusterDatastore.EXPECT().GetClusters(gomock.Any()).Return(clusters, nil).AnyTimes()

	collection := testCollection("col_bench", "", "", "")
	imageTypes := []storage.VulnerabilityReportFilters_ImageType{
		storage.VulnerabilityReportFilters_DEPLOYED,
		storage.VulnerabilityReportFilters_WATCHED,
	}
	snap := testReportSnapshot(collection.GetId(), storage.VulnerabilityReportFilters_BOTH, allSeverities(), imageTypes, nil)
	// updateReportStatus upserts the snapshot into report_snapshots. That table has a FK to
	// report_configurations, so the parent config row must exist first.
	reportConfigStore := reportConfigDS.GetTestPostgresDataStore(b, testDB.DB)
	_, err = reportConfigStore.AddReportConfiguration(ctx, &storage.ReportConfiguration{
		Id:   snap.GetReportConfigurationId(),
		Name: "bench-report-config",
		Type: storage.ReportConfiguration_VULNERABILITY,
	})
	require.NoError(b, err)
	// updateReportStatus also requires a non-empty ReportId.
	snap.ReportId = uuid.NewV4().String()

	expectedRows := len(deployments)*opts.cvesPerImage*opts.containersPerDeployment + len(watchedImages)*opts.cvesPerImage
	expectedBaseRows := baseImageCount * opts.cvesPerImage * opts.containersPerDeployment

	return &memoryBenchSuite{
		b:          b,
		ctx:        ctx,
		testDB:     testDB,
		rg:         rg,
		collection: collection,
		snap:       snap,
		rowCount:   expectedRows,
		baseRows:   expectedBaseRows,
	}
}

func addBenchmarkCVEs(image *storage.Image, count int) {
	component := image.GetScan().GetComponents()[0]
	for i := len(component.GetVulns()); i < count; i++ {
		vuln := component.GetVulns()[i%2].CloneVT()
		vuln.Cve = fmt.Sprintf("CVE-bench-%s-%d", image.GetId(), i)
		component.Vulns = append(component.Vulns, vuln)
	}
	image.SetCves = &storage.Image_Cves{Cves: int32(count)}
}

func addBenchmarkContainers(deployment *storage.Deployment, count int) {
	for i := 1; i < count; i++ {
		container := deployment.GetContainers()[0].CloneVT()
		container.Name = fmt.Sprintf("%s-%d", container.GetName(), i)
		deployment.Containers = append(deployment.Containers, container)
	}
}

func benchmarkBaseImageInfo(index int) []*storage.BaseImageInfo {
	group := index%4 + 1
	baseDigest := fmt.Sprintf("sha256:%064x", group)
	baseName := fmt.Sprintf("registry.example.com/base:%d", group)
	infos := []*storage.BaseImageInfo{
		{BaseImageDigest: baseDigest, BaseImageFullName: baseName},
		{BaseImageDigest: fmt.Sprintf("sha256:%064x", group+4), BaseImageFullName: fmt.Sprintf("registry.example.com/runtime:%d", group)},
	}
	if index%2 == 0 {
		infos = append(infos, &storage.BaseImageInfo{
			BaseImageDigest:   baseDigest,
			BaseImageFullName: fmt.Sprintf("mirror.example.com/base:%d", group),
		})
	}
	return infos
}

type reportMemoryPeak struct {
	heap uint64
	rss  uint64
}

func reportResidentBytes() (uint64, error) {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0, fmt.Errorf("invalid process memory data: %q", data)
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	return pages * uint64(os.Getpagesize()), err
}

func sampleReportMemory(stop <-chan struct{}, result chan<- reportMemoryPeak) {
	// The RSS sample tracks the report generator process, not PostgreSQL.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	var peak reportMemoryPeak
	sample := func() {
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		peak.heap = max(peak.heap, stats.HeapAlloc)
		if rss, err := reportResidentBytes(); err == nil {
			peak.rss = max(peak.rss, rss)
		}
	}
	sample()
	for {
		select {
		case <-ticker.C:
			sample()
		case <-stop:
			sample()
			result <- peak
			return
		}
	}
}

func validateBenchmarkReportRows(b *testing.B, s *memoryBenchSuite, blobPath string) int {
	b.Helper()
	var compressed bytes.Buffer
	_, found, err := s.rg.blobStore.Get(s.ctx, blobPath, &compressed)
	require.NoError(b, err)
	require.True(b, found)

	zipped, err := zip.NewReader(bytes.NewReader(compressed.Bytes()), int64(compressed.Len()))
	require.NoError(b, err)
	require.Len(b, zipped.File, 1)
	file, err := zipped.File[0].Open()
	require.NoError(b, err)
	defer func() { require.NoError(b, file.Close()) }()

	reader := csv.NewReader(file)
	header, err := reader.Read()
	require.NoError(b, err)
	baseColumn := slices.Index(header, "Base Image")
	count := 0
	populatedBaseRows := 0
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		require.NoError(b, err)
		count++
		if baseColumn >= 0 && row[baseColumn] != "" {
			populatedBaseRows++
		}
	}
	require.Equal(b, s.rowCount, count)
	if baseColumn >= 0 {
		require.Equal(b, s.baseRows, populatedBaseRows)
	}
	return populatedBaseRows
}

func forceGC() {
	runtime.GC()
	runtime.GC()
}

func heapAllocBytes() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// BenchmarkMemoryComparison runs InMemory and Transaction paths side-by-side for easy comparison.
// Use: go test -tags sql_integration -bench BenchmarkMemoryComparison -benchtime 3x -v
func BenchmarkMemoryComparison(b *testing.B) {
	s := setupMemoryBench(b, 10, 50, 500)
	if !features.FlattenImageData.Enabled() {
		b.Skip("benchmark requires FlattenImageData (image v2 model) to be enabled")
	}

	b.Run("InMemory", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			iterCtx := loaders.WithLoaderContext(sac.WithAllAccess(context.Background()))
			forceGC()
			before := heapAllocBytes()

			reportData, err := s.rg.getReportDataSQF(iterCtx, s.snap, s.collection, time.Time{})
			require.NoError(b, err)

			zippedCSV, err := GenerateCSV(reportData.CVEResponses, s.snap.GetName())
			require.NoError(b, err)

			after := heapAllocBytes()
			b.ReportMetric(float64(after-before), "heap-delta-bytes")

			err = s.rg.saveReportData(iterCtx, s.snap.GetReportConfigurationId(), s.snap.GetReportId(), zippedCSV)
			require.NoError(b, err)
		}
	})

	s.snap.ReportStatus.ReportNotificationMethod = storage.ReportStatus_DOWNLOAD
	b.Run("Transaction", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			iterCtx := loaders.WithLoaderContext(sac.WithAllAccess(context.Background()))
			forceGC()
			before := heapAllocBytes()

			err := s.rg.generateReportTransaction(iterCtx, &ReportRequest{
				ReportSnapshot: s.snap,
				Collection:     s.collection,
				DataStartTime:  time.Time{},
			})
			require.NoError(b, err)

			after := heapAllocBytes()
			b.ReportMetric(float64(after-before), "heap-delta-bytes")
		}
	})
}

// BenchmarkMemoryAtScale produces 1M report rows from 5,000 images with 20 CVEs
// and 10 containers per deployment. Forty percent of images have two matched
// base-image digests, some with aliases for the same digest.
func BenchmarkMemoryAtScale(b *testing.B) {
	if !features.FlattenImageData.Enabled() {
		b.Skip("benchmark requires FlattenImageData (image v2 model) to be enabled")
	}
	s := setupMemoryBench(b, 25, 100, 0, memoryBenchOptions{
		cvesPerImage: 20, containersPerDeployment: 10, baseImagePercentage: 40,
	})
	require.Equal(b, 1_000_000, s.rowCount)

	s.snap.ReportStatus.ReportNotificationMethod = storage.ReportStatus_DOWNLOAD
	blobPath := common.GetReportBlobPath(s.snap.GetReportConfigurationId(), s.snap.GetReportId())
	b.Run("Transaction", func(b *testing.B) {
		b.StopTimer()
		var databaseBytes int64
		require.NoError(b, s.testDB.DB.QueryRow(s.ctx, "SELECT pg_database_size(current_database())").Scan(&databaseBytes))
		b.ReportAllocs()
		var totalZIPBytes int64
		var peak reportMemoryPeak
		var populatedBaseRows int
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			iterCtx := loaders.WithLoaderContext(sac.WithAllAccess(context.Background()))
			forceGC()
			stop := make(chan struct{})
			result := make(chan reportMemoryPeak, 1)
			go sampleReportMemory(stop, result)

			b.StartTimer()
			err := s.rg.generateReportTransaction(iterCtx, &ReportRequest{
				ReportSnapshot: s.snap,
				Collection:     s.collection,
				DataStartTime:  time.Time{},
			})
			b.StopTimer()
			close(stop)
			memory := <-result
			require.NoError(b, err)

			peak.heap = max(peak.heap, memory.heap)
			peak.rss = max(peak.rss, memory.rss)
			blob, found, err := s.rg.blobStore.GetMetadata(iterCtx, blobPath)
			require.NoError(b, err)
			require.True(b, found)
			totalZIPBytes += blob.GetLength()
			if i == 0 {
				populatedBaseRows = validateBenchmarkReportRows(b, s, blobPath)
			}
		}
		b.ReportMetric(float64(s.rowCount), "rows/op")
		b.ReportMetric(float64(populatedBaseRows), "populated-base-rows")
		b.ReportMetric(float64(databaseBytes), "database-bytes")
		b.ReportMetric(float64(totalZIPBytes)/float64(b.N), "zip-bytes/op")
		b.ReportMetric(float64(peak.heap), "sampled-peak-heap-bytes")
		if runtime.GOOS == "linux" {
			require.NotZero(b, peak.rss)
			b.ReportMetric(float64(peak.rss), "sampled-peak-rss-bytes")
		}
	})
}

// BenchmarkReportDuration measures time for InMemory vs Transaction report generation.
// The built-in ns/op from testing.B captures this automatically, but this benchmark also reports
// explicit millisecond metrics for easier comparison.
// Use: go test -tags sql_integration -bench BenchmarkReportDuration -benchtime 3x -v
func BenchmarkReportDuration(b *testing.B) {
	s := setupMemoryBench(b, 10, 50, 500)
	if !features.FlattenImageData.Enabled() {
		b.Skip("benchmark requires FlattenImageData (image v2 model) to be enabled")
	}

	b.Run("InMemory", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			iterCtx := loaders.WithLoaderContext(sac.WithAllAccess(context.Background()))

			start := time.Now()
			reportData, err := s.rg.getReportDataSQF(iterCtx, s.snap, s.collection, time.Time{})
			require.NoError(b, err)

			zippedCSV, err := GenerateCSV(reportData.CVEResponses, s.snap.GetName())
			require.NoError(b, err)

			err = s.rg.saveReportData(iterCtx, s.snap.GetReportConfigurationId(), s.snap.GetReportId(), zippedCSV)
			require.NoError(b, err)
			b.ReportMetric(float64(time.Since(start).Milliseconds()), "ms/report")
		}
	})

	s.snap.ReportStatus.ReportNotificationMethod = storage.ReportStatus_DOWNLOAD
	b.Run("Transaction", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			iterCtx := loaders.WithLoaderContext(sac.WithAllAccess(context.Background()))

			start := time.Now()
			err := s.rg.generateReportTransaction(iterCtx, &ReportRequest{
				ReportSnapshot: s.snap,
				Collection:     s.collection,
				DataStartTime:  time.Time{},
			})
			require.NoError(b, err)
			b.ReportMetric(float64(time.Since(start).Milliseconds()), "ms/report")
		}
	})
}
