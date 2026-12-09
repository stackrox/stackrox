package watcher

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/pkg/errors"
	baseImageDS "github.com/stackrox/rox/central/baseimage/datastore"
	repoDS "github.com/stackrox/rox/central/baseimage/datastore/repository"
	tagDS "github.com/stackrox/rox/central/baseimage/datastore/tag"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/baseimage/reposcan"
	"github.com/stackrox/rox/pkg/baseimage/tagfetcher"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/delegatedregistry"
	imageUtils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/registries"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/pkg/utils"
	"github.com/stackrox/rox/pkg/uuid"
	"golang.org/x/sync/semaphore"
)

var log = logging.LoggerForModule()

type watcherImpl struct {
	repoDS       repoDS.DataStore
	tagDS        tagDS.DataStore
	baseImageDS  baseImageDS.DataStore
	delegator    delegatedregistry.Delegator
	localScanner reposcan.Scanner

	stopper     concurrency.Stopper
	startedOnce sync.Once
	stoppedOnce sync.Once

	pollInterval     time.Duration
	schedulerCadence time.Duration
	batchSize        int
	tagLimit         int

	delegationEnabled bool

	// sem limits concurrent repository scans to maxConcurrent.
	sem *semaphore.Weighted

	// wg tracks active scan goroutines for graceful shutdown.
	wg sync.WaitGroup

	// pendingStatus holds repos where scan completed but status update failed.
	pendingStatus   map[string]repoDS.StatusUpdate
	pendingStatusMu sync.RWMutex
}

// New creates a new base image watcher.
func New(
	repositoryDS repoDS.DataStore,
	tagDS tagDS.DataStore,
	baseImageDS baseImageDS.DataStore,
	registries registries.Set,
	delegator delegatedregistry.Delegator,
	pollInterval time.Duration,
	schedulerCadence time.Duration,
	batchSize int,
	tagLimit int,
	maxConcurrent int,
	delegationEnabled bool,
) Watcher {
	return &watcherImpl{
		repoDS:           repositoryDS,
		tagDS:            tagDS,
		baseImageDS:      baseImageDS,
		delegator:        delegator,
		localScanner:     reposcan.NewLocalScanner(registries),
		stopper:          concurrency.NewStopper(),
		pollInterval:     pollInterval,
		schedulerCadence: schedulerCadence,
		batchSize:        batchSize,
		tagLimit:         tagLimit,

		delegationEnabled: delegationEnabled,

		sem:           semaphore.NewWeighted(int64(maxConcurrent)),
		pendingStatus: make(map[string]repoDS.StatusUpdate),
	}
}

// Start spawns the background polling goroutine.
// Subsequent calls are no-ops.
func (w *watcherImpl) Start() {
	w.startedOnce.Do(func() {
		go w.run()
	})
}

// Stop signals shutdown and blocks until all goroutines exit.
// Subsequent calls are no-ops.
func (w *watcherImpl) Stop() {
	w.stoppedOnce.Do(func() {
		w.stopper.Client().Stop()
		_ = w.stopper.Client().Stopped().Wait()
		w.wg.Wait()
	})
}

// run is the main scheduling loop, runs until Stop() is called.
func (w *watcherImpl) run() {
	log.Info("Base image watcher started")

	defer w.stopper.Flow().ReportStopped()

	ctx := sac.WithAllAccess(concurrency.AsContext(w.stopper.LowLevel().GetStopRequestSignal()))

	// Fail in-flight scans before starting the scheduler. At this point no scan
	// goroutines exist, so any repo in QUEUED/IN_PROGRESS is leftover from a
	// previous crash.
	w.failInFlightScans(ctx)

	ticker := time.NewTicker(w.schedulerCadence)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			w.schedulerPass(ctx)
		case <-w.stopper.Flow().StopRequested():
			log.Info("Base image watcher stopped")
			return
		}
	}
}

// schedulerPass executes a single scheduler pass with metric tracking.
func (w *watcherImpl) schedulerPass(ctx context.Context) {
	w.updateStatus(ctx)

	start := time.Now()
	claimed, err := w.doSchedulerPass(ctx)
	recordPollDuration(time.Since(start).Seconds(), err)
	if err != nil {
		log.Errorf("Base image watcher scheduler pass failed: duration=%v: %v", time.Since(start), err)
	} else if claimed > 0 {
		log.Infof("Base image watcher scheduler pass completed: duration=%v claimed=%d", time.Since(start), claimed)
	} else {
		log.Debugf("Base image watcher scheduler pass completed: duration=%v claimed=%d", time.Since(start), claimed)
	}
}

// doSchedulerPass lists repositories, claims due ones, and spawns scans.
func (w *watcherImpl) doSchedulerPass(ctx context.Context) (int, error) {
	log.Debug("Starting base image watcher scheduler pass")

	repos, err := w.repoDS.ListRepositories(ctx)
	if err != nil {
		return 0, fmt.Errorf("listing repositories: %w", err)
	}

	recordRepositoryCount(len(repos))

	if len(repos) == 0 {
		log.Debug("No base image repositories configured")
		return 0, nil
	}

	// Sort by last_polled_at ascending so repos waiting longest get priority.
	// Repos with nil last_polled_at (never scanned) come first.
	slices.SortFunc(repos, func(a, b *storage.BaseImageRepository) int {
		aTime := a.GetLastPolledAt().AsTime()
		bTime := b.GetLastPolledAt().AsTime()
		return cmp.Compare(aTime.UnixNano(), bTime.UnixNano())
	})

	// Claim due repositories and spawn scans.
	var claimedCount int
	for _, repo := range repos {
		if !isRepositoryDue(repo, w.pollInterval) {
			continue
		}
		if !w.sem.TryAcquire(1) {
			break
		}
		claimedRepo, err := w.repoDS.UpdateStatus(ctx, repo.GetId(), repoDS.StatusUpdate{
			Status: storage.BaseImageRepository_QUEUED,
			OnlyIfStatus: []storage.BaseImageRepository_Status{
				storage.BaseImageRepository_CREATED,
				storage.BaseImageRepository_READY,
				storage.BaseImageRepository_FAILED,
			},
		})
		if err != nil || claimedRepo == nil {
			w.sem.Release(1)
			if err != nil {
				log.Errorf("Failed to claim repository %q: %v", repo.GetRepositoryPath(), err)
			}
			continue
		}
		claimedCount++
		w.wg.Add(1)
		go w.scanRepository(ctx, claimedRepo)
	}

	if claimedCount > 0 {
		log.Debugf("Claimed repositories for scanning: count=%d", claimedCount)
	}

	return claimedCount, nil
}

// failInFlightScans marks repositories in QUEUED or IN_PROGRESS state as FAILED.
func (w *watcherImpl) failInFlightScans(ctx context.Context) {
	repos, err := w.repoDS.ListRepositories(ctx)
	if err != nil {
		log.Errorf("Failed to list repositories: %v", err)
		return
	}

	for _, repo := range repos {
		status := repo.GetStatus()
		if status != storage.BaseImageRepository_QUEUED && status != storage.BaseImageRepository_IN_PROGRESS {
			continue
		}
		msg := "scan interrupted by restart"
		_, err := w.repoDS.UpdateStatus(ctx, repo.GetId(), repoDS.StatusUpdate{
			Status:             storage.BaseImageRepository_FAILED,
			LastFailureMessage: &msg,
			FailureCountOp:     repoDS.FailureCountIncrement,
		})
		if err != nil {
			log.Errorf("Failed to update in-flight scan %q: %v", repo.GetRepositoryPath(), err)
		} else {
			log.Warnf("Marked in-flight scan as failed: %q was %s", repo.GetRepositoryPath(), status)
		}
	}
}

// scanRepository scans a claimed repository (QUEUED → IN_PROGRESS → READY/FAILED).
func (w *watcherImpl) scanRepository(ctx context.Context, repo *storage.BaseImageRepository) {
	defer w.wg.Done()
	defer w.sem.Release(1)

	id := repo.GetId()
	log.Debugf("Scanning repository: repository=%q pattern=%q",
		repo.GetRepositoryPath(), repo.GetTagPattern())

	scanErr := w.doScan(ctx, repo)

	// Build final status update.
	now := time.Now()
	update := repoDS.StatusUpdate{
		Status:         storage.BaseImageRepository_READY,
		LastPolledAt:   &now,
		FailureCountOp: repoDS.FailureCountReset,
	}
	if scanErr != nil {
		update.Status = storage.BaseImageRepository_FAILED
		s := scanErr.Error()
		update.LastFailureMessage = &s
		update.FailureCountOp = repoDS.FailureCountIncrement
	}

	// Persist.
	_, err := w.repoDS.UpdateStatus(ctx, id, update)
	if err != nil {
		log.Errorf("Failed to save status for %q: %v", repo.GetRepositoryPath(), err)
		concurrency.WithLock(&w.pendingStatusMu, func() {
			w.pendingStatus[id] = update
		})
	}
}

// updateStatus retries pending status updates from previous failures.
func (w *watcherImpl) updateStatus(ctx context.Context) {
	ids := concurrency.WithRLock1(&w.pendingStatusMu, func() []string {
		result := make([]string, 0, len(w.pendingStatus))
		for id := range w.pendingStatus {
			result = append(result, id)
		}
		return result
	})

	for _, id := range ids {
		update, ok := concurrency.WithRLock2(&w.pendingStatusMu, func() (repoDS.StatusUpdate, bool) {
			u, exists := w.pendingStatus[id]
			return u, exists
		})
		if !ok {
			continue
		}

		now := time.Now()
		update.LastPolledAt = &now
		_, err := w.repoDS.UpdateStatus(ctx, id, update)
		if err != nil {
			log.Errorf("Failed to update status for %q: %v", id, err)
		} else {
			concurrency.WithLock(&w.pendingStatusMu, func() {
				delete(w.pendingStatus, id)
			})
		}
	}
}

// doScan performs the actual scan of a repository. Returns an error if the scan fails.
func (w *watcherImpl) doScan(ctx context.Context, repo *storage.BaseImageRepository) error {
	// Transition to IN_PROGRESS.
	_, err := w.repoDS.UpdateStatus(ctx, repo.GetId(), repoDS.StatusUpdate{
		Status: storage.BaseImageRepository_IN_PROGRESS,
	})
	if err != nil {
		return fmt.Errorf("failed to set IN_PROGRESS: %w", err)
	}

	// Validate repository ID is a valid UUID.
	if _, err := uuid.FromString(repo.GetId()); err != nil {
		return fmt.Errorf("repository ID is not a valid UUID: id=%q repository=%q: %w",
			repo.GetId(), repo.GetRepositoryPath(), err)
	}

	name, _, err := imageUtils.GenerateImageNameFromString(repo.GetRepositoryPath())
	if err != nil {
		return fmt.Errorf("failed to parse repository path %q: %w", repo.GetRepositoryPath(), err)
	}

	if repo.GetTagPattern() == "" {
		return fmt.Errorf("tag pattern is empty: repository: %q", repo.GetRepositoryPath())
	}

	// Check for context cancellation (shutdown during processing)
	select {
	case <-ctx.Done():
		return fmt.Errorf("repository processing cancelled: repository=%q", repo.GetRepositoryPath())
	default:
	}

	// Determine scanner based on delegation.
	scanner := w.localScanner
	if w.delegationEnabled {
		// Check if scanning should be delegated to a secured cluster. On error, default
		// to Central (same behavior as image enricher).
		clusterID, shouldDelegate, err := w.delegator.GetDelegateClusterID(ctx, name)
		if err != nil {
			log.Warnf("Error checking delegation for repository=%q: %v (continuing with Central-based processing)",
				repo.GetRepositoryPath(), err)
			shouldDelegate = false
		}
		if shouldDelegate {
			scanner = NewDelegatedScanner(w.delegator, clusterID)
		}
	}

	// Fetch existing tags from cache (sorted by created timestamp, newest first).
	tags, err := w.tagDS.ListTagsByRepository(ctx, repo.GetId())
	if err != nil {
		return fmt.Errorf("failed to list tags: repository=%q: %w", repo.GetRepositoryPath(), err)
	}

	// Build scan request.
	req := reposcan.ScanRequest{
		Pattern:   repo.GetTagPattern(),
		CheckTags: make(map[string]*storage.BaseImageTag),
		SkipTags:  make(map[string]struct{}),
	}
	for i, t := range tags {
		if i < w.tagLimit {
			req.CheckTags[t.GetTag()] = t
		} else {
			req.SkipTags[t.GetTag()] = struct{}{}
		}
	}
	log.Debugf("Repository scan request: repo=%v check=%d skip=%d",
		repo, len(req.CheckTags), len(req.SkipTags))

	// Scan repository: list tags, fetch metadata, and emit events.
	start := time.Now()

	// Batch accumulators for tags.
	var metadataCount, errorCount, deleteCount int
	var adds []*storage.BaseImageTag
	var dels []string
	var scanErr error

	for event, err := range scanner.ScanRepository(ctx, repo, req) {
		log.Debugf("Processing repository: scan event: err=%v event=%v repo=%v", err, event, repo)

		if err != nil {
			log.Errorf("Error during repository scan: repository=%q: %v", repo.GetRepositoryPath(), err)
			scanErr = err
			break
		}

		if err := validate(event); err != nil {
			log.Errorf("Skipping invalid scan event: repository=%q tag=%q: %v", repo.GetRepositoryPath(), event.Tag, err)
			continue
		}

		// For error tag events this is irrelevant, but harmless.
		tagID, err := tagUUID(repo.GetId(), event.Tag)
		if err != nil {
			utils.Should(fmt.Errorf("failed to generate tag UUID: repository=%q tag=%q: %w", repo.GetRepositoryPath(), event.Tag, err))
			continue
		}

		switch event.Type {
		case reposcan.TagEventMetadata:
			metadata := event.Metadata
			tag := &storage.BaseImageTag{
				Id:                    tagID,
				BaseImageRepositoryId: repo.GetId(),
				Tag:                   event.Tag,
				ManifestDigest:        metadata.ManifestDigest,
				IsManifestList:        metadata.IsManifestList,
				Created:               protocompat.ConvertTimeToTimestampOrNil(metadata.Created),
				ListDigests:           metadata.ListDigests,
				MetadataVersion:       metadata.MetadataVersion,
				Platforms:             toStoragePlatforms(metadata.Platforms),
			}
			adds = append(adds, tag)
			if len(adds) >= w.batchSize {
				if err := w.tagDS.UpsertMany(ctx, adds); err != nil {
					log.Errorf("Failed to flush %d tags: repository=%q: %v", len(adds), repo.GetRepositoryPath(), err)
					errorCount += len(adds)
				} else {
					metadataCount += len(adds)
				}
				adds = adds[:0]
			}

		case reposcan.TagEventDeleted:
			dels = append(dels, tagID)
			if len(dels) >= w.batchSize {
				if err := w.tagDS.DeleteMany(ctx, dels); err != nil {
					log.Errorf("Failed to delete %d tags: repository=%q: %v", len(dels), repo.GetRepositoryPath(), err)
					errorCount += len(dels)
					dels = dels[:0]
					continue
				}
				deleteCount += len(dels)
				dels = dels[:0]
			}

		case reposcan.TagEventError:
			log.Warnf("Tag scan failed: repository=%q tag=%q: %v", repo.GetRepositoryPath(), event.Tag, event.Error)
			errorCount++
		}

	}

	// Final flush of remaining batches.
	if len(adds) > 0 {
		if err := w.tagDS.UpsertMany(ctx, adds); err != nil {
			log.Errorf("Failed to flush %d tags: repository=%q: %v", len(adds), repo.GetRepositoryPath(), err)
			errorCount += len(adds)
		} else {
			metadataCount += len(adds)
		}
	}
	if len(dels) > 0 {
		if err := w.tagDS.DeleteMany(ctx, dels); err != nil {
			log.Errorf("Failed to delete %d tags: repository=%q: %v", len(dels), repo.GetRepositoryPath(), err)
			errorCount += len(dels)
		} else {
			deleteCount += len(dels)
		}
	}

	if err := w.promoteTags(ctx, repo); err != nil {
		log.Errorf("Failed to promote top-%d tags: repository=%q: %v", w.tagLimit, repo.GetRepositoryPath(), err)
	}

	recordScanDuration(name.GetRegistry(), repo.GetRepositoryPath(), scanner.Name(), start, metadataCount, errorCount, nil)

	log.Infof("Repository scan completed: repository=%q pattern=%q processed=%d metadata=%d errors=%d deletes=%d",
		repo.GetRepositoryPath(), repo.GetTagPattern(), metadataCount+errorCount+deleteCount, metadataCount, errorCount, deleteCount)

	return scanErr
}

// promoteTags promotes the top-N tags by created timestamp from cache to base_images.
// This replaces all base_images entries for the repository with the current top-N from cache,
// except tags whose cached metadata has no platforms yet (see preserveTags below): their
// existing base images are left untouched rather than deleted.
func (w *watcherImpl) promoteTags(
	ctx context.Context,
	repo *storage.BaseImageRepository,
) error {
	// Get top-N tags from cache ordered by created DESC.
	tags, err := w.tagDS.ListTagsByRepository(ctx, repo.GetId())
	if err != nil {
		return errors.Wrap(err, "listing tags from cache")
	}

	if len(tags) > w.tagLimit {
		tags = tags[:w.tagLimit]
	}

	// Build base images from cached tags: one BaseImage per platform, each carrying
	// that platform's layers so matching works for any workload architecture.
	imgs := make(map[*storage.BaseImage][]string, len(tags))
	seenIDs := make(map[string]struct{}, len(tags))
	preserveTags := make(map[string]struct{})
	for _, tag := range tags {
		platforms := tag.GetPlatforms()
		if len(platforms) == 0 {
			// This tag hasn't been successfully refetched since promotion became per-platform
			// (e.g. a legacy row pending its post-upgrade refetch, or one whose refetch failed
			// this pass). Leave its existing base images untouched rather than deleting them,
			// and keep promoting every other tag; retry this one once it has platform metadata.
			log.Warnf("Preserving existing base images: repository=%q tag=%q has no platform metadata yet",
				repo.GetRepositoryPath(), tag.GetTag())
			preserveTags[tag.GetTag()] = struct{}{}
			continue
		}
		for _, p := range platforms {
			id, err := platformImageUUID(tag.GetId(), p.GetOs(), p.GetArchitecture(), p.GetVariant())
			if err != nil {
				utils.Should(fmt.Errorf("generating base image ID: repository=%q tag=%q: %w",
					repo.GetRepositoryPath(), tag.GetTag(), err))
				continue
			}
			if _, dup := seenIDs[id]; dup {
				// Two platform descriptors for the same tag produced the same ID (e.g. a
				// malformed manifest list with a duplicate os/architecture/variant entry).
				// A duplicate ID in the replacement batch would violate the base_images
				// primary key and fail the whole repository's promotion, so keep the first
				// descriptor and drop this one.
				//
				// TODO: Is there a better way to bubble this kind of error up to administrators than just logging it?
				log.Warnf("Skipping duplicate platform descriptor: repository=%q tag=%q os=%q architecture=%q variant=%q",
					repo.GetRepositoryPath(), tag.GetTag(), p.GetOs(), p.GetArchitecture(), p.GetVariant())
				continue
			}
			seenIDs[id] = struct{}{}
			bi := &storage.BaseImage{
				Id:                    id,
				BaseImageRepositoryId: tag.GetBaseImageRepositoryId(),
				Repository:            repo.GetRepositoryPath(),
				Tag:                   tag.GetTag(),
				ManifestDigest:        p.GetManifestDigest(),
				Os:                    p.GetOs(),
				Architecture:          p.GetArchitecture(),
				Variant:               p.GetVariant(),
				DiscoveredAt:          protocompat.TimestampNow(),
				Active:                true,
				Created:               p.GetCreated(),
				History:               p.GetHistory(),
			}
			imgs[bi] = p.GetLayerDigests()
		}
	}

	// Atomically replace base images for this repository.
	return w.baseImageDS.ReplaceByRepository(ctx, repo.GetId(), imgs, preserveTags)
}

// toStoragePlatforms converts fetched per-platform metadata into its storage form.
func toStoragePlatforms(platforms []tagfetcher.PlatformTagMetadata) []*storage.BaseImagePlatform {
	if len(platforms) == 0 {
		return nil
	}
	result := make([]*storage.BaseImagePlatform, 0, len(platforms))
	for _, p := range platforms {
		result = append(result, &storage.BaseImagePlatform{
			Os:             p.OS,
			Architecture:   p.Architecture,
			Variant:        p.Variant,
			ManifestDigest: p.ManifestDigest,
			LayerDigests:   p.LayerDigests,
			History:        p.History,
			Created:        protocompat.ConvertTimeToTimestampOrNil(p.Created),
		})
	}
	return result
}

func validate(event reposcan.TagEvent) error {
	if event.Tag == "" {
		return errors.New("tag is empty")
	}
	switch event.Type {
	// Error events have error but no metadata.
	case reposcan.TagEventError:
		if event.Error == nil {
			return errors.New("error event without error")
		}
		if event.Metadata != nil {
			return errors.New("error event containing metadata")
		}
	// Deletion events have no metadata or error.
	case reposcan.TagEventDeleted:
		if event.Metadata != nil {
			return errors.New("deletion event containing metadata")
		}
		if event.Error != nil {
			return errors.New("deletion event containing error")
		}
	// Metadata events must have complete metadata.
	case reposcan.TagEventMetadata:
		if event.Error != nil {
			return errors.New("metadata event containing error")
		}
		if event.Metadata == nil {
			return errors.New("metadata is empty")
		}
		if event.Metadata.Tag != event.Tag {
			return fmt.Errorf("metadata tag %q is different from event tag %q", event.Metadata.Tag, event.Tag)
		}
		if event.Metadata.ManifestDigest == "" {
			return errors.New("metadata manifest digest is empty")
		}
		if len(event.Metadata.Platforms) == 0 {
			return errors.New("metadata platforms are empty")
		}
		if event.Metadata.Created == nil {
			return errors.New("metadata created timestamp is empty")
		}
		if event.Metadata.MetadataVersion == 0 {
			return errors.New("metadata version is empty")
		}
	default:
		return fmt.Errorf("unknown event type: %d", event.Type)
	}
	return nil

}

// tagUUID creates a deterministic ID for a tag cache entry.
// Requires repoID to be a valid UUID (validated by processRepository).
func tagUUID(repoID, tag string) (string, error) {
	repoUUID, err := uuid.FromString(repoID)
	if err != nil {
		return "", err
	}
	return uuid.NewV5(repoUUID, tag).String(), nil
}

// platformImageUUID creates a deterministic, per-platform ID for a promoted base image.
// Including os/architecture/variant ensures platforms that share an os/architecture
// (e.g. arm v6/v7) get distinct IDs instead of colliding.
func platformImageUUID(tagID, os, arch, variant string) (string, error) {
	tagUUID, err := uuid.FromString(tagID)
	if err != nil {
		return "", err
	}
	return uuid.NewV5(tagUUID, os+"/"+arch+"/"+variant).String(), nil
}

// isRepositoryDue returns true if a repository is eligible for polling.
func isRepositoryDue(repo *storage.BaseImageRepository, pollInterval time.Duration) bool {
	switch repo.GetStatus() {
	case storage.BaseImageRepository_CREATED:
		return true
	case storage.BaseImageRepository_READY, storage.BaseImageRepository_FAILED:
		lastPolled := repo.GetLastPolledAt()
		if lastPolled == nil {
			return true
		}
		return lastPolled.AsTime().Add(pollInterval).Before(time.Now())
	default:
		return false
	}
}
