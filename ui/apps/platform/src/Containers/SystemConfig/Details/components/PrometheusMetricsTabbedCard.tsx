import { useState } from 'react';
import type { ReactElement } from 'react';
import {
    Badge,
    Card,
    CardBody,
    Content,
    DescriptionList,
    DescriptionListDescription,
    DescriptionListGroup,
    DescriptionListTerm,
    EmptyState,
    EmptyStateBody,
    Flex,
    Label,
    LabelGroup,
    Tab,
    TabTitleText,
    Tabs,
} from '@patternfly/react-core';
import { MinusIcon, PlusIcon } from '@patternfly/react-icons';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import pluralize from 'pluralize';
import type { FormikErrors, FormikValues } from 'formik';

import type {
    PrivateConfig,
    PrometheusMetricsCategory,
    PrometheusMetricsLabels,
} from 'types/config.proto';

// Metrics that Central always collects with a fixed configuration, in addition
// to the categories configurable through the private config.
export type AlwaysOnMetricsCategory = 'clusterHealth' | 'policies' | 'certificateExpiry';

export type MetricsCategory = PrometheusMetricsCategory | AlwaysOnMetricsCategory;

const alwaysOnCategories = new Set<string>(['clusterHealth', 'policies', 'certificateExpiry']);

export function isAlwaysOnCategory(category: MetricsCategory): category is AlwaysOnMetricsCategory {
    return alwaysOnCategories.has(category);
}

export const metricPrefixes: Record<MetricsCategory, string> = {
    imageVulnerabilities: 'rox_central_image_vuln_',
    nodeVulnerabilities: 'rox_central_node_vuln_',
    policyViolations: 'rox_central_policy_violation_',
    administrativeEvents: 'rox_central_admin_event_',
    clusterHealth: 'rox_central_health_',
    policies: 'rox_central_cfg_',
    certificateExpiry: 'rox_central_cert_exp_',
};

export const predefinedMetrics: Record<MetricsCategory, Record<string, PrometheusMetricsLabels>> = {
    imageVulnerabilities: {
        namespace_severity: {
            labels: ['Cluster', 'Namespace', 'IsPlatformWorkload', 'IsFixable', 'Severity'],
        },
        deployment_severity: {
            labels: [
                'Cluster',
                'Namespace',
                'Deployment',
                'IsPlatformWorkload',
                'IsFixable',
                'Severity',
            ],
        },
        cve_severity: {
            labels: ['Cluster', 'CVE', 'IsPlatformWorkload', 'IsFixable', 'Severity'],
        },
    },
    nodeVulnerabilities: {
        node_severity: {
            labels: ['Cluster', 'Node', 'IsFixable', 'Severity'],
        },
        component_severity: {
            labels: ['Cluster', 'Node', 'Component', 'IsFixable', 'Severity'],
        },
        cve_severity: {
            labels: ['Cluster', 'CVE', 'IsFixable', 'Severity'],
        },
    },
    policyViolations: {
        namespace_severity: {
            labels: ['Cluster', 'Namespace', 'IsPlatformComponent', 'Action', 'Severity'],
            includeFilters: { State: 'ACTIVE' },
        },
        deployment_severity: {
            labels: [
                'Cluster',
                'Namespace',
                'Deployment',
                'IsPlatformComponent',
                'Action',
                'Severity',
            ],
            includeFilters: { State: 'ACTIVE' },
        },
    },
    administrativeEvents: {
        domain_occurrences: {
            labels: ['Type', 'Level', 'Domain'],
        },
        resource_occurrences: {
            labels: ['Type', 'Level', 'Domain', 'ResourceType', 'ResourceName'],
        },
    },
    clusterHealth: {
        cluster_info: {
            labels: ['Cluster', 'Type', 'Status'],
        },
    },
    policies: {
        total_policies: {
            labels: ['Enabled'],
        },
    },
    certificateExpiry: {
        hours: {
            labels: ['Component'],
        },
    },
};

// Central collects always-on metrics with a fixed gathering period.
export const alwaysOnGatheringPeriodMinutes = 60;

// Read access the client scraping /metrics needs for a category's metrics to be
// collected: each tracker walks its underlying datastores with that client's
// permissions. Cluster and namespace scoping comes from the client's access
// scope, not from resource permissions.
export const requiredReadAccess: Record<MetricsCategory, string[]> = {
    imageVulnerabilities: ['Deployment', 'Image'],
    nodeVulnerabilities: ['Node'],
    policyViolations: ['Alert'],
    administrativeEvents: ['Administration'],
    clusterHealth: ['Cluster'],
    policies: ['WorkflowAdministration'],
    certificateExpiry: ['Administration'],
};

// Global resources are not restricted by access scopes, so the permission set
// must grant them directly.
const globalScopeResources = new Set(['Administration', 'WorkflowAdministration']);

function PrometheusMetricsLabelGroup({
    labels,
}: {
    labels: PrometheusMetricsLabels;
}): ReactElement {
    return (
        <LabelGroup isCompact numLabels={Infinity}>
            {labels.labels.map((label) => {
                return (
                    <Label isCompact key={label}>
                        {label}
                    </Label>
                );
            })}
        </LabelGroup>
    );
}

function PrometheusMetricsFilterGroup({
    labels,
}: {
    labels: PrometheusMetricsLabels;
}): ReactElement {
    const includeEntries = Object.entries(labels.includeFilters ?? {}).sort(([a], [b]) =>
        a.localeCompare(b)
    );
    const excludeEntries = Object.entries(labels.excludeFilters ?? {}).sort(([a], [b]) =>
        a.localeCompare(b)
    );
    return (
        <LabelGroup isCompact numLabels={Infinity}>
            {includeEntries.map(([label, pattern]) => {
                return (
                    <Label isCompact key={`include-${label}`} color="green" icon={<PlusIcon />}>
                        {label}: <code>{pattern}</code>
                    </Label>
                );
            })}
            {excludeEntries.map(([label, pattern]) => {
                return (
                    <Label isCompact key={`exclude-${label}`} color="red" icon={<MinusIcon />}>
                        {label}: <code>{pattern}</code>
                    </Label>
                );
            })}
        </LabelGroup>
    );
}

export function PrometheusMetricsRequiredAccessHint({
    category,
}: {
    category: MetricsCategory;
}): ReactElement {
    const resources = requiredReadAccess[category];
    const hasGlobalResource = resources.some((resource) => globalScopeResources.has(resource));
    return (
        <Content
            component="p"
            style={{
                // Rendered outside of the tab's CardBody, so the border spans
                // the full card width. Padding re-applies the card body inset
                // to keep the text aligned with the tab content.
                paddingInline: 'var(--pf-v6-c-card--child--PaddingInlineStart)',
                paddingBlockStart: 'var(--pf-v6-c-card--first-child--PaddingBlockStart)',
                paddingBlockEnd: 'var(--pf-t--global--spacer--md)',
                marginBlockEnd: 'var(--pf-t--global--spacer--md)',
                borderBottom:
                    'var(--pf-t--global--border--width--divider--default) solid var(--pf-t--global--border--color--default)',
            }}
        >
            Grant the metrics scraping client read access to the following resources:{' '}
            {resources.join(', ')}.
            {hasGlobalResource ? (
                <>
                    <br />
                    (Includes global resources.)
                </>
            ) : null}
        </Content>
    );
}

function recordsMatch(a: Record<string, string>, b: Record<string, string>): boolean {
    return (
        Object.keys(a).length === Object.keys(b).length &&
        Object.entries(a).every(([key, val]) => b[key] === val)
    );
}

function elementsMatch(a: string[], b: string[]): boolean {
    return a.length === b.length && a.every((value) => b.includes(value));
}

export function hasMetric(
    descriptors: Record<string, PrometheusMetricsLabels> | undefined,
    metric: string,
    labels: PrometheusMetricsLabels
): boolean {
    const base = {
        labels: descriptors?.[metric]?.labels ?? [],
        includeFilters: descriptors?.[metric]?.includeFilters ?? {},
        excludeFilters: descriptors?.[metric]?.excludeFilters ?? {},
    };
    const given = {
        labels: labels.labels,
        includeFilters: labels.includeFilters ?? {},
        excludeFilters: labels.excludeFilters ?? {},
    };
    return (
        elementsMatch(base.labels, given.labels) &&
        recordsMatch(base.includeFilters, given.includeFilters) &&
        recordsMatch(base.excludeFilters, given.excludeFilters)
    );
}

function hasFiltersInLabels(labels: PrometheusMetricsLabels): boolean {
    return (
        Object.keys(labels.includeFilters ?? {}).length > 0 ||
        Object.keys(labels.excludeFilters ?? {}).length > 0
    );
}

function metricsHaveFilters(
    descriptors: Record<string, PrometheusMetricsLabels> | undefined,
    category: MetricsCategory,
    editMode: boolean
): boolean {
    const hasFiltersInPredefined = editMode
        ? Object.values(predefinedMetrics[category]).some(hasFiltersInLabels)
        : Object.entries(predefinedMetrics[category]).some(
              ([metric, labels]) =>
                  hasMetric(descriptors, metric, labels) && hasFiltersInLabels(labels)
          );
    const hasFiltersInDescriptors = Object.values(descriptors ?? {}).some(hasFiltersInLabels);
    return hasFiltersInPredefined || hasFiltersInDescriptors;
}

type PrometheusMetricsPredefinedMetricTableRowProps = {
    category: MetricsCategory;
    enabled: boolean;
    metric: string;
    onCustomChange:
        | ((value: unknown, id: string) => Promise<void> | Promise<FormikErrors<FormikValues>>)
        | undefined;
    origin: 'Predefined' | 'Always-on';
    rowIndex: number;
    showFilters: boolean;
};

function PrometheusMetricsPredefinedMetricTableRow({
    rowIndex,
    enabled,
    category,
    metric,
    onCustomChange,
    origin,
    showFilters,
}: PrometheusMetricsPredefinedMetricTableRowProps): ReactElement {
    return (
        <Tr key={`${category}-${metric}-row`}>
            {onCustomChange ? (
                <Td
                    key={`${category}-${metric}-checkbox`}
                    id={`${category}-${metric}-checkbox`}
                    aria-labelledby={`${category}-${metric}-label`}
                    name={`${category}-${metric}`}
                    select={{
                        rowIndex,
                        onSelect: (_event, checked) =>
                            onCustomChange(
                                checked ? predefinedMetrics[category][metric] : undefined,
                                `privateConfig.metrics.${category}.descriptors.${metric}`
                            ),
                        isSelected: enabled,
                        isDisabled: false,
                    }}
                />
            ) : null}
            <Td key={`${category}-${metric}-label`} id={`${category}-${metric}-label`}>
                <label htmlFor={`${category}-${metric}-checkbox`}>
                    {metricPrefixes[category]}
                    <strong>{metric}</strong>
                </label>
            </Td>
            <Td key={`${category}-${metric}-predefined`}>{origin}</Td>
            <Td key={`${category}-${metric}-descriptors`}>
                <PrometheusMetricsLabelGroup labels={predefinedMetrics[category][metric]} />
            </Td>
            {showFilters && (
                <Td key={`${category}-${metric}-filters`}>
                    <PrometheusMetricsFilterGroup labels={predefinedMetrics[category][metric]} />
                </Td>
            )}
        </Tr>
    );
}

export type PrometheusMetricsTableProps = {
    descriptors: Record<string, PrometheusMetricsLabels> | undefined;
    category: MetricsCategory;
    onCustomChange:
        | ((value: unknown, id: string) => Promise<void> | Promise<FormikErrors<FormikValues>>)
        | undefined;
};

export function PrometheusMetricsTable({
    descriptors,
    category,
    onCustomChange,
}: PrometheusMetricsTableProps): ReactElement {
    const showFilters = metricsHaveFilters(descriptors, category, onCustomChange !== undefined);
    const origin = isAlwaysOnCategory(category) ? 'Always-on' : 'Predefined';

    return (
        <Table aria-label={`${category}-metrics-descriptors`} variant="compact">
            <Thead>
                <Tr key={`${category}-metrics-descriptor-header`}>
                    {onCustomChange ? <Th select={undefined} /> : null}
                    <Th width={30}>Metric name</Th>
                    <Th width={10}>Origin</Th>
                    <Th>Labels</Th>
                    {showFilters && <Th>Filters</Th>}
                </Tr>
            </Thead>
            <Tbody>
                {Object.entries(predefinedMetrics[category]).map(
                    ([predefinedMetric, originalLabels], rowIndex) => {
                        const isEnabledOriginal = hasMetric(
                            descriptors,
                            predefinedMetric,
                            originalLabels
                        );
                        const enabled =
                            descriptors !== undefined && predefinedMetric in descriptors;
                        if (isEnabledOriginal || (onCustomChange && !enabled)) {
                            return (
                                <PrometheusMetricsPredefinedMetricTableRow
                                    rowIndex={rowIndex}
                                    enabled={isEnabledOriginal}
                                    category={category}
                                    metric={predefinedMetric}
                                    onCustomChange={onCustomChange}
                                    origin={origin}
                                    showFilters={showFilters}
                                />
                            );
                        }
                        return null;
                    }
                )}
                {Object.entries(descriptors ?? {}).map(([metric, labels]) => {
                    if (hasMetric(predefinedMetrics[category], metric, labels)) {
                        return null;
                    }
                    return (
                        <Tr key={`${category}-${metric}`} id={`${category}-${metric}`}>
                            {onCustomChange ? (
                                <Td
                                    id={metric}
                                    aria-labelledby={metric}
                                    name={metric}
                                    selected
                                    disabled
                                />
                            ) : null}
                            <Td>
                                {metricPrefixes[category]}
                                <strong>{metric}</strong>
                            </Td>
                            <Td>Custom</Td>
                            <Td>
                                <PrometheusMetricsLabelGroup labels={labels} />
                            </Td>
                            {showFilters && (
                                <Td>
                                    <PrometheusMetricsFilterGroup labels={labels} />
                                </Td>
                            )}
                        </Tr>
                    );
                })}
            </Tbody>
        </Table>
    );
}

export const categoryTitles: Record<MetricsCategory, string> = {
    imageVulnerabilities: 'Image vulnerabilities',
    nodeVulnerabilities: 'Node vulnerabilities',
    policyViolations: 'Policy violations',
    administrativeEvents: 'Administrative events',
    clusterHealth: 'Cluster health',
    policies: 'Policies',
    certificateExpiry: 'Certificate expiry',
};

export function getMetricCount(
    descriptors: Record<string, PrometheusMetricsLabels> | undefined
): number {
    return descriptors ? Object.keys(descriptors).length : 0;
}

export function MetricCountBadge({ count }: { count: number }): ReactElement {
    return <Badge isRead>{count}</Badge>;
}

export type PrometheusMetricsTabbedCardProps = {
    privateConfig: PrivateConfig;
};

export default function PrometheusMetricsTabbedCard({
    privateConfig,
}: PrometheusMetricsTabbedCardProps): ReactElement {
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
                    const config = alwaysOn ? undefined : privateConfig?.metrics?.[category];
                    const descriptors = alwaysOn
                        ? predefinedMetrics[category]
                        : config?.descriptors;
                    const period = alwaysOn
                        ? alwaysOnGatheringPeriodMinutes
                        : config?.gatheringPeriodMinutes || 0;
                    const metricCount = getMetricCount(descriptors);
                    const hasMetrics = metricCount > 0;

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
                            {hasMetrics ? (
                                <PrometheusMetricsRequiredAccessHint category={category} />
                            ) : null}
                            <CardBody>
                                {hasMetrics ? (
                                    <>
                                        <DescriptionList
                                            isCompact
                                            isHorizontal
                                            horizontalTermWidthModifier={{
                                                default: '15ch',
                                            }}
                                            columnModifier={{
                                                default: '1Col',
                                            }}
                                        >
                                            <DescriptionListGroup>
                                                <DescriptionListTerm>
                                                    Gathering period
                                                </DescriptionListTerm>
                                                <DescriptionListDescription>
                                                    {period ? (
                                                        <>
                                                            {period}&nbsp;
                                                            {pluralize('minute', period)}
                                                        </>
                                                    ) : (
                                                        '0 minutes (disabled)'
                                                    )}
                                                </DescriptionListDescription>
                                            </DescriptionListGroup>
                                        </DescriptionList>
                                        <PrometheusMetricsTable
                                            descriptors={descriptors}
                                            category={category}
                                            onCustomChange={undefined}
                                        />
                                    </>
                                ) : (
                                    <EmptyState titleText="No metrics configured" variant="xs">
                                        <EmptyStateBody>
                                            Edit the configuration, or call <code>/v1/config</code>{' '}
                                            API to add custom metrics.
                                        </EmptyStateBody>
                                    </EmptyState>
                                )}
                            </CardBody>
                        </Tab>
                    );
                })}
            </Tabs>
        </Card>
    );
}
