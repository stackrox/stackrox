import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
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

import { severityTabValues } from '../../types';
import type {
    DefaultFilters,
    QuerySearchFilter,
    SeverityTab,
    WorkloadEntityTab,
} from '../../types';
import SeverityTabs from '../components/SeverityTabs';
import { useVulnMgmtEntityCounts, useVulnMgmtSeverityCounts } from './useVulnMgmtCounts';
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
    countsQueryString: string;
    useSeverityTabs: boolean;
    severityTab: SeverityTab;
    onSeverityTabChange: (severity: SeverityTab) => void;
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
    countsQueryString,
    useSeverityTabs,
    severityTab,
    onSeverityTabChange,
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

    const { counts: severityCounts } = useVulnMgmtSeverityCounts(countsQueryString);

    // Image and deployment counts are considerably more expensive than the CVE
    // counts. Request them after the first paint so the tabs and table render
    // without waiting for them.
    const [entityCountsEnabled, setEntityCountsEnabled] = useState(false);
    useEffect(() => {
        const timer = setTimeout(() => setEntityCountsEnabled(true), 2000);
        return () => clearTimeout(timer);
    }, []);
    const { imageCount, deploymentCount } = useVulnMgmtEntityCounts(
        countsQueryString,
        entityCountsEnabled
    );

    // The all-severity CVE count is the sum of the per-severity counts. Only
    // surface it once every severity count has arrived so the total is never
    // shown partially computed.
    const cveCount = severityTabValues.every((severity) => severityCounts[severity] !== undefined)
        ? severityTabValues.reduce((total, severity) => total + (severityCounts[severity] ?? 0), 0)
        : undefined;

    const entityCounts: Partial<Record<WorkloadEntityTab, number>> = {
        CVE: cveCount,
        Image: imageCount,
        Deployment: deploymentCount,
    };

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
            includeCveSeverityFilters={isViewingWithCves && !useSeverityTabs}
            includeCveStatusFilters={isViewingWithCves}
            defaultSearchFilterEntity={defaultSearchFilterEntity}
        >
            {additionalToolbarItems}
        </AdvancedFiltersToolbar>
    );

    const entityToggleGroup = (
        <EntityTypeToggleGroup
            entityTabs={overviewEntityTabs}
            entityCounts={entityCounts}
            onChange={onEntityTabChange}
        />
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
            {useSeverityTabs && (
                <SeverityTabs
                    activeKey={severityTab}
                    counts={severityCounts}
                    onChange={onSeverityTabChange}
                />
            )}
            {activeEntityTabKey === 'CVE' && (
                <CVEsTableContainer
                    searchFilter={searchFilter}
                    onFilterChange={setSearchFilter}
                    filterToolbar={filterToolbar}
                    entityToggleGroup={entityToggleGroup}
                    rowCount={entityCounts.CVE ?? 0}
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
                    rowCount={entityCounts.Image ?? 0}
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
                    rowCount={entityCounts.Deployment ?? 0}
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
