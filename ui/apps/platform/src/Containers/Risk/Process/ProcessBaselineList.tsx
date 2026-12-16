import { useState } from 'react';
import {
    Card,
    CardBody,
    CardExpandableContent,
    CardHeader,
    CardTitle,
    Flex,
    FlexItem,
    Switch,
    Tooltip,
} from '@patternfly/react-core';
import { LockIcon, LockOpenIcon } from '@patternfly/react-icons';

import type { AlertVariantType } from 'hooks/patternfly/useToasts';
import usePermissions from 'hooks/usePermissions';
import { lockUnlockProcessBaselines } from 'services/ProcessBaselineService';
import type { ProcessBaseline, ProcessBaselineElement } from 'types/processBaseline.proto';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

import ProcessBaselineElementList from './ProcessBaselineElementList';

const lockTooltipText =
    'Locking a container specification process baseline will trigger a violation if an abnormal process is found';
const unlockTooltipText =
    'Unlocking a container specification process baseline will NOT trigger a violation if an abnormal process is found';

export type ProcessBaselineListProps = {
    process: ProcessBaseline;
    processEpoch: number;
    setProcessEpoch: (epoch: number) => void;
    addToast: (title: string, variant?: AlertVariantType) => void;
};

function ProcessBaselineList({
    process,
    processEpoch,
    setProcessEpoch,
    addToast,
}: ProcessBaselineListProps) {
    const [isExpanded, setIsExpanded] = useState(true);
    const { hasReadWriteAccess } = usePermissions();
    const hasWriteAccessForDeploymentExtension = hasReadWriteAccess('DeploymentExtension');

    const isLocked = !!process.userLockedTimestamp;
    const { key: baselineKey, elements } = process;

    function toggleBaselineLock() {
        const locked = !isLocked;
        const query = {
            keys: [{ ...baselineKey }],
            locked,
        };
        return lockUnlockProcessBaselines(query)
            .then(() => {
                // Bump the epoch so the parent refetches and re-renders with the updated lock state.
                setProcessEpoch(processEpoch + 1);
            })
            .catch((error) => {
                addToast(
                    `Failed to ${locked ? 'lock' : 'unlock'} the baseline for ${baselineKey.containerName}: ${getAxiosErrorMessage(error)}`,
                    'danger'
                );
            });
    }

    const sortedElements = [...elements].sort(
        (a: ProcessBaselineElement, b: ProcessBaselineElement) => {
            if (!a.element || !a.element.processName) {
                return -1;
            }
            if (!b.element || !b.element.processName) {
                return 1;
            }
            return a.element.processName.localeCompare(b.element.processName);
        }
    );

    return (
        <Card isExpanded={isExpanded} isCompact>
            <CardHeader
                onExpand={() => setIsExpanded((prev) => !prev)}
                toggleButtonProps={{
                    'aria-expanded': isExpanded,
                    'aria-label': `Toggle baseline for ${baselineKey.containerName}`,
                }}
            >
                <Flex
                    alignItems={{ default: 'alignItemsCenter' }}
                    justifyContent={{ default: 'justifyContentSpaceBetween' }}
                    flexWrap={{ default: 'nowrap' }}
                >
                    <CardTitle>{baselineKey.containerName}</CardTitle>
                    <Flex
                        alignItems={{ default: 'alignItemsCenter' }}
                        spaceItems={{ default: 'spaceItemsMd' }}
                    >
                        <Flex
                            alignItems={{ default: 'alignItemsCenter' }}
                            spaceItems={{ default: 'spaceItemsSm' }}
                        >
                            <FlexItem>{isLocked ? 'Locked' : 'Unlocked'}</FlexItem>
                            <FlexItem>{isLocked ? <LockIcon /> : <LockOpenIcon />}</FlexItem>
                        </Flex>
                        {hasWriteAccessForDeploymentExtension && (
                            <Tooltip content={isLocked ? unlockTooltipText : lockTooltipText}>
                                <Switch
                                    aria-label="Lock or unlock process baseline"
                                    isChecked={isLocked}
                                    onChange={toggleBaselineLock}
                                />
                            </Tooltip>
                        )}
                    </Flex>
                </Flex>
            </CardHeader>
            <CardExpandableContent>
                <CardBody>
                    <ProcessBaselineElementList
                        baselineKey={baselineKey}
                        elements={sortedElements}
                        processEpoch={processEpoch}
                        setProcessEpoch={setProcessEpoch}
                        addToast={addToast}
                    />
                </CardBody>
            </CardExpandableContent>
        </Card>
    );
}

export default ProcessBaselineList;
