import type { ReactNode } from 'react';
import { gql, useQuery } from '@apollo/client';
import { Flex } from '@patternfly/react-core';

import type { CompoundSearchFilterConfig } from 'Components/CompoundSearchFilter/types';
import useAnalytics, { WORKLOAD_CVE_FILTER_APPLIED } from 'hooks/useAnalytics';
import usePermissions from 'hooks/usePermissions';
import type { UseURLPaginationResult } from 'hooks/useURLPagination';
import type { UseURLSortResult } from 'hooks/useURLSort';
import type { ColumnConfigOverrides } from 'hooks/useManagedColumns';
import type { VulnerabilityState } from 'types/cve.proto';
import type { SearchFilter } from 'types/search';
import { createFilterTracker } from 'utils/analyticsEventTracking';
import { getHasSearchApplied } from 'utils/searchUtils';
import { ensureExhaustive } from 'utils/type.utils';

import type { DefaultFilters, QuerySearchFilter, WorkloadEntityTab } from '../../types';
import CVEsTableContainer from './CVEsTableContainer';
import DeploymentsTableContainer from './DeploymentsTableContainer';
import ImagesTableContainer from './ImagesTableContainer';
import AdvancedFiltersToolbar from '../../components/AdvancedFiltersToolbar';
import EntityTypeToggleGroup from '../../components/EntityTypeToggleGroup';
import useWorkloadCveViewContext from '../hooks/useWorkloadCveViewContext';
import type { defaultColumns as cveDefaultColumns } from '../Tables/WorkloadCVEOverviewTable';
import type { defaultColumns as imageDefaultColumns } from '../Tables/ImageOverviewTable';
import type { defaultColumns as deploymentDefaultColumns } from '../Tables/DeploymentOverviewTable';

function getSearchFilterEntityByTab(entityTab: WorkloadEntityTab): 'CVE' | 'Image' | 'Deployment' {
    switch (entityTab) {
        case 'CVE':
            return 'CVE';
        case 'Image':
            return 'Image';
        case 'Deployment':
            return 'Deployment';
        default:
            return ensureExhaustive(entityTab);
    }
}

// The entity toggle buttons no longer display counts, so only the count for the
// active entity tab is fetched (it is still needed to drive pagination). This
// avoids firing three expensive count aggregations on every page load.
export const imageCountQuery = gql`
    query getImageCount($query: String) {
        imageCount(query: $query)
    }
`;

export const deploymentCountQuery = gql`
    query getDeploymentCount($query: String) {
        deploymentCount(query: $query)
    }
`;

export const imageCVECountQuery = gql`
    query getImageCVECount($query: String) {
        imageCVECount(query: $query)
    }
`;

type VulnerabilitiesOverviewProps = {
    defaultFilters: DefaultFilters;
    searchFilter: SearchFilter;
    setSearchFilter: (searchFilter: SearchFilter) => void;
    querySearchFilter: QuerySearchFilter;
    searchFilterConfig: CompoundSearchFilterConfig;
    workloadCvesScopedQueryString: string;
    pagination: UseURLPaginationResult;
    sort: UseURLSortResult;
    currentVulnerabilityState: VulnerabilityState;
    isViewingWithCves: boolean;
    onWatchImage: (imageName: string) => void;
    onUnwatchImage: (imageName: string) => void;
    activeEntityTabKey: WorkloadEntityTab;
    onEntityTabChange: (entityTab: WorkloadEntityTab) => void;
    additionalToolbarItems: ReactNode;
    additionalHeaderItems: ReactNode;
    showDeferralUI: boolean;
    cveTableColumnOverrides: ColumnConfigOverrides<keyof typeof cveDefaultColumns>;
    imageTableColumnOverrides: ColumnConfigOverrides<keyof typeof imageDefaultColumns>;
    deploymentTableColumnOverrides: ColumnConfigOverrides<keyof typeof deploymentDefaultColumns>;
};

function VulnerabilitiesOverview({
    defaultFilters,
    searchFilter,
    setSearchFilter,
    querySearchFilter,
    searchFilterConfig,
    workloadCvesScopedQueryString,
    pagination,
    sort,
    currentVulnerabilityState,
    isViewingWithCves,
    onWatchImage,
    onUnwatchImage,
    activeEntityTabKey,
    onEntityTabChange,
    additionalToolbarItems,
    additionalHeaderItems,
    showDeferralUI,
    cveTableColumnOverrides,
    imageTableColumnOverrides,
    deploymentTableColumnOverrides,
}: VulnerabilitiesOverviewProps) {
    const { hasReadWriteAccess } = usePermissions();
    const hasWriteAccessForWatchedImage = hasReadWriteAccess('WatchedImage');

    const { analyticsTrack } = useAnalytics();
    const trackAppliedFilter = createFilterTracker(analyticsTrack);

    const { baseSearchFilter, overviewEntityTabs } = useWorkloadCveViewContext();

    const isFiltered = getHasSearchApplied(querySearchFilter);

    const defaultSearchFilterEntity = getSearchFilterEntityByTab(activeEntityTabKey);

    const clampPageToResolvedCount = (count: number) => {
        const lastValidPage = Math.max(1, Math.ceil(count / pagination.perPage));
        if (pagination.page > lastValidPage) {
            pagination.setPage(lastValidPage);
        }
    };

    const { data: cveCountData, loading: cveCountLoading } = useQuery<{ imageCVECount: number }>(
        imageCVECountQuery,
        {
            variables: { query: workloadCvesScopedQueryString },
            skip: activeEntityTabKey !== 'CVE',
            onCompleted: ({ imageCVECount }) => clampPageToResolvedCount(imageCVECount),
        }
    );
    const { data: imageCountData, loading: imageCountLoading } = useQuery<{ imageCount: number }>(
        imageCountQuery,
        {
            variables: { query: workloadCvesScopedQueryString },
            skip: activeEntityTabKey !== 'Image',
            onCompleted: ({ imageCount }) => clampPageToResolvedCount(imageCount),
        }
    );
    const { data: deploymentCountData, loading: deploymentCountLoading } = useQuery<{
        deploymentCount: number;
    }>(deploymentCountQuery, {
        variables: { query: workloadCvesScopedQueryString },
        skip: activeEntityTabKey !== 'Deployment',
        onCompleted: ({ deploymentCount }) => clampPageToResolvedCount(deploymentCount),
    });

    // Row count for the active entity tab only; drives pagination.
    const activeRowCount =
        activeEntityTabKey === 'CVE'
            ? (cveCountData?.imageCVECount ?? 0)
            : activeEntityTabKey === 'Image'
              ? (imageCountData?.imageCount ?? 0)
              : (deploymentCountData?.deploymentCount ?? 0);

    // Whether the active tab's count is still resolving; drives indeterminate pagination
    // so a slow (or stalled) count does not block paging through the already-loaded list.
    const activeRowCountPending =
        activeEntityTabKey === 'CVE'
            ? cveCountLoading
            : activeEntityTabKey === 'Image'
              ? imageCountLoading
              : deploymentCountLoading;

    const filterToolbar = (
        <AdvancedFiltersToolbar
            searchFilterConfig={searchFilterConfig}
            searchFilter={searchFilter}
            additionalContextFilter={{
                'Image CVE Count': isViewingWithCves ? '>0' : '0',
                ...baseSearchFilter,
            }}
            defaultFilters={defaultFilters}
            onFilterChange={(newFilter, searchPayload) => {
                setSearchFilter(newFilter);
                pagination.setPage(1);
                trackAppliedFilter(WORKLOAD_CVE_FILTER_APPLIED, searchPayload);
            }}
            includeCveSeverityFilters={isViewingWithCves}
            includeCveStatusFilters={isViewingWithCves}
            defaultSearchFilterEntity={defaultSearchFilterEntity}
        >
            {additionalToolbarItems}
        </AdvancedFiltersToolbar>
    );

    const entityToggleGroup = (
        <EntityTypeToggleGroup entityTabs={overviewEntityTabs} onChange={onEntityTabChange} />
    );

    return (
        <Flex direction={{ default: 'column' }} spaceItems={{ default: 'spaceItemsMd' }}>
            {additionalHeaderItems && (
                <Flex
                    direction={{ default: 'row' }}
                    alignItems={{ default: 'alignItemsCenter' }}
                    justifyContent={{ default: 'justifyContentSpaceBetween' }}
                >
                    {additionalHeaderItems}
                </Flex>
            )}
            {activeEntityTabKey === 'CVE' && (
                <CVEsTableContainer
                    searchFilter={searchFilter}
                    onFilterChange={setSearchFilter}
                    filterToolbar={filterToolbar}
                    entityToggleGroup={entityToggleGroup}
                    rowCount={activeRowCount}
                    rowCountPending={activeRowCountPending}
                    pagination={pagination}
                    sort={sort}
                    workloadCvesScopedQueryString={workloadCvesScopedQueryString}
                    isFiltered={isFiltered}
                    vulnerabilityState={currentVulnerabilityState}
                    showDeferralUI={showDeferralUI}
                    cveTableColumnOverrides={cveTableColumnOverrides}
                />
            )}
            {activeEntityTabKey === 'Image' && (
                <ImagesTableContainer
                    searchFilter={searchFilter}
                    onFilterChange={setSearchFilter}
                    filterToolbar={filterToolbar}
                    entityToggleGroup={entityToggleGroup}
                    rowCount={activeRowCount}
                    rowCountPending={activeRowCountPending}
                    sort={sort}
                    workloadCvesScopedQueryString={workloadCvesScopedQueryString}
                    isFiltered={isFiltered}
                    pagination={pagination}
                    hasWriteAccessForWatchedImage={hasWriteAccessForWatchedImage}
                    onWatchImage={onWatchImage}
                    onUnwatchImage={onUnwatchImage}
                    imageTableColumnOverrides={imageTableColumnOverrides}
                />
            )}
            {activeEntityTabKey === 'Deployment' && (
                <DeploymentsTableContainer
                    searchFilter={searchFilter}
                    onFilterChange={setSearchFilter}
                    filterToolbar={filterToolbar}
                    entityToggleGroup={entityToggleGroup}
                    rowCount={activeRowCount}
                    rowCountPending={activeRowCountPending}
                    pagination={pagination}
                    sort={sort}
                    workloadCvesScopedQueryString={workloadCvesScopedQueryString}
                    isFiltered={isFiltered}
                    deploymentTableColumnOverrides={deploymentTableColumnOverrides}
                />
            )}
        </Flex>
    );
}

export default VulnerabilitiesOverview;
