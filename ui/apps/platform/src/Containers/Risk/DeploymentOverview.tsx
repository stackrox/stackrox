import { useState } from 'react';
import { Link } from 'react-router-dom-v5-compat';
import {
    Card,
    CardBody,
    CardExpandableContent,
    CardHeader,
    CardTitle,
    DescriptionList,
    DescriptionListDescription,
    DescriptionListGroup,
    DescriptionListTerm,
    Stack,
    StackItem,
} from '@patternfly/react-core';

import { vulnerabilitiesPlatformPath, vulnerabilitiesUserWorkloadsPath } from 'routePaths';
import type { Deployment } from 'types/deployment.proto';
import { getDateTime } from 'utils/dateUtils';
import DeploymentPortConfig from 'Components/DeploymentPortConfig';
import KeyValueListModal from 'Components/KeyValueListModal';

type DeploymentOverviewProps = {
    deployment: Deployment;
};

function DeploymentOverview({ deployment }: DeploymentOverviewProps) {
    const [isExpanded, setIsExpanded] = useState(true);

    const vulnerabilitiesBasePath = deployment.platformComponent
        ? vulnerabilitiesPlatformPath
        : vulnerabilitiesUserWorkloadsPath;

    const labels = Object.entries(deployment.labels ?? {}).map(([key, value]) => ({ key, value }));
    const annotations = Object.entries(deployment.annotations ?? {}).map(([key, value]) => ({
        key,
        value,
    }));
    const ports = deployment.ports ?? [];

    return (
        <Card isExpanded={isExpanded}>
            <CardHeader
                onExpand={() => setIsExpanded((prev) => !prev)}
                toggleButtonProps={{
                    'aria-expanded': isExpanded,
                    'aria-label': 'Toggle Overview',
                }}
            >
                <CardTitle>Overview</CardTitle>
            </CardHeader>
            <CardExpandableContent>
                <CardBody>
                    <Stack hasGutter>
                        <StackItem>
                            <DescriptionList
                                columnModifier={{ default: '1Col', lg: '2Col' }}
                                isCompact
                            >
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Deployment ID</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.id ? (
                                            <Link
                                                to={`${vulnerabilitiesBasePath}/deployments/${deployment.id}`}
                                            >
                                                {deployment.id}
                                            </Link>
                                        ) : (
                                            'None'
                                        )}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Deployment Name</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.name || 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Deployment Type</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.type || 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Cluster</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.clusterName || 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Namespace</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.namespace || 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Replicas</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.replicas || 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Created</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.created
                                            ? getDateTime(deployment.created)
                                            : 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Service Account</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.serviceAccount || 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Image Pull Secrets</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {deployment.imagePullSecrets?.length
                                            ? deployment.imagePullSecrets.join(', ')
                                            : 'None'}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                            </DescriptionList>
                        </StackItem>
                        <StackItem>
                            <DescriptionList columnModifier={{ default: '1Col' }} isCompact>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Labels</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        <KeyValueListModal type="label" keyValues={labels} />
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Annotations</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        <KeyValueListModal
                                            type="annotation"
                                            keyValues={annotations}
                                        />
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                                <DescriptionListGroup>
                                    <DescriptionListTerm>Port configuration</DescriptionListTerm>
                                    <DescriptionListDescription>
                                        {ports.length === 0 ? (
                                            'None'
                                        ) : (
                                            <Stack hasGutter>
                                                {ports.map((port) => (
                                                    <StackItem
                                                        key={`${port.name}-${port.containerPort}-${port.protocol}`}
                                                    >
                                                        <DeploymentPortConfig port={port} />
                                                    </StackItem>
                                                ))}
                                            </Stack>
                                        )}
                                    </DescriptionListDescription>
                                </DescriptionListGroup>
                            </DescriptionList>
                        </StackItem>
                    </Stack>
                </CardBody>
            </CardExpandableContent>
        </Card>
    );
}

export default DeploymentOverview;
