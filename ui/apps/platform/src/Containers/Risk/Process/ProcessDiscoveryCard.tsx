import { useState } from 'react';
import {
    Button,
    Card,
    CardBody,
    CardExpandableContent,
    CardHeader,
    CardTitle,
    Content,
    Flex,
    FlexItem,
    Icon,
    Tooltip,
} from '@patternfly/react-core';
import { ExclamationCircleIcon } from '@patternfly/react-icons';

import type { AlertVariantType } from 'hooks/patternfly/useToasts';
import usePermissions from 'hooks/usePermissions';
import { addProcessesToBaseline } from 'services/ProcessBaselineService';
import type { ProcessNameAndContainerNameGroup } from 'services/ProcessService';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

import ProcessArguments from './ProcessArguments';
import { getClusterIdAndNamespaceFromProcessGroup } from './process.utils';

export type ProcessDiscoveryCardProps = {
    deploymentId: string;
    process: ProcessNameAndContainerNameGroup;
    processEpoch: number;
    setProcessEpoch: (epoch: number) => void;
    addToast: (title: string, variant?: AlertVariantType) => void;
};

function ProcessDiscoveryCard({
    deploymentId,
    process,
    processEpoch,
    setProcessEpoch,
    addToast,
}: ProcessDiscoveryCardProps) {
    const [isExpanded, setIsExpanded] = useState(false);
    const { hasReadWriteAccess } = usePermissions();
    const hasWriteAccessForDeploymentExtension = hasReadWriteAccess('DeploymentExtension');

    const { name, containerName, suspicious } = process;
    const canAddToBaseline = hasWriteAccessForDeploymentExtension && suspicious;

    function addToBaseline() {
        const { clusterId, namespace } = getClusterIdAndNamespaceFromProcessGroup(process);
        const addProcessesQuery = {
            keys: [{ deploymentId, containerName, clusterId, namespace }],
            addElements: [{ processName: name }],
        };
        return addProcessesToBaseline(addProcessesQuery)
            .then(() => {
                // Bump the epoch so the parent refetches and re-renders with the updated baseline.
                setProcessEpoch(processEpoch + 1);
            })
            .catch((error) => {
                addToast(
                    `Failed to add ${name} to the baseline: ${getAxiosErrorMessage(error)}`,
                    'danger'
                );
            });
    }

    return (
        <Card isExpanded={isExpanded} isCompact>
            <CardHeader
                onExpand={() => setIsExpanded((prev) => !prev)}
                toggleButtonProps={{
                    'aria-expanded': isExpanded,
                    'aria-label': `Toggle details for ${name}`,
                }}
            >
                <Flex
                    alignItems={{ default: 'alignItemsCenter' }}
                    justifyContent={{ default: 'justifyContentSpaceBetween' }}
                    flexWrap={{ default: 'nowrap' }}
                >
                    <FlexItem>
                        <Flex
                            direction={{ default: 'column' }}
                            spaceItems={{ default: 'spaceItemsXs' }}
                        >
                            <CardTitle>
                                <Flex
                                    alignItems={{ default: 'alignItemsCenter' }}
                                    spaceItems={{ default: 'spaceItemsSm' }}
                                >
                                    <FlexItem>{name}</FlexItem>
                                    {suspicious && (
                                        <FlexItem>
                                            <Tooltip content="Anomalous process: not in the locked baseline for this container">
                                                <Icon status="danger">
                                                    <ExclamationCircleIcon title="Anomalous process" />
                                                </Icon>
                                            </Tooltip>
                                        </FlexItem>
                                    )}
                                </Flex>
                            </CardTitle>
                            <Content>in container {containerName}</Content>
                        </Flex>
                    </FlexItem>
                    {canAddToBaseline && (
                        <FlexItem>
                            <Button variant="secondary" onClick={addToBaseline}>
                                Add to baseline
                            </Button>
                        </FlexItem>
                    )}
                </Flex>
            </CardHeader>
            <CardExpandableContent>
                <CardBody>
                    <Flex
                        direction={{ default: 'column' }}
                        spaceItems={{ default: 'spaceItemsSm' }}
                    >
                        {process.groups.map((processGroup) => (
                            <ProcessArguments
                                key={processGroup.args}
                                args={processGroup.args}
                                signals={processGroup.signals}
                            />
                        ))}
                    </Flex>
                </CardBody>
            </CardExpandableContent>
        </Card>
    );
}

export default ProcessDiscoveryCard;
