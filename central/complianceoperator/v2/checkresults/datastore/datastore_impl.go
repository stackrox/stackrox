package datastore

import (
	"context"
	"fmt"
	"time"

	"github.com/pkg/errors"
	store "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/store/postgres"
	"github.com/stackrox/rox/central/metrics"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
	"github.com/stackrox/rox/pkg/search/postgres/aggregatefunc"
	"github.com/stackrox/rox/pkg/sliceutils"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	complianceSAC = sac.ForResource(resources.Compliance)
)

const (
	lastStartedTimestampColumnName = "laststartedtime"
	scanRefIDColumnName            = "scanrefid"
)

type datastoreImpl struct {
	store store.Store
	db    postgres.DB

	// keyFence prevents UpsertResult from racing MarkScanChecksStale.
	keyFence concurrency.KeyFence
}

// UpsertResult stores a result received from sensor. If enabling the use of this method from a
// service, the creation of the `ScanRefID` must be accounted for. In reality this method should only
// be used by the pipeline as this is a compliance operator object we are storing.
func (d *datastoreImpl) UpsertResult(ctx context.Context, result *storage.ComplianceOperatorCheckResultV2) error {
	if ok, err := complianceSAC.WriteAllowed(ctx); err != nil {
		return err
	} else if !ok {
		return sac.ErrResourceAccessDenied
	}

	// TODO (ROX-20573): populate the standard and control from the rule so that lookup only happens
	// one time on insert and not everytime we pull the results.

	return d.keyFence.DoStatusWithLock(concurrency.DiscreteKeySet([]byte(result.GetId())), func() error {
		if !features.ComplianceSurfaceStaleData.Enabled() {
			return d.store.Upsert(ctx, result)
		}

		existing, _, err := d.store.Get(ctx, result.GetId())
		if err != nil {
			return errors.Wrap(err, "looking up existing compliance check result to evaluate freshness")
		}

		// If this is the first time we've seen a check result, it's CURRENT as long as its timestamp is set
		if existing == nil {
			if result.GetLastStartedTime() != nil {
				result.DataFreshness = storage.ComplianceOperatorCheckResultV2_CURRENT
			}
			return d.store.Upsert(ctx, result)
		}

		// Ignore if we have already stored a newer version of the incoming result (out-of-order delivery)
		isOlder := existing.GetLastStartedTime().AsTime().After(result.GetLastStartedTime().AsTime())
		if isOlder {
			return nil
		}

		// Set freshness to either CURRENT if the received result is newer than the stored one,
		// otherwise keep the previous value.
		isNewer := existing.GetLastStartedTime().AsTime().Before(result.GetLastStartedTime().AsTime())
		if isNewer {
			result.DataFreshness = storage.ComplianceOperatorCheckResultV2_CURRENT
		} else {
			result.DataFreshness = existing.GetDataFreshness()
		}

		return d.store.Upsert(ctx, result)
	})
}

// DeleteResult removes a result from the database
func (d *datastoreImpl) DeleteResult(ctx context.Context, id string) error {
	if ok, err := complianceSAC.WriteAllowed(ctx); err != nil {
		return err
	} else if !ok {
		return sac.ErrResourceAccessDenied
	}
	return d.store.Delete(ctx, id)
}

// SearchComplianceCheckResults retrieves the scan results specified by query
func (d *datastoreImpl) SearchComplianceCheckResults(ctx context.Context, query *v1.Query) ([]*storage.ComplianceOperatorCheckResultV2, error) {
	return d.store.GetByQuery(ctx, query)
}

// GetComplianceCheckResult returns the instance of the result specified by ID
func (d *datastoreImpl) GetComplianceCheckResult(ctx context.Context, complianceResultID string) (*storage.ComplianceOperatorCheckResultV2, bool, error) {
	return d.store.Get(ctx, complianceResultID)
}

// ComplianceCheckResultStats retrieves the scan results stats specified by query for the scan configuration
func (d *datastoreImpl) ComplianceCheckResultStats(ctx context.Context, query *v1.Query) ([]*ResourceResultCountByClusterScan, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "ComplianceOperatorCheckResultV2", "ComplianceCheckResultStats")

	cloned := query.CloneVT()
	cloned.Selects = []*v1.QuerySelect{
		search.NewQuerySelect(search.ClusterID).Proto(),
		search.NewQuerySelect(search.Cluster).Proto(),
		search.NewQuerySelect(search.ComplianceOperatorScanConfigName).Proto(),
	}
	cloned.GroupBy = &v1.QueryGroupBy{
		Fields: []string{
			search.ClusterID.String(),
			search.Cluster.String(),
			search.ComplianceOperatorScanConfigName.String(),
		},
	}

	if cloned.GetPagination() == nil {
		cloned.Pagination = &v1.QueryPagination{}
	}
	if cloned.GetPagination().GetSortOptions() == nil {
		cloned.Pagination.SortOptions = []*v1.QuerySortOption{
			{
				Field: search.ComplianceOperatorScanConfigName.String(),
			},
			{
				Field: search.ClusterID.String(),
			},
			{
				Field: search.Cluster.String(),
			},
		}
	}

	countQuery := d.withCountByResultSelectQuery(cloned, search.ClusterID)
	var countResults []*ResourceResultCountByClusterScan
	err := pgSearch.RunSelectRequestForSchemaFn[ResourceResultCountByClusterScan](ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, countQuery, func(r *ResourceResultCountByClusterScan) error {
		countResults = append(countResults, r)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return countResults, nil
}

// ComplianceProfileResultStats retrieves the profile result stats specified by query
func (d *datastoreImpl) ComplianceProfileResultStats(ctx context.Context, query *v1.Query) ([]*ResourceResultCountByProfile, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "ComplianceOperatorCheckResultV2", "ComplianceProfileResultStats")

	cloned := query.CloneVT()
	cloned.Selects = []*v1.QuerySelect{
		search.NewQuerySelect(search.ComplianceOperatorProfileName).Proto(),
	}
	cloned.GroupBy = &v1.QueryGroupBy{
		Fields: []string{
			search.ComplianceOperatorProfileName.String(),
		},
	}

	if cloned.GetPagination() == nil {
		cloned.Pagination = &v1.QueryPagination{}
	}
	if cloned.GetPagination().GetSortOptions() == nil {
		cloned.Pagination.SortOptions = []*v1.QuerySortOption{
			{
				Field: search.ComplianceOperatorProfileName.String(),
			},
		}
	}

	countQuery := d.withStaleCountSelectQuery(d.withCountByResultSelectQuery(cloned, search.ComplianceOperatorProfileName), search.ComplianceOperatorProfileName)
	// Count distinct clusters with any stale result per profile for the stale-data banner.
	countQuery.Selects = append(countQuery.Selects,
		search.NewQuerySelect(search.ClusterID).
			AggrFunc(aggregatefunc.Count).
			Distinct().
			Filter(search.ComplianceStaleClusterCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckDataFreshness,
						storage.ComplianceOperatorCheckResultV2_STALE.String(),
					).ProtoQuery(),
			).Proto(),
	)
	var countResults []*ResourceResultCountByProfile
	err := pgSearch.RunSelectRequestForSchemaFn[ResourceResultCountByProfile](ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, countQuery, func(r *ResourceResultCountByProfile) error {
		countResults = append(countResults, r)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return countResults, nil
}

// ComplianceProfileResults retrieves the profile results specified by query
func (d *datastoreImpl) ComplianceProfileResults(ctx context.Context, query *v1.Query) ([]*ResourceResultsByProfile, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "ComplianceOperatorCheckResultV2", "ComplianceProfileResultStats")

	cloned := query.CloneVT()
	cloned.Selects = []*v1.QuerySelect{
		search.NewQuerySelect(search.ComplianceOperatorProfileName).Proto(),
		search.NewQuerySelect(search.ComplianceOperatorCheckName).Proto(),
		search.NewQuerySelect(search.ComplianceOperatorCheckRationale).Proto(),
		search.NewQuerySelect(search.ComplianceOperatorRuleName).Proto(),
	}
	cloned.GroupBy = &v1.QueryGroupBy{
		Fields: []string{
			search.ComplianceOperatorProfileName.String(),
			search.ComplianceOperatorCheckName.String(),
			search.ComplianceOperatorCheckRationale.String(),
			search.ComplianceOperatorRuleName.String(),
		},
	}

	if cloned.GetPagination() == nil {
		cloned.Pagination = &v1.QueryPagination{}
	}
	if cloned.GetPagination().GetSortOptions() == nil {
		cloned.Pagination.SortOptions = []*v1.QuerySortOption{
			{
				Field: search.ComplianceOperatorProfileName.String(),
			},
			{
				Field: search.ComplianceOperatorCheckName.String(),
			},
			{
				Field: search.ComplianceOperatorCheckRationale.String(),
			},
			{
				Field: search.ComplianceOperatorRuleName.String(),
			},
		}
	}

	countQuery := d.withFreshnessCountSelectQuery(d.withCountByResultSelectQuery(cloned, search.ComplianceOperatorProfileName), search.ComplianceOperatorProfileName)
	var results []*ResourceResultsByProfile
	err := pgSearch.RunSelectRequestForSchemaFn[ResourceResultsByProfile](ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, countQuery, func(r *ResourceResultsByProfile) error {
		results = append(results, r)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return results, nil
}

// ComplianceClusterStats retrieves the scan result stats specified by query for the clusters
func (d *datastoreImpl) ComplianceClusterStats(ctx context.Context, query *v1.Query) ([]*ResultStatusCountByCluster, error) {
	defer metrics.SetDatastoreFunctionDuration(time.Now(), "ComplianceOperatorCheckResultV2", "ComplianceClusterStats")

	cloned := query.CloneVT()
	cloned.Selects = []*v1.QuerySelect{
		search.NewQuerySelect(search.ClusterID).Proto(),
		search.NewQuerySelect(search.Cluster).Proto(),
		search.NewQuerySelect(search.ComplianceOperatorScanLastExecutedTime).
			AggrFunc(aggregatefunc.Max).Proto(),
	}
	cloned.GroupBy = &v1.QueryGroupBy{
		Fields: []string{
			search.ClusterID.String(),
			search.Cluster.String(),
		},
	}

	if cloned.GetPagination() == nil {
		cloned.Pagination = &v1.QueryPagination{}
	}
	if cloned.GetPagination().GetSortOptions() == nil {
		cloned.Pagination.SortOptions = []*v1.QuerySortOption{
			{
				Field: search.ClusterID.String(),
			},
			{
				Field: search.Cluster.String(),
			},
		}
	}

	countQuery := d.withFreshnessCountSelectQuery(d.withCountByResultSelectQuery(cloned, search.ClusterID), search.ClusterID)
	var countResults []*ResultStatusCountByCluster
	err := pgSearch.RunSelectRequestForSchemaFn[ResultStatusCountByCluster](ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, countQuery, func(r *ResultStatusCountByCluster) error {
		countResults = append(countResults, r)
		return nil
	})
	if err != nil {
		return nil, errors.Wrap(err, "unable to retrieve data")
	}

	return countResults, nil
}

// CountByField retrieves the distinct scan result counts specified by query based on specified search field
func (d *datastoreImpl) CountByField(ctx context.Context, query *v1.Query, field search.FieldLabel) (int, error) {

	switch field {
	case search.ClusterID:
		return d.countByCluster(ctx, query, field)
	case search.ComplianceOperatorProfileName:
		return d.countByProfile(ctx, query)
	case search.ComplianceOperatorCheckName:
		return d.countByCheck(ctx, query)
	case search.ComplianceOperatorScanConfigName:
		return d.countByConfiguration(ctx, query)
	}

	return 0, errors.Errorf("Unable to group result counts by %q", field)
}

func (d *datastoreImpl) WalkByQuery(ctx context.Context, query *v1.Query, fn func(result *storage.ComplianceOperatorCheckResultV2) error) error {
	wrappedFn := func(checkResult *storage.ComplianceOperatorCheckResultV2) error {
		return fn(checkResult)
	}
	return d.store.WalkByQuery(ctx, query, wrappedFn)
}

func (d *datastoreImpl) countByCluster(ctx context.Context, query *v1.Query, field search.FieldLabel) (int, error) {
	return pgSearch.RunDistinctCountForSchema(ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, query, search.ClusterID)
}

func (d *datastoreImpl) countByProfile(ctx context.Context, query *v1.Query) (int, error) {
	return pgSearch.RunDistinctCountForSchema(ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, query, search.ComplianceOperatorProfileName)
}

func (d *datastoreImpl) countByCheck(ctx context.Context, query *v1.Query) (int, error) {
	return pgSearch.RunDistinctCountForSchema(ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, query, search.ComplianceOperatorCheckName)
}

func (d *datastoreImpl) countByConfiguration(ctx context.Context, query *v1.Query) (int, error) {
	return pgSearch.RunDistinctCountForSchema(ctx, d.db, schema.ComplianceOperatorCheckResultV2Schema, query, search.ComplianceOperatorScanConfigName)
}

func (d *datastoreImpl) CountCheckResults(ctx context.Context, q *v1.Query) (int, error) {
	return d.store.Count(ctx, q)
}

func (d *datastoreImpl) CountChecksForRun(ctx context.Context, clusterID, scanRefID string, started time.Time) (int, error) {
	if !complianceSAC.ScopeChecker(ctx, storage.Access_READ_ACCESS).IsAllowed(sac.ClusterScopeKey(clusterID)) {
		return 0, sac.ErrResourceAccessDenied
	}
	var count int
	err := d.db.QueryRow(ctx, `SELECT count(*) FROM compliance_operator_check_result_v2
		WHERE clusterid = $1 AND scanrefid = $2 AND laststartedtime = $3`, clusterID, scanRefID, started.UTC()).Scan(&count)
	return count, err
}

func (d *datastoreImpl) DeleteResultsByCluster(ctx context.Context, clusterID string) error {
	query := search.NewQueryBuilder().AddStrings(search.ClusterID, clusterID).ProtoQuery()
	return d.store.DeleteByQuery(ctx, query)
}

func (d *datastoreImpl) DeleteResultsByScanConfigAndCluster(ctx context.Context, scanConfigName string, clusterIDs []string) error {
	if scanConfigName == "" || len(clusterIDs) == 0 {
		return nil
	}

	query := search.NewQueryBuilder().AddExactMatches(search.ComplianceOperatorScanConfigName, scanConfigName).AddExactMatches(search.ClusterID, clusterIDs...).ProtoQuery()
	return d.store.DeleteByQuery(ctx, query)
}

func (d *datastoreImpl) DeleteResultsByScans(ctx context.Context, scanRefIds []string) error {
	if len(scanRefIds) == 0 {
		return nil
	}

	query := search.NewQueryBuilder().AddExactMatches(search.ComplianceOperatorScanRef, scanRefIds...).ProtoQuery()
	return d.store.DeleteByQuery(ctx, query)
}

func (d *datastoreImpl) withCountByResultSelectQuery(q *v1.Query, countOn search.FieldLabel) *v1.Query {
	cloned := q.CloneVT()
	cloned.Selects = append(cloned.Selects,
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.CompliancePassCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_PASS.String(),
					).ProtoQuery(),
			).Proto(),
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceFailCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_FAIL.String(),
					).ProtoQuery(),
			).Proto(),
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceErrorCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_ERROR.String(),
					).ProtoQuery(),
			).Proto(),
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceInfoCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_INFO.String(),
					).ProtoQuery(),
			).Proto(),
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceManualCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_MANUAL.String(),
					).ProtoQuery(),
			).Proto(),
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceNotApplicableCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_NOT_APPLICABLE.String(),
					).ProtoQuery(),
			).Proto(),
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceInconsistentCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckStatus,
						storage.ComplianceOperatorCheckResultV2_INCONSISTENT.String(),
					).ProtoQuery(),
			).Proto(),
	)
	return cloned
}

// withStaleCountSelectQuery appends the stale check-count select. The per-profile
// banner needs only this count, not the current one.
func (d *datastoreImpl) withStaleCountSelectQuery(q *v1.Query, countOn search.FieldLabel) *v1.Query {
	cloned := q.CloneVT()
	cloned.Selects = append(cloned.Selects,
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceStaleCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckDataFreshness,
						storage.ComplianceOperatorCheckResultV2_STALE.String(),
					).ProtoQuery(),
			).Proto(),
	)
	return cloned
}

// withFreshnessCountSelectQuery appends current/stale check-count selects, for the
// per-check and per-cluster rollups that need both counts.
func (d *datastoreImpl) withFreshnessCountSelectQuery(q *v1.Query, countOn search.FieldLabel) *v1.Query {
	cloned := d.withStaleCountSelectQuery(q, countOn)
	cloned.Selects = append(cloned.Selects,
		search.NewQuerySelect(countOn).
			AggrFunc(aggregatefunc.Count).
			Filter(search.ComplianceCurrentCount.Alias(),
				search.NewQueryBuilder().
					AddExactMatches(
						search.ComplianceOperatorCheckDataFreshness,
						storage.ComplianceOperatorCheckResultV2_CURRENT.String(),
					).ProtoQuery(),
			).Proto(),
	)
	return cloned
}

func (d *datastoreImpl) DeleteOldResults(ctx context.Context, lastStartedTimestamp *timestamppb.Timestamp, scanRefID string, includeCurrent bool) error {
	if scanRefID == "" || lastStartedTimestamp == nil {
		return nil
	}
	if err := lastStartedTimestamp.CheckValid(); err != nil {
		return err
	}
	deleteFmt := "DELETE FROM %s WHERE %s = $1 AND (%s < $2 OR %s IS NULL)"
	if includeCurrent {
		deleteFmt = "DELETE FROM %s WHERE %s = $1 AND (%s <= $2 OR %s IS NULL)"
	}
	deleteStmt := fmt.Sprintf(deleteFmt,
		schema.ComplianceOperatorCheckResultV2TableName,
		scanRefIDColumnName,
		lastStartedTimestampColumnName,
		lastStartedTimestampColumnName,
	)
	_, err := d.db.Exec(ctx, deleteStmt, scanRefID, protocompat.NilOrTime(lastStartedTimestamp))
	return err
}

// freshnessUpdateBatchSize bounds how many changed results are re-serialized and upserted per
// UpsertMany call, so a large update does not issue one oversized write.
const freshnessUpdateBatchSize = 1000

// MarkScanChecksStale marks STALE the check results (from the scan specified via scanRefID) whose
// LastStartedTime predates olderThan.
func (d *datastoreImpl) MarkScanChecksStale(ctx context.Context, scanRefID string, olderThan time.Time) (int64, error) {
	return d.markStaleOlderThan(ctx, search.ComplianceOperatorScanRef, scanRefID, olderThan, nil,
		"marking prior compliance check results stale")
}

// MarkScanChecksStaleByConfig marks STALE the check results (of the scan configuration specified
// via scanConfigName) whose LastStartedTime predates olderThan. It mirrors MarkScanChecksStale but
// is keyed by the scan configuration name, which the time-driven freshness sweeper derives from the
// configuration's schedule.
func (d *datastoreImpl) MarkScanChecksStaleByConfig(ctx context.Context, scanConfigName string, olderThan time.Time) (int64, error) {
	return d.markStaleOlderThan(ctx, search.ComplianceOperatorScanConfigName, scanConfigName, olderThan,
		func(result *storage.ComplianceOperatorCheckResultV2) bool {
			// Guard against a config relabel (scanRefID is stable, but the config name is not) between
			// the read and the fenced re-read: only stale rows that still belong to this configuration,
			// so we never apply the wrong config's cutoff.
			return result.GetScanConfigName() == scanConfigName
		},
		"marking stale compliance check results by scan configuration")
}

// markStaleOlderThan marks STALE the non-stale check results matched by (queryField == targetValue) whose
// LastStartedTime predates olderThan. belongs, when non-nil, is an extra membership guard applied to
// every candidate (both at the initial read and under the fenced re-read); pass nil when the keyed
// field cannot change for a row.
func (d *datastoreImpl) markStaleOlderThan(ctx context.Context, queryField search.FieldLabel, targetValue string, olderThan time.Time, belongs func(*storage.ComplianceOperatorCheckResultV2) bool, errMsg string) (int64, error) {
	if ok, err := complianceSAC.WriteAllowed(ctx); err != nil {
		return 0, err
	} else if !ok {
		return 0, sac.ErrResourceAccessDenied
	}
	if targetValue == "" {
		return 0, nil
	}

	// Narrow the candidates at the DB so markStale does not read and deserialize results that the
	// predicate would reject anyway: skip rows that are already STALE, and rows whose LastStartedTime
	// is not older than olderThan.
	//
	// The search DSL formats timestamps with second granularity (see sqlTimeStampFormat), so pushing olderThan down
	// verbatim could drop a row whose sub-second LastStartedTime is still before olderThan (under-selection). We round
	// the upper bound up to the next whole second to guarantee the DB returns a superset, then the predicate re-checks
	// every candidate in Go with full precision.
	upperBound := olderThan.Truncate(time.Second).Add(time.Second)
	query := search.NewQueryBuilder().
		AddExactMatches(queryField, targetValue).
		AddStrings(search.ComplianceOperatorCheckDataFreshness,
			search.NegateQueryString(search.ExactMatchString(storage.ComplianceOperatorCheckResultV2_STALE.String()))).
		AddTimeRangeField(search.ComplianceOperatorCheckLastStartedTime, time.Unix(0, 0), upperBound).
		ProtoQuery()

	return d.markStale(ctx, query, func(result *storage.ComplianceOperatorCheckResultV2) bool {
		if belongs != nil && !belongs(result) {
			return false
		}
		started := result.GetLastStartedTime()
		return started != nil && started.AsTime().Before(olderThan)
	}, errMsg)
}

// markStale performs a read-modify-upsert that flips to STALE every result matched by query for
// which shouldStale reports true. Results for which shouldStale is false are left untouched.
func (d *datastoreImpl) markStale(ctx context.Context, query *v1.Query, shouldStale func(*storage.ComplianceOperatorCheckResultV2) bool, errMsg string) (int64, error) {
	// Collect IDs during the read, upsert after it completes (upserting inside the callback would
	// need a second connection, risking a deadlock)
	var candidateIDs []string
	err := d.store.GetByQueryFn(ctx, query, func(result *storage.ComplianceOperatorCheckResultV2) error {
		if shouldStale(result) {
			candidateIDs = append(candidateIDs, result.GetId())
		}
		return nil
	})
	if err != nil {
		return 0, errors.Wrap(err, errMsg)
	}

	var updated int64
	for start := 0; start < len(candidateIDs); start += freshnessUpdateBatchSize {
		end := min(start+freshnessUpdateBatchSize, len(candidateIDs))
		batchIDs := candidateIDs[start:end]

		keys := sliceutils.Map(batchIDs, func(id string) []byte { return []byte(id) })

		// Re-read and upsert under the key fence: freshness lives in the serialized proto, so the
		// whole row is rewritten. Ingest takes the same fence, so the re-read sees any concurrent
		// write and we never revert a newer result to an older snapshot.
		err := d.keyFence.DoStatusWithLock(concurrency.DiscreteKeySet(keys...), func() error {
			results, _, err := d.store.GetMany(ctx, batchIDs)
			if err != nil {
				return err
			}
			changed := results[:0]
			for _, result := range results {
				if !shouldStale(result) {
					continue
				}
				result.DataFreshness = storage.ComplianceOperatorCheckResultV2_STALE
				changed = append(changed, result)
			}
			if len(changed) == 0 {
				return nil
			}
			if err := d.store.UpsertMany(ctx, changed); err != nil {
				return err
			}
			updated += int64(len(changed))
			return nil
		})
		if err != nil {
			return updated, errors.Wrap(err, errMsg)
		}
	}
	return updated, nil
}
