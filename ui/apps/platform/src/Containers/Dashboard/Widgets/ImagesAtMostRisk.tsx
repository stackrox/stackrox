import { Link, useLocation } from 'react-router-dom-v5-compat';
import { gql, useQuery } from '@apollo/client';
import {
    Flex,
    FlexItem,
    Form,
    FormGroup,
    Title,
    ToggleGroup,
    ToggleGroupItem,
} from '@patternfly/react-core';
import isEqual from 'lodash/isEqual';

import {
    vulnManagementImagesPath,
    vulnManagementPath,
    vulnerabilitiesAllImagesPath,
} from 'routePaths';
import { getWorkloadEntityPagePath } from 'Containers/Vulnerabilities/utils/searchUtils';
import useFeatureFlags from 'hooks/useFeatureFlags';
import useIsRouteEnabled from 'hooks/useIsRouteEnabled';
import useURLSearch from 'hooks/useURLSearch';
import useWidgetConfig from 'hooks/useWidgetConfig';
import type { SearchFilter } from 'types/search';
import { getQueryString } from 'utils/queryStringUtils';
import {
    getRequestQueryStringForSearchFilter,
    searchValueAsArray,
    wrapInQuotes,
} from 'utils/searchUtils';
import WidgetCard from 'Components/PatternFly/WidgetCard';

import ImagesAtMostRiskTable from './ImagesAtMostRiskTable';
import type { CveStatusOption, ImageData } from './ImagesAtMostRiskTable';
import isResourceScoped from '../utils';
import NoDataEmptyState from './NoDataEmptyState';
import WidgetOptionsMenu from './WidgetOptionsMenu';
import WidgetOptionsResetButton from './WidgetOptionsResetButton';

function getTitle(searchFilter: SearchFilter, imageStatusOption: ImageStatusOption) {
    return imageStatusOption === 'Active' || isResourceScoped(searchFilter)
        ? 'Active images at most risk'
        : 'Images at most risk';
}

function getViewAllLink(
    searchFilter: SearchFilter,
    { cveStatus }: Config,
    useVulnerabilityResults: boolean
) {
    if (useVulnerabilityResults) {
        // Match the widget columns explicitly so VM 2.0 saved default filters do not apply.
        // VM 2.0 has no visible filter for Active images, so image status is not carried.
        const queryString = getQueryString(
            {
                vulnerabilityState: 'OBSERVED',
                entityTab: 'Image',
                s: {
                    Cluster: searchValueAsArray(searchFilter.Cluster).map(wrapInQuotes),
                    'Namespace ID': searchValueAsArray(searchFilter['Namespace ID']).map(
                        wrapInQuotes
                    ),
                    Severity: ['Critical', 'Important'],
                    ...(cveStatus === 'Fixable' ? { Fixable: ['Fixable'] } : {}),
                },
            },
            { encode: true }
        );
        return `${vulnerabilitiesAllImagesPath}${queryString}`;
    }

    const queryString = getQueryString({
        s: searchFilter,
        sort: [{ id: 'Image Risk Priority', desc: 'false' }],
    });
    return `${vulnManagementImagesPath}${queryString}`;
}

function getResultsImageLink(id: string) {
    const imagePath = getWorkloadEntityPagePath('Image', id, 'OBSERVED', {
        detailsTab: 'Vulnerabilities',
    });
    return `${vulnerabilitiesAllImagesPath}/${imagePath}`;
}

function getLegacyImageLink(id: string) {
    return `${vulnManagementPath}/image/${id}#image-findings`;
}

export const imagesAtMostRiskQuery = gql`
    query getImagesAtMostRisk($query: String) {
        images(
            query: $query
            pagination: { limit: 6, sortOption: { field: "Image Risk Priority", reversed: false } }
        ) {
            id
            name {
                remote
                fullName
            }
            priority
            imageVulnerabilityCounter {
                important {
                    total
                    fixable
                }
                critical {
                    total
                    fixable
                }
            }
        }
    }
`;

// If no resource scope is applied and the user selects "Active images" only, we
// can use the wildcard query `Namespace:*` to return images part of any namespace i.e. active
function getQueryVariables(searchFilter: SearchFilter, statusOption: ImageStatusOption) {
    const query =
        statusOption === 'Active' && !isResourceScoped(searchFilter)
            ? 'Namespace:*'
            : getRequestQueryStringForSearchFilter(searchFilter);
    return { query };
}

const fieldIdPrefix = 'images-at-most-risk';

type ImageStatusOption = 'Active' | 'All';

type Config = {
    cveStatus: CveStatusOption;
    imageStatus: ImageStatusOption;
};

const defaultConfig: Config = {
    cveStatus: 'Fixable',
    imageStatus: 'All',
};

function ImagesAtMostRisk() {
    const { searchFilter } = useURLSearch();
    const { pathname } = useLocation();
    const { isFeatureFlagEnabled } = useFeatureFlags();
    const isRouteEnabled = useIsRouteEnabled();
    // Legacy navigation restores VM 1.0, so keep linking there when it is enabled.
    const isLegacyNavEnabled = isFeatureFlagEnabled('ROX_VULN_MGMT_LEGACY_NAV');
    const useVulnerabilityResults = !isLegacyNavEnabled;
    const canOpenImageLinks = isRouteEnabled(
        useVulnerabilityResults ? 'vulnerabilities/all-images' : 'vulnerability-management'
    );
    const getImageLink = useVulnerabilityResults ? getResultsImageLink : getLegacyImageLink;
    const viewAllLabel = useVulnerabilityResults ? 'View all vulnerable images' : 'View all';

    const [config, updateConfig] = useWidgetConfig<Config>(
        'ImagesAtMostRisk',
        pathname,
        defaultConfig
    );
    const { cveStatus, imageStatus } = config;

    const variables = getQueryVariables(searchFilter, imageStatus);
    const { data, previousData, loading, error } = useQuery<ImageData>(imagesAtMostRiskQuery, {
        variables,
    });

    const imageData = data || previousData;
    const isScopeApplied = isResourceScoped(searchFilter);
    const isOptionsChanged = !isEqual(config, defaultConfig);

    return (
        <WidgetCard
            isLoading={loading || !imageData}
            error={error}
            header={
                <Flex
                    direction={{ default: 'row' }}
                    alignItems={{ default: 'alignItemsCenter' }}
                    justifyContent={{ default: 'justifyContentSpaceBetween' }}
                >
                    <FlexItem>
                        <Title headingLevel="h2">{getTitle(searchFilter, imageStatus)}</Title>
                    </FlexItem>
                    <Flex
                        direction={{ default: 'row' }}
                        alignItems={{ default: 'alignItemsCenter' }}
                    >
                        {canOpenImageLinks && (
                            <FlexItem>
                                <Link
                                    to={getViewAllLink(
                                        searchFilter,
                                        config,
                                        useVulnerabilityResults
                                    )}
                                >
                                    {viewAllLabel}
                                </Link>
                            </FlexItem>
                        )}
                        <FlexItem>
                            {isOptionsChanged && (
                                <WidgetOptionsResetButton
                                    onClick={() => updateConfig(defaultConfig)}
                                />
                            )}
                            <WidgetOptionsMenu
                                bodyContent={
                                    <Form>
                                        <FormGroup
                                            fieldId={`${fieldIdPrefix}-fixable`}
                                            label="Image vulnerabilities"
                                        >
                                            <ToggleGroup aria-label="Show all CVEs or fixable CVEs only">
                                                <ToggleGroupItem
                                                    className="pf-v6-u-font-weight-normal"
                                                    text="Fixable CVEs"
                                                    buttonId={`${fieldIdPrefix}-fixable-only`}
                                                    isSelected={cveStatus === 'Fixable'}
                                                    onChange={() =>
                                                        updateConfig({ cveStatus: 'Fixable' })
                                                    }
                                                />
                                                <ToggleGroupItem
                                                    text="All CVEs"
                                                    buttonId={`${fieldIdPrefix}-all-cves`}
                                                    isSelected={cveStatus === 'All'}
                                                    onChange={() =>
                                                        updateConfig({ cveStatus: 'All' })
                                                    }
                                                />
                                            </ToggleGroup>
                                        </FormGroup>
                                        <FormGroup
                                            fieldId={`${fieldIdPrefix}-lifecycle`}
                                            label="Image status"
                                        >
                                            <ToggleGroup aria-label="Show all images or active images only">
                                                <ToggleGroupItem
                                                    text="Active images"
                                                    buttonId={`${fieldIdPrefix}-status-active`}
                                                    isSelected={
                                                        imageStatus === 'Active' || isScopeApplied
                                                    }
                                                    onChange={() =>
                                                        updateConfig({ imageStatus: 'Active' })
                                                    }
                                                />
                                                <ToggleGroupItem
                                                    text="All images"
                                                    buttonId={`${fieldIdPrefix}-status-all`}
                                                    isSelected={
                                                        imageStatus === 'All' && !isScopeApplied
                                                    }
                                                    isDisabled={isScopeApplied}
                                                    onChange={() =>
                                                        updateConfig({ imageStatus: 'All' })
                                                    }
                                                />
                                            </ToggleGroup>
                                        </FormGroup>
                                    </Form>
                                }
                            />
                        </FlexItem>
                    </Flex>
                </Flex>
            }
        >
            {imageData && imageData.images.length > 0 ? (
                <ImagesAtMostRiskTable
                    imageData={imageData}
                    cveStatusOption={cveStatus}
                    getImageLink={canOpenImageLinks ? getImageLink : undefined}
                />
            ) : (
                <NoDataEmptyState />
            )}
        </WidgetCard>
    );
}

export default ImagesAtMostRisk;
