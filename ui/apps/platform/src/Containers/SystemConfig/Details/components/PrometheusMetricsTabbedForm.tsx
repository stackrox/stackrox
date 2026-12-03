import { useState } from 'react';
import type { ReactElement } from 'react';
import {
    Card,
    CardBody,
    Flex,
    FormGroup,
    FormSection,
    Grid,
    GridItem,
    Tab,
    TabTitleText,
    Tabs,
    TextInput,
} from '@patternfly/react-core';
import type { FormikErrors, FormikValues } from 'formik';

import type { PrivateConfig, PrometheusMetricsCategory } from 'types/config.proto';

import {
    MetricCountBadge,
    PrometheusMetricsRequiredAccessHint,
    PrometheusMetricsTable,
    categoryTitles,
    getMetricCount,
    isAlwaysOnCategory,
    predefinedMetrics,
} from './PrometheusMetricsTabbedCard';
import type { MetricsCategory } from './PrometheusMetricsTabbedCard';

type PrometheusMetricsPeriodFormProps = {
    privateConfig: PrivateConfig;
    category: PrometheusMetricsCategory;
    onChange: (value, event) => Promise<void> | Promise<FormikErrors<FormikValues>>;
};

function PrometheusMetricsPeriodForm({
    privateConfig,
    category,
    onChange,
}: PrometheusMetricsPeriodFormProps): ReactElement {
    const fieldId = `privateConfig.metrics.${category}.gatheringPeriodMinutes`;
    return (
        <FormGroup
            label="Gathering period in minutes (set to 0 to disable)"
            isRequired
            fieldId={fieldId}
        >
            <TextInput
                isRequired
                type="number"
                id={fieldId}
                name={fieldId}
                value={privateConfig?.metrics?.[category]?.gatheringPeriodMinutes ?? 0}
                onChange={(event, value) => onChange(value, event)}
                onBlur={async (event) => {
                    // An empty value would be rejected by the server, and empty
                    // effectively means 0, i.e. gathering disabled.
                    if (event.target.value === '') {
                        await onChange(0, event);
                    }
                }}
                min={0}
            />
        </FormGroup>
    );
}

export type PrometheusMetricsTabbedFormProps = {
    privateConfig: PrivateConfig;
    onChange: (value, event) => Promise<void> | Promise<FormikErrors<FormikValues>>;
    onCustomChange?: (
        value: unknown,
        id: string
    ) => Promise<void> | Promise<FormikErrors<FormikValues>>;
};

export default function PrometheusMetricsTabbedForm({
    privateConfig,
    onChange,
    onCustomChange,
}: PrometheusMetricsTabbedFormProps): ReactElement {
    const categories = Object.keys(categoryTitles) as MetricsCategory[];
    const [activeTab, setActiveTab] = useState<MetricsCategory>(categories[0]);

    return (
        <Card data-testid="prometheus-metrics-config">
            <Tabs
                activeKey={activeTab}
                onSelect={(_event, tabKey) => setActiveTab(tabKey as MetricsCategory)}
            >
                {categories.map((category) => {
                    const alwaysOn = isAlwaysOnCategory(category);
                    const descriptors = alwaysOn
                        ? predefinedMetrics[category]
                        : privateConfig?.metrics?.[category]?.descriptors;
                    const metricCount = getMetricCount(descriptors);

                    return (
                        <Tab
                            key={category}
                            eventKey={category}
                            title={
                                <TabTitleText>
                                    <Flex gap={{ default: 'gapSm' }}>
                                        {categoryTitles[category]}
                                        <MetricCountBadge count={metricCount} />
                                    </Flex>
                                </TabTitleText>
                            }
                        >
                            <CardBody>
                                <FormSection>
                                    <Grid hasGutter>
                                        <GridItem md={12}>
                                            <PrometheusMetricsRequiredAccessHint
                                                category={category}
                                            />
                                        </GridItem>
                                        {!alwaysOn && (
                                            <GridItem md={12}>
                                                <PrometheusMetricsPeriodForm
                                                    privateConfig={privateConfig}
                                                    category={category}
                                                    onChange={onChange}
                                                />
                                            </GridItem>
                                        )}
                                        <GridItem md={12}>
                                            <FormGroup label="Metrics configuration" role="group">
                                                <PrometheusMetricsTable
                                                    descriptors={descriptors}
                                                    category={category}
                                                    onCustomChange={
                                                        alwaysOn ? undefined : onCustomChange
                                                    }
                                                />
                                            </FormGroup>
                                        </GridItem>
                                    </Grid>
                                </FormSection>
                            </CardBody>
                        </Tab>
                    );
                })}
            </Tabs>
        </Card>
    );
}
