import { useEffect } from 'react';
import {
    Alert,
    Checkbox,
    Content,
    Divider,
    Flex,
    FlexItem,
    Form,
    FormGroup,
    Stack,
    Title,
} from '@patternfly/react-core';
import { useFormikContext } from 'formik';

import type { ClientPolicy, SkipImageLayers } from 'types/policy.proto';
import useFeatureFlags from 'hooks/useFeatureFlags';
import { toggleItemInArray } from 'utils/arrayUtils';
import { policyCriteriaCategories } from 'messages/common';
import { policyCriteriaDescriptors } from '../Step3/policyCriteriaDescriptors';
import { containerTypeFilterApplies } from '../../policies.utils';

const imageCriteriaCategories = new Set<string>([
    policyCriteriaCategories.IMAGE_CONTENTS,
    policyCriteriaCategories.IMAGE_SCANNING,
]);

const imageRelatedFieldNames = new Set(
    policyCriteriaDescriptors
        .filter((d) => imageCriteriaCategories.has(d.category))
        .map((d) => d.name)
);

function hasImageCriteria(policy: ClientPolicy): boolean {
    return policy.policySections.some((section) =>
        section.policyGroups.some((group) => imageRelatedFieldNames.has(group.fieldName))
    );
}

const imageLayerDescriptions: Record<SkipImageLayers, string> = {
    SKIP_NONE: 'Policy will evaluate all image layers, including both base and application layers.',
    SKIP_BASE:
        'Policy will evaluate only application layers added on top of the base image. Base image layers (e.g., OS packages, system libraries) will be skipped.',
    SKIP_APP:
        'Policy will evaluate only base image layers. Application layers added during the build will be skipped.',
};

const containerTypeFilterMessage =
    'Container type filters apply to deploy-time policies and to runtime policies with a deployment event source.';

function PolicyFiltersForm() {
    const { values, setFieldValue } = useFormikContext<ClientPolicy>();
    const { isFeatureFlagEnabled } = useFeatureFlags();

    const showImageLayerFilters = isFeatureFlagEnabled('ROX_IMAGE_LAYER_FILTER');

    const skipContainerTypes = values.evaluationFilter?.skipContainerTypes ?? [];
    const skipImageLayers = values.evaluationFilter?.skipImageLayers ?? 'SKIP_NONE';

    const containerFilterDisabled = !containerTypeFilterApplies(
        values.lifecycleStages,
        values.eventSource
    );
    const imageLayerFilterDisabled = !hasImageCriteria(values);

    useEffect(() => {
        if (containerFilterDisabled && skipContainerTypes.length > 0) {
            setFieldValue('evaluationFilter.skipContainerTypes', []);
        }
    }, [containerFilterDisabled, skipContainerTypes.length, setFieldValue]);

    useEffect(() => {
        if (imageLayerFilterDisabled && skipImageLayers !== 'SKIP_NONE') {
            setFieldValue('evaluationFilter.skipImageLayers', 'SKIP_NONE');
        }
    }, [imageLayerFilterDisabled, skipImageLayers, setFieldValue]);

    const skipInit = skipContainerTypes.includes('INIT');

    const containerTypeDescription = skipInit
        ? 'Policy will skip init containers.'
        : 'Policy will evaluate all container types.';

    function handleSkipInitChange() {
        setFieldValue(
            'evaluationFilter.skipContainerTypes',
            toggleItemInArray(skipContainerTypes, 'INIT')
        );
    }

    function handleSkipBaseChange() {
        setFieldValue(
            'evaluationFilter.skipImageLayers',
            skipImageLayers === 'SKIP_BASE' ? 'SKIP_NONE' : 'SKIP_BASE'
        );
    }

    function handleSkipAppChange() {
        setFieldValue(
            'evaluationFilter.skipImageLayers',
            skipImageLayers === 'SKIP_APP' ? 'SKIP_NONE' : 'SKIP_APP'
        );
    }

    return (
        <Flex direction={{ default: 'column' }} spaceItems={{ default: 'spaceItemsNone' }}>
            <FlexItem flex={{ default: 'flex_1' }} className="pf-v6-u-p-lg">
                <Stack hasGutter>
                    <Title headingLevel="h2">Filters</Title>
                    <Content component="p">
                        Control which parts of an image or workload this policy evaluates.
                    </Content>
                </Stack>
            </FlexItem>
            <Divider component="div" />

            <FlexItem className="pf-v6-u-p-lg">
                <Stack hasGutter>
                    <Title headingLevel="h3">Container types</Title>
                    <Content component="p">
                        Select which container types to skip when evaluating this policy.
                    </Content>
                    {containerFilterDisabled && (
                        <Alert
                            isInline
                            variant="info"
                            title={containerTypeFilterMessage}
                            component="p"
                        />
                    )}
                    <Form>
                        <FormGroup fieldId="container-type-filter" role="group">
                            <Stack hasGutter>
                                <Checkbox
                                    label="Skip init containers"
                                    id="skip-init-containers"
                                    isChecked={skipInit}
                                    isDisabled={containerFilterDisabled}
                                    onChange={handleSkipInitChange}
                                />
                                {!containerFilterDisabled && (
                                    <Alert
                                        isInline
                                        isPlain
                                        variant="info"
                                        title={containerTypeDescription}
                                        component="p"
                                    />
                                )}
                            </Stack>
                        </FormGroup>
                    </Form>
                </Stack>
            </FlexItem>

            {showImageLayerFilters && (
                <>
                    <Divider component="div" />
                    <FlexItem className="pf-v6-u-p-lg">
                        <Stack hasGutter>
                            <Title headingLevel="h3">Image layers</Title>
                            <Content component="p">
                                Select which image layers to skip when evaluating this policy for
                                components, CVEs, and Dockerfile instructions.
                            </Content>
                            {imageLayerFilterDisabled && (
                                <Alert
                                    isInline
                                    variant="info"
                                    title="Image layer filtering requires at least one criterion from Image Contents or Image Scanning."
                                    component="p"
                                />
                            )}
                            <Form>
                                <FormGroup fieldId="image-layer-filter" role="group">
                                    <Stack hasGutter>
                                        <Checkbox
                                            label="Skip base layers"
                                            id="skip-base-layers"
                                            isChecked={skipImageLayers === 'SKIP_BASE'}
                                            isDisabled={imageLayerFilterDisabled}
                                            onChange={handleSkipBaseChange}
                                        />
                                        <Checkbox
                                            label="Skip application layers"
                                            id="skip-app-layers"
                                            isChecked={skipImageLayers === 'SKIP_APP'}
                                            isDisabled={imageLayerFilterDisabled}
                                            onChange={handleSkipAppChange}
                                        />
                                        {!imageLayerFilterDisabled && (
                                            <Alert
                                                isInline
                                                isPlain
                                                variant="info"
                                                title={imageLayerDescriptions[skipImageLayers]}
                                                component="p"
                                            />
                                        )}
                                    </Stack>
                                </FormGroup>
                            </Form>
                        </Stack>
                    </FlexItem>
                </>
            )}
        </Flex>
    );
}

export default PolicyFiltersForm;
