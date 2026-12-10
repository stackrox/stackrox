import type { ReactElement } from 'react';
import { Label, LabelGroup } from '@patternfly/react-core';
import type { LabelProps } from '@patternfly/react-core';

import type { EvaluationFilter } from 'types/policy.proto';
import useFeatureFlags from 'hooks/useFeatureFlags';

type PolicyEvaluationFilterLabelsProps = {
    evaluationFilter: EvaluationFilter | null;
};

function PolicyEvaluationFilterLabels({
    evaluationFilter,
}: PolicyEvaluationFilterLabelsProps): ReactElement | null {
    const { isFeatureFlagEnabled } = useFeatureFlags();

    if (!evaluationFilter) {
        return null;
    }

    const labels: {
        text: string;
        color: LabelProps['color'];
    }[] = [];

    if (evaluationFilter.skipContainerTypes?.includes('INIT')) {
        labels.push({ text: 'Skips init', color: 'blue' });
    }

    if (isFeatureFlagEnabled('ROX_IMAGE_LAYER_FILTER')) {
        switch (evaluationFilter.skipImageLayers) {
            case 'SKIP_BASE':
                labels.push({ text: 'Skips base layers', color: 'orange' });
                break;
            case 'SKIP_APP':
                labels.push({ text: 'Skips app layers', color: 'orange' });
                break;
            default:
                break;
        }
    }

    if (labels.length === 0) {
        return null;
    }

    return (
        <LabelGroup>
            {labels.map(({ text, color }) => (
                <Label key={text} color={color} isCompact variant="outline">
                    {text}
                </Label>
            ))}
        </LabelGroup>
    );
}

export default PolicyEvaluationFilterLabels;
