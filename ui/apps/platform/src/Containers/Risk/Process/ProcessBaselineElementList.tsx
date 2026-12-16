import { Button, Content, Flex, FlexItem, List, ListItem } from '@patternfly/react-core';

import type { AlertVariantType } from 'hooks/patternfly/useToasts';
import usePermissions from 'hooks/usePermissions';
import { removeProcessesFromBaseline } from 'services/ProcessBaselineService';
import type {
    ProcessBaselineElement,
    ProcessBaselineItem,
    ProcessBaselineKey,
} from 'types/processBaseline.proto';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

export type ProcessBaselineElementListProps = {
    baselineKey: ProcessBaselineKey;
    elements: ProcessBaselineElement[];
    processEpoch: number;
    setProcessEpoch: (epoch: number) => void;
    addToast: (title: string, variant?: AlertVariantType) => void;
};

function ProcessBaselineElementList({
    baselineKey,
    elements,
    processEpoch,
    setProcessEpoch,
    addToast,
}: ProcessBaselineElementListProps) {
    const { hasReadWriteAccess } = usePermissions();
    const hasWriteAccessForDeploymentExtension = hasReadWriteAccess('DeploymentExtension');

    if (!elements || !elements.length) {
        return <Content component="p">No processes in this baseline</Content>;
    }

    function removeProcess(element: ProcessBaselineItem) {
        const label = element.processName || 'this process';
        return () => {
            const query = {
                keys: [{ ...baselineKey }],
                removeElements: [element],
            };
            return removeProcessesFromBaseline(query)
                .then(() => {
                    setProcessEpoch(processEpoch + 1);
                })
                .catch((error) => {
                    addToast(
                        `Failed to remove ${label} from the baseline: ${getAxiosErrorMessage(error)}`,
                        'danger'
                    );
                });
        };
    }

    return (
        <List isPlain isBordered>
            {elements.map(({ element }) => (
                <ListItem key={element.processName}>
                    <Flex
                        alignItems={{ default: 'alignItemsCenter' }}
                        justifyContent={{ default: 'justifyContentSpaceBetween' }}
                        flexWrap={{ default: 'nowrap' }}
                    >
                        <FlexItem className="pf-v6-u-text-break-word">
                            {element.processName}
                        </FlexItem>
                        {hasWriteAccessForDeploymentExtension && (
                            <Button variant="secondary" onClick={removeProcess(element)}>
                                Remove from baseline
                            </Button>
                        )}
                    </Flex>
                </ListItem>
            ))}
        </List>
    );
}

export default ProcessBaselineElementList;
