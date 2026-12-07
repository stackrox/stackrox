import { useState } from 'react';
import { ExpandableSection } from '@patternfly/react-core';

import type { ProcessGroup } from 'services/ProcessService';

import Signal from './Signal';

export type ProcessArgumentsProps = ProcessGroup;

function ProcessArguments({ args, signals }: ProcessArgumentsProps) {
    const [isExpanded, setIsExpanded] = useState(true);
    const argsLabel = args === '' ? 'No arguments' : args;

    return (
        <ExpandableSection
            toggleContent={
                <div className="pf-v6-u-text-align-start pf-v6-u-text-wrap">{argsLabel}</div>
            }
            isExpanded={isExpanded}
            onToggle={(_event, expanded) => setIsExpanded(expanded)}
        >
            <Signal signals={signals} />
        </ExpandableSection>
    );
}

export default ProcessArguments;
