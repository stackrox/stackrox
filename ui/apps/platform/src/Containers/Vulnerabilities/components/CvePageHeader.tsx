import type { ReactNode } from 'react';
import { Content, Flex, Label, LabelGroup, List, ListItem, Title } from '@patternfly/react-core';
import uniqBy from 'lodash/uniqBy';

import ExternalLink from 'Components/PatternFly/IconText/ExternalLink';
import useFeatureFlags from 'hooks/useFeatureFlags';
import { getDateTime } from 'utils/dateUtils';

import { formatEpssProbabilityAsPercent } from '../WorkloadCves/Tables/table.utils';
import { getDistroLinkText } from '../utils/textUtils';
import { sortCveDistroList } from '../utils/sortUtils';
import HeaderLoadingSkeleton from './HeaderLoadingSkeleton';
import KnownExploitLabel from './KnownExploitLabel';
import KnownRansomwareCampaignLabel from './KnownRansomwareCampaignLabel';

export type ImageCveRisk = {
    epssProbability: number | null;
    hasKnownExploit: boolean;
    hasKnownRansomwareCampaign: boolean;
};

export type CveMetadata = {
    cve: string;
    firstDiscoveredInSystem: string | null;
    publishedOn: string | null;
    risk?: ImageCveRisk; // Only image CVEs expose risk metadata.
    distroTuples: {
        summary: string;
        link: string;
        operatingSystem: string;
    }[];
};

export type CvePageHeaderProps = {
    data: CveMetadata | undefined;
};

function CvePageHeader({ data }: CvePageHeaderProps) {
    const { isFeatureFlagEnabled } = useFeatureFlags();
    const isEpssProbabilityColumnEnabled = isFeatureFlagEnabled('ROX_SCANNER_V4');

    if (!data) {
        return (
            <HeaderLoadingSkeleton
                nameScreenreaderText="Loading CVE name"
                metadataScreenreaderText="Loading CVE metadata"
            />
        );
    }

    const epssProbability = data.risk?.epssProbability;

    const labels: ReactNode[] = [];
    if (isFeatureFlagEnabled('ROX_SCANNER_V4') && data.risk?.hasKnownExploit) {
        labels.push(<KnownExploitLabel key="exploit" isCompact={false} />);
        if (data.risk.hasKnownRansomwareCampaign) {
            labels.push(
                <KnownRansomwareCampaignLabel key="knownRansomwareCampaignUse" isCompact={false} />
            );
        }
    }
    if (isEpssProbabilityColumnEnabled && typeof epssProbability === 'number') {
        labels.push(
            <Label key="epssProbability">
                EPSS probability: {formatEpssProbabilityAsPercent(epssProbability)}
            </Label>
        );
    }
    if (data.firstDiscoveredInSystem) {
        labels.push(
            <Label key="firstDiscoveredInSystem">
                First discovered in system: {getDateTime(data.firstDiscoveredInSystem)}
            </Label>,
            <Label key="publishedOn">
                Published: {data.publishedOn ? getDateTime(data.publishedOn) : 'Not available'}
            </Label>
        );
    }

    const prioritizedDistros = uniqBy(sortCveDistroList(data.distroTuples), getDistroLinkText);
    const topDistro = prioritizedDistros[0];

    return (
        <Flex direction={{ default: 'column' }} alignItems={{ default: 'alignItemsFlexStart' }}>
            <Title headingLevel="h1" className="pf-v6-u-mb-sm">
                {data.cve}
            </Title>
            {labels.length !== 0 && <LabelGroup numLabels={labels.length}>{labels}</LabelGroup>}
            {topDistro && (
                <>
                    <Content component="p">{topDistro.summary}</Content>
                    <List isPlain>
                        {prioritizedDistros.map((distro) => (
                            <ListItem key={distro.operatingSystem}>
                                <ExternalLink>
                                    <a href={distro.link} target="_blank" rel="noopener noreferrer">
                                        {getDistroLinkText(distro)}
                                    </a>
                                </ExternalLink>
                            </ListItem>
                        ))}
                    </List>
                </>
            )}
        </Flex>
    );
}

export default CvePageHeader;
