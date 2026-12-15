import type { ReactElement } from 'react';
import { Flex, FlexItem, Icon } from '@patternfly/react-core';

import type { SensorVersionCompatibility } from 'types/cluster.proto';
import { getSensorCompatibilityInfo } from '../cluster.helpers';

type SensorCompatibilityProps = {
    compatibility?: SensorVersionCompatibility;
};

function SensorCompatibility({ compatibility }: SensorCompatibilityProps): ReactElement {
    const {
        displayValue,
        Icon: IconElementType,
        status,
    } = getSensorCompatibilityInfo(compatibility);

    return (
        <Flex alignItems={{ default: 'alignItemsCenter' }} gap={{ default: 'gapSm' }}>
            <Icon status={status}>
                <IconElementType />
            </Icon>
            <FlexItem>{displayValue}</FlexItem>
        </Flex>
    );
}

export default SensorCompatibility;
