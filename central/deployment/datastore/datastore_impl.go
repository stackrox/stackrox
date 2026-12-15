package datastore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/deployment/cache"
	deploymentStore "github.com/stackrox/rox/central/deployment/datastore/internal/store"
	"github.com/stackrox/rox/central/deployment/views"
	"github.com/stackrox/rox/central/globaldb"
	imageDS "github.com/stackrox/rox/central/image/datastore"
	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	"github.com/stackrox/rox/central/metrics"
	nfDS "github.com/stackrox/rox/central/networkgraph/flow/datastore"
	platformmatcher "github.com/stackrox/rox/central/platform/matcher"
	pwDS "github.com/stackrox/rox/central/processbaseline/datastore"
	"github.com/stackrox/rox/central/ranking"
	riskDS "github.com/stackrox/rox/central/risk/datastore"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/errorhelpers"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/images/types"
	"github.com/stackrox/rox/pkg/images/utils"
	imageUtils "github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/process/filter"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	pkgSearch "github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/set"
)

var (
	deploymentsSAC = sac.ForResource(resources.Deployment)
)

type datastoreImpl struct {
	deploymentStore deploymentStore.Store

	images                 imageDS.DataStore
	imagesV2               imageV2DS.DataStore
	imageWorkloadHistory   workloadhistory.DataStore
	networkFlows           nfDS.ClusterDataStore
	baselines              pwDS.DataStore
	risks                  riskDS.DataStore
	deletedDeploymentCache cache.DeletedDeployments
	processFilter          filter.Filter

	keyedMutex *concurrency.KeyedMutex

	clusterRanker    *ranking.Ranker
	nsRanker         *ranking.Ranker
	deploymentRanker *ranking.Ranker
	platformMatcher  platformmatcher.PlatformMatcher
}

func newDatastoreImpl(
	storage deploymentStore.Store,
	images imageDS.DataStore,
	imagesV2 imageV2DS.DataStore,
	baselines pwDS.DataStore,
	networkFlows nfDS.ClusterDataStore,
	risks riskDS.DataStore,
	deletedDeploymentCache cache.DeletedDeployments,
	processFilter filter.Filter,
	clusterRanker *ranking.Ranker,
	nsRanker *ranking.Ranker,
	deploymentRanker *ranking.Ranker,
	platformMatcher platformmatcher.PlatformMatcher,
	imageWorkloadHistory workloadhistory.DataStore) *datastoreImpl {
	return &datastoreImpl{
		deploymentStore:        storage,
		images:                 images,
		imagesV2:               imagesV2,
		imageWorkloadHistory:   imageWorkloadHistory,
		baselines:              baselines,
		networkFlows:           networkFlows,
		risks:                  risks,
		keyedMutex:             concurrency.NewKeyedMutex(globaldb.DefaultDataStorePoolSize),
		deletedDeploymentCache: deletedDeploymentCache,
		processFilter:          processFilter,

		clusterRanker:    clusterRanker,
		nsRanker:         nsRanker,
		deploymentRanker: deploymentRanker,
		platformMatcher:  platformMatcher,
	}
}

func (ds *datastoreImpl) initializeRanker() {
	readCtx := sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS), sac.ResourceScopeKeys(resources.Deployment)))

	clusterScores := make(map[string]float32)
	nsScores := make(map[string]float32)
	// The store search function does not use select fields, only views do. Hence empty query is used in the walk below
	err := ds.deploymentStore.WalkByQuery(readCtx, pkgSearch.EmptyQuery(), func(deployment *storage.Deployment) error {
		riskScore := deployment.GetRiskScore()
		ds.deploymentRanker.Add(deployment.GetId(), riskScore)

		// TODO: ROX-6235: account for nodes in cluster risk
		// aggregate deployment risk scores to get cluster risk score
		clusterScores[deployment.GetClusterId()] += riskScore

		// aggregate deployment risk scores to obtain namespace risk score
		nsScores[deployment.GetNamespaceId()] += riskScore

		return nil
	})
	if err != nil {
		log.Errorf("unable to initialize deployment ranking: %v", err)
		return
	}

	if ds.nsRanker != nil {
		// update namespace risk scores
		for id, score := range nsScores {
			ds.nsRanker.Add(id, score)
		}
	} else {
		log.Warn("Not updating namespace risk scores, no ranker found")
	}

	if ds.clusterRanker != nil {
		// update cluster risk scores
		for id, score := range clusterScores {
			ds.clusterRanker.Add(id, score)
		}
	} else {
		log.Warn("Not updating cluster risk scores, no ranker found")
	}
}

func (ds *datastoreImpl) Search(ctx context.Context, q *v1.Query) ([]pkgSearch.Result, error) {
	return ds.deploymentStore.Search(ctx, q)
}

// Count returns the number of search results from the query
func (ds *datastoreImpl) Count(ctx context.Context, q *v1.Query) (int, error) {
	return ds.deploymentStore.Count(ctx, q)
}

func (ds *datastoreImpl) ListDeployment(ctx context.Context, id string) (*storage.ListDeployment, bool, error) {
	deployment, found, err := ds.deploymentStore.GetListDeployment(ctx, id)
	if err != nil || !found {
		return nil, false, err
	}

	if ok, err := deploymentsSAC.ReadAllowed(ctx, sac.KeyForNSScopedObj(deployment)...); err != nil || !ok {
		return nil, false, err
	}
	ds.updateListDeploymentPriority(deployment)
	return deployment, true, nil
}

func (ds *datastoreImpl) SearchListDeployments(ctx context.Context, q *v1.Query) ([]*storage.ListDeployment, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "SearchListDeployments")

	listDeployments, err := ds.deploymentStore.SearchListDeployments(ctx, q)
	if err != nil {
		return nil, err
	}

	ds.updateListDeploymentPriority(listDeployments...)
	return listDeployments, nil
}

// SearchDeployments
func (ds *datastoreImpl) SearchDeployments(ctx context.Context, q *v1.Query) ([]*v1.SearchResult, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "SearchDeployments")
	if q == nil {
		q = pkgSearch.EmptyQuery()
	}
	// Clone the query and add select fields for SearchResult construction
	clonedQuery := q.CloneVT()
	selectSelects := []*v1.QuerySelect{
		pkgSearch.NewQuerySelect(pkgSearch.DeploymentName).Proto(),
		pkgSearch.NewQuerySelect(pkgSearch.Cluster).Proto(),
		pkgSearch.NewQuerySelect(pkgSearch.Namespace).Proto(),
	}
	clonedQuery.Selects = append(clonedQuery.GetSelects(), selectSelects...)

	results, err := ds.deploymentStore.Search(ctx, clonedQuery)
	if err != nil {
		return nil, err
	}
	for i := range results {
		if results[i].FieldValues != nil {
			if nameVal, ok := results[i].FieldValues[strings.ToLower(pkgSearch.DeploymentName.String())]; ok {
				results[i].Name = nameVal
			}
		}
	}
	return pkgSearch.ResultsToSearchResultProtos(results, &DeploymentSearchResultConverter{}), nil
}

// SearchRawDeployments
func (ds *datastoreImpl) SearchRawDeployments(ctx context.Context, q *v1.Query) ([]*storage.Deployment, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "SearchRawDeployments")

	var deployments []*storage.Deployment
	err := ds.deploymentStore.WalkByQuery(ctx, q, func(deployment *storage.Deployment) error {
		deployments = append(deployments, deployment)
		return nil
	})
	if err != nil {
		return nil, err
	}

	ds.updateDeploymentPriority(deployments...)
	return deployments, nil
}

// GetDeployment
func (ds *datastoreImpl) GetDeployment(ctx context.Context, id string) (*storage.Deployment, bool, error) {
	deployment, found, err := ds.deploymentStore.Get(ctx, id)
	if err != nil || !found {
		return nil, false, err
	}

	if ok, err := deploymentsSAC.ReadAllowed(ctx, sac.KeyForNSScopedObj(deployment)...); err != nil || !ok {
		return nil, false, err
	}
	ds.updateDeploymentPriority(deployment)
	return deployment, true, nil
}

// DeploymentExists
func (ds *datastoreImpl) DeploymentExists(ctx context.Context, id string) (bool, error) {
	return ds.deploymentStore.Exists(ctx, id)
}

// GetDeployments
func (ds *datastoreImpl) GetDeployments(ctx context.Context, ids []string) ([]*storage.Deployment, error) {
	var deployments []*storage.Deployment
	var err error
	if ok, err := deploymentsSAC.ReadAllowed(ctx); err != nil {
		return nil, err
	} else if !ok {
		return ds.SearchRawDeployments(ctx, pkgSearch.NewQueryBuilder().AddDocIDs(ids...).ProtoQuery())
	}

	deployments, _, err = ds.deploymentStore.GetMany(ctx, ids)
	if err != nil {
		return nil, err
	}
	ds.updateDeploymentPriority(deployments...)
	return deployments, nil
}

// CountDeployments
func (ds *datastoreImpl) CountDeployments(ctx context.Context) (int, error) {
	if _, err := deploymentsSAC.ReadAllowed(ctx); err != nil {
		return 0, err
	}
	return ds.Count(ctx, pkgSearch.EmptyQuery())
}

func (ds *datastoreImpl) WalkByQuery(ctx context.Context, query *v1.Query, fn func(deployment *storage.Deployment) error) error {
	wrappedFn := func(deployment *storage.Deployment) error {
		ds.updateDeploymentPriority(deployment)
		return fn(deployment)
	}
	return ds.deploymentStore.WalkByQuery(ctx, query, wrappedFn)
}

// UpsertDeployment inserts a deployment into deploymentStore
func (ds *datastoreImpl) UpsertDeployment(ctx context.Context, deployment *storage.Deployment) error {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "UpsertDeployment")

	return ds.upsertDeployment(ctx, deployment)
}

func allImagesAreSpecifiedByDigest(d *storage.Deployment) bool {
	for _, c := range d.GetContainers() {
		if c.GetImage().GetId() == "" {
			return false
		}
	}
	return true
}

func isMissingImageID(c *storage.Container) bool {
	if features.FlattenImageData.Enabled() {
		return c.GetImage().GetId() == "" || c.GetImage().GetIdV2() == ""
	}
	return c.GetImage().GetId() == ""
}

func copyImageID(from, to *storage.Container) {
	if from.GetImage().GetId() == "" {
		return
	}
	if to.GetImage().GetName().GetFullName() != from.GetImage().GetName().GetFullName() {
		return
	}
	to.GetImage().Id = from.GetImage().GetId()
	if features.FlattenImageData.Enabled() {
		to.GetImage().IdV2 = utils.NewImageV2ID(to.GetImage().GetName(), to.GetImage().GetId())
	}
}

func (ds *datastoreImpl) mergeCronJobs(oldDeployment, deployment *storage.Deployment) {
	if oldDeployment == nil {
		return
	}
	oldContainersByName := make(map[string]*storage.Container, len(oldDeployment.GetContainers()))
	for _, c := range oldDeployment.GetContainers() {
		oldContainersByName[c.GetName()] = c
	}
	for _, container := range deployment.GetContainers() {
		if oldC, found := oldContainersByName[container.GetName()]; found && isMissingImageID(container) {
			copyImageID(oldC, container)
		}
	}
}

// upsertDeployment inserts a deployment into deploymentStore
func (ds *datastoreImpl) upsertDeployment(ctx context.Context, deployment *storage.Deployment) error {
	if ok, err := deploymentsSAC.WriteAllowed(ctx); err != nil {
		return err
	} else if !ok {
		return sac.ErrResourceAccessDenied
	}

	// Update deployment with latest risk score
	deployment.RiskScore = ds.deploymentRanker.GetScoreForID(deployment.GetId())

	needToMergeCronJobs := deployment.GetType() == kubernetes.CronJob && !allImagesAreSpecifiedByDigest(deployment)
	recordHistory := features.ImageWorkloadHistory.Enabled() && features.FlattenImageData.Enabled() && ds.imageWorkloadHistory != nil

	var oldDeployment *storage.Deployment
	var exists bool
	var removedAt time.Time
	err := ds.keyedMutex.DoStatusWithLock(deployment.GetId(), func() error {
		// Read the existing deployment at most once for CronJob merging and/or workload history.
		if recordHistory || needToMergeCronJobs {
			var getErr error
			oldDeployment, exists, getErr = ds.deploymentStore.Get(ctx, deployment.GetId())
			if getErr != nil {
				if needToMergeCronJobs {
					return errors.Wrapf(getErr, "error merging deployment %s", deployment.GetId())
				}
				log.Errorw("failed to read deployment before upsert", logging.String("deploymentId", deployment.GetId()), logging.Err(getErr))
				exists = false
			}
		}

		if needToMergeCronJobs {
			ds.mergeCronJobs(oldDeployment, deployment)
		}

		match, matchErr := ds.platformMatcher.MatchDeployment(deployment)
		if matchErr != nil {
			return matchErr
		}
		deployment.PlatformComponent = match

		if upsertErr := ds.deploymentStore.Upsert(ctx, deployment); upsertErr != nil {
			return errors.Wrapf(upsertErr, "inserting deployment '%s' to store", deployment.GetId())
		}
		removedAt = time.Now()
		return nil
	})
	if err != nil {
		return err
	}

	if recordHistory && exists {
		if removed := removedImageIDs(oldDeployment, deployment); len(removed) > 0 {
			if err := ds.imageWorkloadHistory.Upsert(ctx, buildWorkloadRecords(oldDeployment, removed, removedAt)...); err != nil {
				log.Errorw("failed to record image workload history", logging.String("deploymentId", deployment.GetId()), logging.Err(err))
			}
		}
	}
	return nil
}

// RemoveDeployment removes an alert from the deploymentStore
func (ds *datastoreImpl) RemoveDeployment(ctx context.Context, clusterID, id string) error {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "RemoveDeployment")

	if ok, err := deploymentsSAC.WriteAllowed(ctx); err != nil {
		return err
	} else if !ok {
		return sac.ErrResourceAccessDenied
	}
	// Dedupe the removed deployments. This can happen because Pods have many completion states
	// and we may receive multiple Remove calls. Marking up front also stops concurrent UpsertFlows
	// from writing flows for the deployment while it is being removed.
	if ds.deletedDeploymentCache != nil {
		if ds.deletedDeploymentCache.Contains(id) {
			return nil
		}
		ds.deletedDeploymentCache.Add(id)
	}
	// Though the filter is updated upon pod update,
	// We still want to ensure it is properly cleared when the deployment is deleted.
	ds.processFilter.Delete(id)

	errorList := errorhelpers.NewErrorList("deleting related objects of deployments")
	deleteRelatedCtx := sac.WithGlobalAccessScopeChecker(ctx,
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.NetworkGraph, resources.DeploymentExtension),
		))

	if err := ds.risks.RemoveRisk(deleteRelatedCtx, id, storage.RiskSubjectType_DEPLOYMENT); err != nil {
		errorList.AddError(err)
	}

	if err := ds.baselines.RemoveProcessBaselinesByDeployment(deleteRelatedCtx, id); err != nil {
		errorList.AddError(err)
	}

	// clusterID is nullable in the DB; guard against an empty value to avoid an error from flow store.
	if clusterID != "" {
		// A missing flow store must not block the delete, else deployments of a deleted cluster
		// could never be pruned.
		if flowStore, err := ds.networkFlows.GetFlowStore(deleteRelatedCtx, clusterID); err != nil {
			errorList.AddError(err)
		} else if err := flowStore.RemoveFlowsForDeployment(deleteRelatedCtx, id); err != nil {
			errorList.AddError(err)
		}
	}

	recordHistory := features.ImageWorkloadHistory.Enabled() && features.FlattenImageData.Enabled() && ds.imageWorkloadHistory != nil
	var oldDeployment *storage.Deployment
	var exists bool
	var removedAt time.Time

	// Delete should be last to ensure that the above is always cleaned up even in the case of crash.
	// Read oldDeployment under the same keyed lock immediately before Delete so the snapshot cannot race.
	err := ds.keyedMutex.DoStatusWithLock(id, func() error {
		if recordHistory {
			var getErr error
			oldDeployment, exists, getErr = ds.deploymentStore.Get(ctx, id)
			if getErr != nil {
				log.Errorw("failed to read deployment before delete", logging.String("deploymentId", id), logging.Err(getErr))
				exists = false
			}
		}
		if delErr := ds.deploymentStore.Delete(ctx, id); delErr != nil {
			return delErr
		}
		removedAt = time.Now()
		return nil
	})
	if err != nil {
		errorList.AddError(err)
	} else if recordHistory && exists {
		if imageIDs := imageIDsFromDeployment(oldDeployment).AsSlice(); len(imageIDs) > 0 {
			if err := ds.imageWorkloadHistory.Upsert(ctx, buildWorkloadRecords(oldDeployment, imageIDs, removedAt)...); err != nil {
				log.Errorw("failed to record image workload history", logging.String("deploymentId", id), logging.Err(err))
			}
		}
	}

	return errorList.ToError()
}

// TODO: ROX-30948 Make this return []*storage.ImageV2
func (ds *datastoreImpl) GetImagesForDeployment(ctx context.Context, deployment *storage.Deployment) ([]*storage.Image, error) {
	imageIDs := make([]string, 0, len(deployment.GetContainers()))
	for _, c := range deployment.GetContainers() {
		if features.FlattenImageData.Enabled() {
			if c.GetImage().GetIdV2() != "" {
				imageIDs = append(imageIDs, c.GetImage().GetIdV2())
			}
		} else {
			if c.GetImage().GetId() != "" {
				imageIDs = append(imageIDs, c.GetImage().GetId())
			}
		}
	}
	if features.FlattenImageData.Enabled() {
		imgs, err := ds.imagesV2.GetImagesBatch(ctx, imageIDs)
		if err != nil {
			return nil, err
		}
		// Join the images to the container indices
		imageMap := make(map[string]*storage.ImageV2)
		for _, i := range imgs {
			imageMap[i.GetId()] = i
		}
		images := make([]*storage.Image, 0, len(deployment.GetContainers()))
		for _, c := range deployment.GetContainers() {
			img, ok := imageMap[c.GetImage().GetIdV2()]
			if ok {
				images = append(images, imageUtils.ConvertToV1(img))
			} else {
				images = append(images, types.ToImage(c.GetImage()))
			}
		}
		return images, nil
	}
	imgs, err := ds.images.GetImagesBatch(ctx, imageIDs)
	if err != nil {
		return nil, err
	}
	// Join the images to the container indices
	imageMap := make(map[string]*storage.Image)
	for _, i := range imgs {
		imageMap[i.GetId()] = i
	}
	images := make([]*storage.Image, 0, len(deployment.GetContainers()))
	for _, c := range deployment.GetContainers() {
		img, ok := imageMap[c.GetImage().GetId()]
		if ok {
			images = append(images, img)
		} else {
			images = append(images, types.ToImage(c.GetImage()))
		}
	}
	return images, nil
}

func (ds *datastoreImpl) updateListDeploymentPriority(deployments ...*storage.ListDeployment) {
	for _, deployment := range deployments {
		deployment.Priority = ds.deploymentRanker.GetRankForID(deployment.GetId())
	}
}

func (ds *datastoreImpl) updateDeploymentPriority(deployments ...*storage.Deployment) {
	for _, deployment := range deployments {
		deployment.Priority = ds.deploymentRanker.GetRankForID(deployment.GetId())
	}
}

func (ds *datastoreImpl) GetDeploymentIDs(ctx context.Context) ([]string, error) {
	return ds.deploymentStore.GetIDs(ctx)
}

func (ds *datastoreImpl) GetContainerImageViews(ctx context.Context, q *v1.Query) ([]*views.ContainerImageView, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "GetContainerImageViews")
	return ds.deploymentStore.GetContainerImageViews(ctx, q)
}

func (ds *datastoreImpl) GetV2ImageIDsForDigests(ctx context.Context, digests []string) (map[string][]string, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "Deployment", "GetV2ImageIDsForDigests")
	return ds.deploymentStore.GetV2ImageIDsForDigests(ctx, digests)
}

type DeploymentSearchResultConverter struct{}

func (c *DeploymentSearchResultConverter) BuildName(result *pkgSearch.Result) string {
	return result.Name
}

func (c *DeploymentSearchResultConverter) BuildLocation(result *pkgSearch.Result) string {
	fv := result.FieldValues
	clusterName := fv[strings.ToLower(pkgSearch.Cluster.String())]
	namespace := fv[strings.ToLower(pkgSearch.Namespace.String())]

	if clusterName != "" && namespace != "" {
		return fmt.Sprintf("/%s/%s", clusterName, namespace)
	}
	return ""
}

func (c *DeploymentSearchResultConverter) GetCategory() v1.SearchCategory {
	return v1.SearchCategory_DEPLOYMENTS
}

func imageIDsFromDeployment(deployment *storage.Deployment) set.StringSet {
	ids := set.NewStringSet()
	for _, container := range deployment.GetContainers() {
		if imageID := container.GetImage().GetIdV2(); imageID != "" {
			ids.Add(imageID)
		}
	}
	return ids
}

func removedImageIDs(oldDeployment, newDeployment *storage.Deployment) []string {
	return imageIDsFromDeployment(oldDeployment).Difference(imageIDsFromDeployment(newDeployment)).AsSlice()
}

func buildWorkloadRecords(deployment *storage.Deployment, imageIDs []string, removedAt time.Time) []workloadhistory.Record {
	records := make([]workloadhistory.Record, 0, len(imageIDs))
	for _, imageID := range imageIDs {
		records = append(records, workloadhistory.Record{
			ImageIDV2:    imageID,
			WorkloadName: deployment.GetName(),
			WorkloadID:   deployment.GetId(),
			WorkloadType: deployment.GetType(),
			Namespace:    deployment.GetNamespace(),
			Cluster:      deployment.GetClusterName(),
			RemovedAt:    removedAt,
		})
	}
	return records
}
