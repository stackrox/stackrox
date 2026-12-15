import { useState } from 'react';
import {
    Card,
    CardBody,
    DescriptionList,
    DescriptionListDescription,
    DescriptionListGroup,
    DescriptionListTerm,
    ExpandableSection,
    Stack,
    StackItem,
} from '@patternfly/react-core';

import { portExposureLabels } from 'messages/common';
import type { PortConfig } from 'types/deployment.proto';

type DeploymentPortConfigProps = {
    port: PortConfig;
};

function DeploymentPortConfig({ port }: DeploymentPortConfigProps) {
    const [isExpanded, setIsExpanded] = useState(false);

    const onToggle = (_isExpanded: boolean) => {
        setIsExpanded(_isExpanded);
    };

    const toggleText = port.name
        ? `${port.name} — ${port.containerPort}/${port.protocol}`
        : `${port.containerPort}/${port.protocol}`;

    return (
        <ExpandableSection
            toggleText={toggleText}
            onToggle={(_event, _isExpanded: boolean) => onToggle(_isExpanded)}
            isExpanded={isExpanded}
            isWidthLimited
        >
            <Stack hasGutter>
                <StackItem>
                    <DescriptionList columnModifier={{ default: '2Col' }} isCompact>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Container port</DescriptionListTerm>
                            <DescriptionListDescription>
                                {port.containerPort}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Protocol</DescriptionListTerm>
                            <DescriptionListDescription>{port.protocol}</DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Exposure</DescriptionListTerm>
                            <DescriptionListDescription>
                                {portExposureLabels[port.exposure] ?? portExposureLabels.UNSET}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Exposed port</DescriptionListTerm>
                            <DescriptionListDescription>
                                {port.exposedPort}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                    </DescriptionList>
                </StackItem>
                <StackItem>
                    <Stack hasGutter>
                        {port.exposureInfos.map((exposureInfo) => {
                            return (
                                <StackItem key={exposureInfo.serviceId}>
                                    <Card>
                                        <CardBody>
                                            <DescriptionList
                                                columnModifier={{ default: '2Col' }}
                                                isCompact
                                            >
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>Level</DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {portExposureLabels[exposureInfo.level] ??
                                                            portExposureLabels.UNSET}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        Service Name
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.serviceName}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        Service ID
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.serviceId}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        Service Cluster IP
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.serviceClusterIp}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        Service Port
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.servicePort}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        Node Port
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.nodePort}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        External IPs
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.externalIps?.length
                                                            ? exposureInfo.externalIps.join(', ')
                                                            : 'None'}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                                <DescriptionListGroup>
                                                    <DescriptionListTerm>
                                                        External Hostnames
                                                    </DescriptionListTerm>
                                                    <DescriptionListDescription>
                                                        {exposureInfo.externalHostnames?.length
                                                            ? exposureInfo.externalHostnames.join(
                                                                  ', '
                                                              )
                                                            : 'None'}
                                                    </DescriptionListDescription>
                                                </DescriptionListGroup>
                                            </DescriptionList>
                                        </CardBody>
                                    </Card>
                                </StackItem>
                            );
                        })}
                    </Stack>
                </StackItem>
            </Stack>
        </ExpandableSection>
    );
}

export default DeploymentPortConfig;
