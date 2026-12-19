import { HashLink as Link } from 'react-router-hash-link';
import { Flex, FlexItem, Tooltip, Truncate } from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';

import { CriticalSeverityIcon, ImportantSeverityIcon } from 'Components/PatternFly/SeverityIcons';
import { noViolationsColor } from 'constants/severityColors';
import type { ImageName } from 'types/image.proto';

type VulnCounts = {
    total: number;
    fixable: number;
};

type ImageVulnerabilityCounter = {
    important: VulnCounts;
    critical: VulnCounts;
};

export type ImageData = {
    images: {
        id: string;
        name: Partial<ImageName>;
        priority: number;
        imageVulnerabilityCounter: ImageVulnerabilityCounter;
    }[];
};

export type CveStatusOption = 'Fixable' | 'All';

function countCritical(
    imageVulnerabilityCounter: ImageVulnerabilityCounter,
    cveStatusOption: CveStatusOption
) {
    return cveStatusOption === 'Fixable'
        ? imageVulnerabilityCounter.critical.fixable
        : imageVulnerabilityCounter.critical.total;
}

function countImportant(
    imageVulnerabilityCounter: ImageVulnerabilityCounter,
    cveStatusOption: CveStatusOption
) {
    return cveStatusOption === 'Fixable'
        ? imageVulnerabilityCounter.important.fixable
        : imageVulnerabilityCounter.important.total;
}

export type ImagesAtMostRiskTableProps = {
    imageData: ImageData;
    cveStatusOption: CveStatusOption;
    getImageLink?: (id: string) => string;
};

function scrollToLegacyFindings(element: HTMLElement) {
    // Wait for asynchronously loaded content on the legacy detail page to settle.
    setTimeout(() => element.scrollIntoView({ behavior: 'smooth' }), 500);
}

function renderImageName(name: Partial<ImageName>, link?: string) {
    const imageName = (
        <Tooltip content={<div>{name.fullName}</div>}>
            <Truncate content={name.remote ?? ''} position="middle" trailingNumChars={13} />
        </Tooltip>
    );
    return link ? (
        <Link to={link} scroll={scrollToLegacyFindings}>
            {imageName}
        </Link>
    ) : (
        imageName
    );
}

function ImagesAtMostRiskTable({
    imageData: { images },
    cveStatusOption,
    getImageLink,
}: ImagesAtMostRiskTableProps) {
    return (
        <Table variant="compact" borders={false}>
            <Thead>
                <Tr>
                    <Th width={35} className="pf-v6-u-pl-0">
                        Image
                    </Th>
                    <Th className="pf-v6-u-text-align-center-on-md">Risk priority</Th>
                    <Th>Critical CVEs</Th>
                    <Th className="pf-v6-u-pr-0">Important CVEs</Th>
                </Tr>
            </Thead>
            <Tbody>
                {images.map(({ id, name, priority, imageVulnerabilityCounter }) => (
                    <Tr key={id}>
                        <Td className="pf-v6-u-pl-0" dataLabel="Image">
                            {renderImageName(name, getImageLink?.(id))}
                        </Td>
                        <Td className="pf-v6-u-text-align-center-on-md" dataLabel="Risk priority">
                            {priority}
                        </Td>
                        <Td dataLabel="Critical CVEs">
                            <Flex
                                direction={{ default: 'row' }}
                                spaceItems={{ default: 'spaceItemsXs' }}
                            >
                                <CriticalSeverityIcon
                                    color={
                                        countCritical(
                                            imageVulnerabilityCounter,
                                            cveStatusOption
                                        ) === 0
                                            ? noViolationsColor
                                            : undefined
                                    }
                                />
                                <FlexItem>
                                    {cveStatusOption === 'Fixable'
                                        ? `${imageVulnerabilityCounter.critical.fixable} fixable`
                                        : `${imageVulnerabilityCounter.critical.total} CVEs`}
                                </FlexItem>
                            </Flex>
                        </Td>
                        <Td className="pf-v6-u-pr-0" dataLabel="Important CVEs">
                            <Flex
                                direction={{ default: 'row' }}
                                spaceItems={{ default: 'spaceItemsXs' }}
                            >
                                <ImportantSeverityIcon
                                    color={
                                        countImportant(
                                            imageVulnerabilityCounter,
                                            cveStatusOption
                                        ) === 0
                                            ? noViolationsColor
                                            : undefined
                                    }
                                />
                                <FlexItem>
                                    {cveStatusOption === 'Fixable'
                                        ? `${imageVulnerabilityCounter.important.fixable} fixable`
                                        : `${imageVulnerabilityCounter.important.total} CVEs`}
                                </FlexItem>
                            </Flex>
                        </Td>
                    </Tr>
                ))}
            </Tbody>
        </Table>
    );
}

export default ImagesAtMostRiskTable;
