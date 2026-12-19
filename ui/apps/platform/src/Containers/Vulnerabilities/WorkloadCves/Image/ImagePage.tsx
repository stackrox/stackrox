import { useState } from 'react';
import type { ReactElement } from 'react';
import {
    Alert,
    Breadcrumb,
    BreadcrumbItem,
    Bullseye,
    Button,
    ClipboardCopy,
    Flex,
    FlexItem,
    PageSection,
    Skeleton,
    Tab,
    TabTitleText,
    Tabs,
    Title,
    Tooltip,
} from '@patternfly/react-core';
import { ExclamationCircleIcon } from '@patternfly/react-icons';
import { useNavigate, useParams } from 'react-router-dom-v5-compat';
import { gql, useQuery } from '@apollo/client';
import isEmpty from 'lodash/isEmpty';

import BreadcrumbItemLink from 'Components/BreadcrumbItemLink';
import PageTitle from 'Components/PageTitle';
import useURLStringUnion from 'hooks/useURLStringUnion';
import EmptyStateTemplate from 'Components/EmptyStateTemplate';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';
import useIsScannerV4Enabled from 'hooks/useIsScannerV4Enabled';
import usePermissions from 'hooks/usePermissions';
import useURLPagination from 'hooks/useURLPagination';
import useURLSearch from 'hooks/useURLSearch';
import type { ColumnConfigOverrides } from 'hooks/useManagedColumns';
import type { GenerateSbomImageParams } from 'services/ImageSbomService';
import type { VulnerabilityState } from 'types/cve.proto';
import { runImageViewBasedReport } from 'services/ReportsService';
import {
    vulnerabilityImageViewBasedJobsPath,
    vulnerabilitiesOperatorRemediationPath,
} from 'routePaths';

import HeaderLoadingSkeleton from '../../components/HeaderLoadingSkeleton';
import GenerateSbomModal from '../../components/GenerateSbomModal';
import { getSbomGenerationStatusMessage } from '../../utils/getSbomGenerationStatusMessage';
import useInvalidateVulnerabilityQueries from '../../hooks/useInvalidateVulnerabilityQueries';
import ImagePageVulnerabilities from './ImagePageVulnerabilities';
import ImagePageResources from './ImagePageResources';
import ImagePageSignatureVerification from './ImagePageSignatureVerification';
import { detailsTabValues } from '../../types';
import ImageDetailBadges, { imageV2DetailsFragment } from '../components/ImageDetailBadges';
import type { ImageDetails } from '../components/ImageDetailBadges';
import getImageScanMessage from '../utils/getImageScanMessage';
import { DEFAULT_VM_PAGE_SIZE } from '../../constants';
import { getImageBaseNameDisplay } from '../utils/images';
import { wrapInQuotes } from 'utils/searchUtils';
import { getRegexScopedQueryString, parseQuerySearchFilter } from '../../utils/searchUtils';
import useWorkloadCveViewContext from '../hooks/useWorkloadCveViewContext';
import type { defaultColumns as deploymentResourcesDefaultColumns } from './DeploymentResourceTable';
import { createScheduledReportForImageVulnerabilitiesURL } from '../../Reports/ImageVulnerabilityReports/imageVulnerabilityReports.utils';
import CreateReportDropdown from '../components/CreateReportDropdown';
import CreateViewBasedReportModal from '../../components/CreateViewBasedReportModal';

const imageV2DetailsQuery = gql`
    ${imageV2DetailsFragment}
    query getImageDetails($id: ID!) {
        image: imageV2(id: $id) {
            id: digest
            name {
                registry
                remote
                tag
                fullName
            }
            ...ImageV2Details
        }
    }
`;

function OptionalSbomButtonTooltip({
    children,
    message,
}: {
    children: ReactElement;
    message?: string;
}) {
    if (!message) {
        return children;
    }
    return <Tooltip content={message}>{children}</Tooltip>;
}

export type ImagePageProps = {
    vulnerabilityState: VulnerabilityState;
    showVulnerabilityStateTabs: boolean;
    deploymentResourceColumnOverrides: ColumnConfigOverrides<
        keyof typeof deploymentResourcesDefaultColumns
    >;
};

type ImageData = {
    id: string;
    name: {
        registry: string;
        remote: string;
        tag: string;
        fullName: string;
    } | null;
} & ImageDetails;

function ImagePage({
    vulnerabilityState,
    showVulnerabilityStateTabs,
    deploymentResourceColumnOverrides,
}: ImagePageProps) {
    const navigate = useNavigate();
    const { urlBuilder, pageTitle, baseSearchFilter, viewContext } = useWorkloadCveViewContext();
    const { imageId } = useParams() as { imageId: string };

    const { data, error } = useQuery<{ image: ImageData }, { id: string }>(imageV2DetailsQuery, {
        variables: { id: imageId },
    });

    const [activeTabKey, setActiveTabKey] = useURLStringUnion('detailsTab', detailsTabValues);
    const { invalidateAll: refetchAll } = useInvalidateVulnerabilityQueries();

    const pagination = useURLPagination(DEFAULT_VM_PAGE_SIZE);

    // Search filter management
    const { searchFilter, setSearchFilter } = useURLSearch();
    const querySearchFilter = parseQuerySearchFilter(searchFilter);

    const { hasReadWriteAccess } = usePermissions();
    const hasWriteAccessForImage = hasReadWriteAccess('Image'); // SBOM Generation mutates image scan state.
    const isScannerV4Enabled = useIsScannerV4Enabled();
    const [sbomTargetImage, setSbomTargetImage] = useState<GenerateSbomImageParams>();

    // Report-specific functionality
    const isViewBasedReportsEnabled =
        viewContext === 'User workloads' ||
        viewContext === 'Platform' ||
        viewContext === 'All vulnerable images' ||
        viewContext === 'Inactive images';
    const [isCreateViewBasedReportModalOpen, setIsCreateViewBasedReportModalOpen] = useState(false);

    // Create a scoped search filter that includes the image SHA filter plus any applied search filters.
    const imageScopedSearchFilterForReport = {
        ...baseSearchFilter,
        'Image ID': [wrapInQuotes(imageId)],
        ...querySearchFilter,
        'Vulnerability State': [vulnerabilityState],
    };

    const imageData = data?.image;
    const imageName = imageData?.name;
    const imageDisplayName =
        imageData && imageName
            ? `${imageName.registry}/${getImageBaseNameDisplay(imageData.id, imageName)}`
            : 'NAME UNKNOWN';
    const imageNotes = imageData?.notes ?? [];
    const scanNotes = imageData?.scanNotes ?? [];
    const scanMessage = getImageScanMessage(imageNotes, scanNotes);
    const hasScanMessage = !isEmpty(scanMessage);
    // SBOM generation is only blocked when the image has no scan data at all;
    // CVE-accuracy caveats (e.g. no base OS) must not disable it (ROX-36762).
    const sbomGenerationStatusMessage = getSbomGenerationStatusMessage({
        isScannerV4Enabled,
        imageNotes,
    });

    const workloadCveOverviewImagePath = urlBuilder.imageList('OBSERVED');

    let mainContent;

    if (error) {
        mainContent = (
            <PageSection>
                <Bullseye>
                    <EmptyStateTemplate
                        title={getAxiosErrorMessage(error)}
                        headingLevel="h2"
                        icon={ExclamationCircleIcon}
                        status="danger"
                    />
                </Bullseye>
            </PageSection>
        );
    } else {
        const sha = imageData?.id;
        mainContent = (
            <>
                <PageSection>
                    {imageData ? (
                        <Flex
                            direction={{ default: 'column' }}
                            alignItems={{ default: 'alignItemsStretch' }}
                        >
                            <Flex justifyContent={{ default: 'justifyContentSpaceBetween' }}>
                                <Flex
                                    direction={{ default: 'column' }}
                                    spaceItems={{ default: 'spaceItemsSm' }}
                                >
                                    <Title headingLevel="h1">{imageDisplayName}</Title>
                                    {sha && (
                                        <ClipboardCopy
                                            hoverTip="Copy SHA"
                                            clickTip="Copied!"
                                            variant="inline-compact"
                                            className="pf-v6-u-font-size-sm"
                                        >
                                            {sha}
                                        </ClipboardCopy>
                                    )}
                                    <ImageDetailBadges imageData={imageData} />
                                </Flex>
                                <FlexItem alignSelf={{ default: 'alignSelfCenter' }}>
                                    <Flex
                                        alignItems={{ default: 'alignItemsCenter' }}
                                        spaceItems={{ default: 'spaceItemsMd' }}
                                    >
                                        <Button
                                            variant="secondary"
                                            onClick={() =>
                                                navigate(
                                                    `${vulnerabilitiesOperatorRemediationPath}/${imageData.id}`
                                                )
                                            }
                                        >
                                            Operator remediation
                                        </Button>
                                        {hasWriteAccessForImage && (
                                            <OptionalSbomButtonTooltip
                                                message={sbomGenerationStatusMessage}
                                            >
                                                <Button
                                                    variant="secondary"
                                                    onClick={() => {
                                                        setSbomTargetImage({
                                                            name: imageData.name?.fullName ?? '',
                                                            digest: imageData.id,
                                                        });
                                                    }}
                                                    isAriaDisabled={
                                                        sbomGenerationStatusMessage !== undefined ||
                                                        !imageData.name?.fullName
                                                    }
                                                >
                                                    Generate SBOM
                                                </Button>
                                            </OptionalSbomButtonTooltip>
                                        )}
                                    </Flex>
                                    {sbomTargetImage && (
                                        <GenerateSbomModal
                                            onClose={() => setSbomTargetImage(undefined)}
                                            image={sbomTargetImage}
                                        />
                                    )}
                                </FlexItem>
                            </Flex>
                            {hasScanMessage && (
                                <Alert
                                    className="pf-v6-u-w-100"
                                    variant="warning"
                                    isInline
                                    title="CVE data may be inaccurate"
                                    component="p"
                                >
                                    <Flex
                                        direction={{ default: 'column' }}
                                        spaceItems={{ default: 'spaceItemsSm' }}
                                    >
                                        <FlexItem>{scanMessage.header}</FlexItem>
                                        <FlexItem>{scanMessage.body}</FlexItem>
                                    </Flex>
                                </Alert>
                            )}
                        </Flex>
                    ) : (
                        <HeaderLoadingSkeleton
                            nameScreenreaderText="Loading image name"
                            metadataScreenreaderText="Loading image metadata"
                        />
                    )}
                </PageSection>
                <PageSection type="tabs">
                    <Tabs
                        activeKey={activeTabKey}
                        onSelect={(_e, key) => {
                            setActiveTabKey(key);
                            pagination.setPage(1);
                        }}
                        mountOnEnter
                        unmountOnExit
                    >
                        <Tab
                            eventKey="Vulnerabilities"
                            title={<TabTitleText>Vulnerabilities</TabTitleText>}
                        >
                            <ImagePageVulnerabilities
                                imageId={imageId}
                                imageName={
                                    imageData?.name ?? {
                                        registry: '',
                                        remote: '',
                                        tag: '',
                                    }
                                }
                                baseImage={imageData?.baseImage ?? null}
                                refetchAll={refetchAll}
                                pagination={pagination}
                                vulnerabilityState={vulnerabilityState}
                                showVulnerabilityStateTabs={showVulnerabilityStateTabs}
                                searchFilter={searchFilter}
                                setSearchFilter={setSearchFilter}
                                additionalToolbarItems={
                                    isViewBasedReportsEnabled && (
                                        <CreateReportDropdown
                                            onSelectExportReportAsCSV={() => {
                                                setIsCreateViewBasedReportModalOpen(true);
                                            }}
                                            onSelectCreateScheduledReport={() => {
                                                navigate(
                                                    createScheduledReportForImageVulnerabilitiesURL(
                                                        imageScopedSearchFilterForReport
                                                    )
                                                );
                                            }}
                                        />
                                    )
                                }
                            />
                        </Tab>
                        <Tab eventKey="Resources" title={<TabTitleText>Resources</TabTitleText>}>
                            <ImagePageResources
                                imageId={imageId}
                                pagination={pagination}
                                deploymentResourceColumnOverrides={
                                    deploymentResourceColumnOverrides
                                }
                            />
                        </Tab>
                        <Tab
                            eventKey="Signature verification"
                            title={<TabTitleText>Signature verification</TabTitleText>}
                        >
                            <ImagePageSignatureVerification
                                results={imageData?.signatureVerificationData?.results}
                            />
                        </Tab>
                    </Tabs>
                </PageSection>
            </>
        );
    }

    return (
        <>
            <PageTitle title={`${pageTitle} - Image ${imageData ? imageDisplayName : ''}`} />
            <PageSection type="breadcrumb">
                <Breadcrumb>
                    <BreadcrumbItemLink to={workloadCveOverviewImagePath}>
                        Images
                    </BreadcrumbItemLink>
                    {!error && (
                        <BreadcrumbItem isActive>
                            {imageData ? (
                                imageDisplayName
                            ) : (
                                <Skeleton screenreaderText="Loading image name" width="200px" />
                            )}
                        </BreadcrumbItem>
                    )}
                </Breadcrumb>
            </PageSection>
            {mainContent}
            {isViewBasedReportsEnabled && isCreateViewBasedReportModalOpen && (
                <CreateViewBasedReportModal
                    isOpen={isCreateViewBasedReportModalOpen}
                    setIsOpen={setIsCreateViewBasedReportModalOpen}
                    query={getRegexScopedQueryString(imageScopedSearchFilterForReport)}
                    areaOfConcern={viewContext}
                    runViewBasedReport={runImageViewBasedReport}
                    vulnerabilityViewBasedJobsPath={vulnerabilityImageViewBasedJobsPath}
                />
            )}
        </>
    );
}

export default ImagePage;
