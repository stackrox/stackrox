import { Flex } from '@patternfly/react-core';

import type { AlertVariantType } from 'hooks/patternfly/useToasts';
import type { ProcessBaseline } from 'types/processBaseline.proto';

import ProcessBaselineList from './ProcessBaselineList';

export type SpecificationBaselineListProps = {
    processBaselines: ProcessBaseline[];
    processEpoch: number;
    setProcessEpoch: (epoch: number) => void;
    addToast: (title: string, variant?: AlertVariantType) => void;
};

function SpecificationBaselineList({
    processBaselines,
    processEpoch,
    setProcessEpoch,
    addToast,
}: SpecificationBaselineListProps) {
    return (
        <Flex direction={{ default: 'column' }} spaceItems={{ default: 'spaceItemsMd' }}>
            {processBaselines.map((baseline) => (
                <ProcessBaselineList
                    process={baseline}
                    key={baseline.key.containerName}
                    processEpoch={processEpoch}
                    setProcessEpoch={setProcessEpoch}
                    addToast={addToast}
                />
            ))}
        </Flex>
    );
}

export default SpecificationBaselineList;
