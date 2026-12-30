import type { ClientPolicy, Policy } from 'types/policy.proto';
import {
    containerTypeFilterApplies,
    formatValueStr,
    formatWorkloadKindExclusionMessage,
    formatWorkloadKindList,
    getClientWizardPolicy,
    getEmptyPolicyFieldCard,
    getLifeCyclesUpdates,
    getPolicyOriginLabel,
    getServerPolicy,
    initialExcludedDeployment,
    initialPolicy,
    initialScope,
    isExcludedDeploymentScopeEmpty,
    parseValueStr,
} from './policies.utils';

describe('policies.utils', () => {
    describe('getClientWizardPolicy', () => {
        test('should return a client policy object from a server policy object', () => {
            const serverPolicy: Policy = {
                id: 'e73359bd-68d0-48d6-8e3c-f81cf85e2574',
                name: 'Test policy',
                description: 'a description',
                rationale: 'Rationale here',
                remediation: 'Guidance here',
                disabled: false,
                categories: ['Cryptocurrency Mining', 'System Modification'],
                lifecycleStages: ['BUILD', 'DEPLOY'],
                eventSource: 'NOT_APPLICABLE',
                exclusions: [
                    {
                        name: '',
                        deployment: {
                            name: 'archlinux',
                            scope: {
                                cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                                namespace: 'kube-*',
                                label: { key: 'app', value: 'archlinux' },
                                namespaceLabel: { key: 'namespace-key', value: 'namespace-value' },
                                clusterLabel: { key: 'cluster-key', value: 'cluster-value' },
                            },
                        },
                        image: null,
                        expiration: null,
                    },
                    {
                        name: '',
                        image: { name: 'docker.io/library/archlinux:latest' },
                        deployment: null,
                        expiration: null,
                    },
                    {
                        name: '',
                        image: { name: 'docker.io/library/ghost:latest' },
                        deployment: null,
                        expiration: null,
                    },
                ],
                scope: [
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing',
                        label: { key: 'app', value: 'include1' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value1' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value1' },
                    },
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing2',
                        label: { key: 'app', value: 'include2' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value2' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value2' },
                    },
                ],
                severity: 'LOW_SEVERITY',
                enforcementActions: [],
                notifiers: ['10a830c7-dc0b-4d9e-9505-4ae3b72d6b50'],
                lastUpdated: '2024-08-08T19:27:43.987955873Z',
                SORTName: 'Test policy',
                SORTLifecycleStage: 'BUILD,DEPLOY',
                SORTEnforcement: false,
                policyVersion: '1.1',
                policySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Dockerfile Line',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'ENV=myapp=test' }, { value: 'USER=root' }],
                            },
                            {
                                fieldName: 'Image Signature Verified By',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'io.stackrox.signatureintegration.bef8ab45-2f06-4937-9a97-5c8b5b049f54',
                                    },
                                ],
                            },
                            {
                                fieldName: 'Environment Variable',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'RAW=SOMEVAR=val_with=equals',
                                    },
                                    {
                                        value: 'RAW=OTHERVAR=normal_value',
                                    },
                                ],
                            },
                        ],
                    },
                    {
                        sectionName: 'Policy Section 2',
                        policyGroups: [
                            {
                                fieldName: 'Image Remote',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'library/nginx' }],
                            },
                            {
                                fieldName: 'CVSS',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: '>=5' }],
                            },
                        ],
                    },
                ],
                mitreAttackVectors: [
                    { tactic: 'TA0002', techniques: ['T1053.003'] },
                    { tactic: 'TA0004', techniques: ['T1037.003', 'T1037.001'] },
                ],
                criteriaLocked: false,
                mitreVectorsLocked: false,
                isDefault: false,
                source: 'IMPERATIVE',
                evaluationFilter: null,
            };

            const clientPolicy: ClientPolicy = {
                id: 'e73359bd-68d0-48d6-8e3c-f81cf85e2574',
                name: 'Test policy',
                description: 'a description',
                rationale: 'Rationale here',
                remediation: 'Guidance here',
                disabled: false,
                categories: ['Cryptocurrency Mining', 'System Modification'],
                lifecycleStages: ['BUILD', 'DEPLOY'],
                eventSource: 'NOT_APPLICABLE',
                exclusions: [
                    {
                        name: '',
                        deployment: {
                            name: 'archlinux',
                            scope: {
                                cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                                namespace: 'kube-*',
                                label: { key: 'app', value: 'archlinux' },
                                namespaceLabel: { key: 'namespace-key', value: 'namespace-value' },
                                clusterLabel: { key: 'cluster-key', value: 'cluster-value' },
                            },
                        },
                        image: null,
                        expiration: null,
                    },
                    {
                        name: '',
                        image: { name: 'docker.io/library/archlinux:latest' },
                        deployment: null,
                        expiration: null,
                    },
                    {
                        name: '',
                        image: { name: 'docker.io/library/ghost:latest' },
                        deployment: null,
                        expiration: null,
                    },
                ],
                scope: [
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing',
                        label: { key: 'app', value: 'include1' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value1' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value1' },
                    },
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing2',
                        label: { key: 'app', value: 'include2' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value2' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value2' },
                    },
                ],
                severity: 'LOW_SEVERITY',
                enforcementActions: [],
                notifiers: ['10a830c7-dc0b-4d9e-9505-4ae3b72d6b50'],
                lastUpdated: '2024-08-08T19:27:43.987955873Z',
                SORTName: 'Test policy',
                SORTLifecycleStage: 'BUILD,DEPLOY',
                SORTEnforcement: false,
                policyVersion: '1.1',
                policySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Dockerfile Line',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    { key: 'ENV', value: 'myapp=test' },
                                    { key: 'USER', value: 'root' },
                                ],
                            },
                            {
                                fieldName: 'Image Signature Verified By',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        arrayValue: [
                                            'io.stackrox.signatureintegration.bef8ab45-2f06-4937-9a97-5c8b5b049f54',
                                        ],
                                    },
                                ],
                            },
                            {
                                fieldName: 'Environment Variable',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        source: 'RAW',
                                        key: 'SOMEVAR',
                                        value: 'val_with=equals',
                                    },
                                    {
                                        source: 'RAW',
                                        key: 'OTHERVAR',
                                        value: 'normal_value',
                                    },
                                ],
                            },
                        ],
                    },
                    {
                        sectionName: 'Policy Section 2',
                        policyGroups: [
                            {
                                fieldName: 'Image Remote',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'library/nginx' }],
                            },
                            {
                                fieldName: 'CVSS',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ key: '>=', value: '5' }],
                            },
                        ],
                    },
                ],
                mitreAttackVectors: [
                    { tactic: 'TA0002', techniques: ['T1053.003'] },
                    { tactic: 'TA0004', techniques: ['T1037.003', 'T1037.001'] },
                ],
                criteriaLocked: false,
                mitreVectorsLocked: false,
                isDefault: false,
                excludedImageNames: [
                    'docker.io/library/archlinux:latest',
                    'docker.io/library/ghost:latest',
                ],
                excludedDeploymentScopes: [
                    {
                        name: 'archlinux',
                        scope: {
                            cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                            namespace: 'kube-*',
                            label: { key: 'app', value: 'archlinux' },
                            namespaceLabel: { key: 'namespace-key', value: 'namespace-value' },
                            clusterLabel: { key: 'cluster-key', value: 'cluster-value' },
                        },
                    },
                ],
                excludedWorkloadKinds: [],
                serverPolicySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Dockerfile Line',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'ENV=myapp=test' }, { value: 'USER=root' }],
                            },
                            {
                                fieldName: 'Image Signature Verified By',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'io.stackrox.signatureintegration.bef8ab45-2f06-4937-9a97-5c8b5b049f54',
                                    },
                                ],
                            },
                            {
                                fieldName: 'Environment Variable',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'RAW=SOMEVAR=val_with=equals',
                                    },
                                    {
                                        value: 'RAW=OTHERVAR=normal_value',
                                    },
                                ],
                            },
                        ],
                    },
                    {
                        sectionName: 'Policy Section 2',
                        policyGroups: [
                            {
                                fieldName: 'Image Remote',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'library/nginx' }],
                            },
                            {
                                fieldName: 'CVSS',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: '>=5' }],
                            },
                        ],
                    },
                ],
                source: 'IMPERATIVE',
                evaluationFilter: null,
            };

            expect(getClientWizardPolicy(serverPolicy)).toEqual(clientPolicy);
        });
    });

    describe('getServerPolicy', () => {
        test('should return a server policy object from a client policy object', () => {
            const serverPolicy: Policy = {
                id: 'e73359bd-68d0-48d6-8e3c-f81cf85e2574',
                name: 'Test policy',
                description: 'a description',
                rationale: 'Rationale here',
                remediation: 'Guidance here',
                disabled: false,
                categories: ['Cryptocurrency Mining', 'System Modification'],
                lifecycleStages: ['BUILD', 'DEPLOY'],
                eventSource: 'NOT_APPLICABLE',
                exclusions: [
                    {
                        deployment: {
                            name: 'archlinux',
                            scope: {
                                cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                                namespace: 'kube-*',
                                label: { key: 'app', value: 'archlinux' },
                                namespaceLabel: { key: 'namespace-key', value: 'namespace-value' },
                                clusterLabel: { key: 'cluster-key', value: 'cluster-value' },
                            },
                        },
                        image: null,
                    },
                    {
                        image: {
                            name: 'docker.io/library/archlinux:latest',
                        },
                        deployment: null,
                    },
                    {
                        image: { name: 'docker.io/library/ghost:latest' },
                        deployment: null,
                    },
                ],
                scope: [
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing',
                        label: { key: 'app', value: 'include1' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value1' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value1' },
                    },
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing2',
                        label: { key: 'app', value: 'include2' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value2' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value2' },
                    },
                ],
                severity: 'LOW_SEVERITY',
                enforcementActions: [],
                notifiers: ['10a830c7-dc0b-4d9e-9505-4ae3b72d6b50'],
                lastUpdated: '2024-08-08T19:27:43.987955873Z',
                SORTName: 'Test policy',
                SORTLifecycleStage: 'BUILD,DEPLOY',
                SORTEnforcement: false,
                policyVersion: '1.1',
                policySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Dockerfile Line',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'ENV=myapp=test' }, { value: 'USER=root' }],
                            },
                            {
                                fieldName: 'Image Signature Verified By',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'io.stackrox.signatureintegration.bef8ab45-2f06-4937-9a97-5c8b5b049f54',
                                    },
                                ],
                            },
                            {
                                fieldName: 'Environment Variable',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'RAW=SOMEVAR=val_with=equals',
                                    },
                                    {
                                        value: 'RAW=OTHERVAR=normal_value',
                                    },
                                ],
                            },
                        ],
                    },
                    {
                        sectionName: 'Policy Section 2',
                        policyGroups: [
                            {
                                fieldName: 'Image Remote',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'library/nginx' }],
                            },
                            {
                                fieldName: 'CVSS',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: '>=5' }],
                            },
                        ],
                    },
                ],
                mitreAttackVectors: [
                    { tactic: 'TA0002', techniques: ['T1053.003'] },
                    { tactic: 'TA0004', techniques: ['T1037.003', 'T1037.001'] },
                ],
                criteriaLocked: false,
                mitreVectorsLocked: false,
                isDefault: false,
                source: 'IMPERATIVE',
                evaluationFilter: null,
            };

            const clientPolicy: ClientPolicy = {
                id: 'e73359bd-68d0-48d6-8e3c-f81cf85e2574',
                name: 'Test policy',
                description: 'a description',
                rationale: 'Rationale here',
                remediation: 'Guidance here',
                disabled: false,
                categories: ['Cryptocurrency Mining', 'System Modification'],
                lifecycleStages: ['BUILD', 'DEPLOY'],
                eventSource: 'NOT_APPLICABLE',
                exclusions: [
                    {
                        name: '',
                        deployment: {
                            name: 'archlinux',
                            scope: {
                                cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                                namespace: 'kube-*',
                                label: { key: 'app', value: 'archlinux' },
                                namespaceLabel: { key: 'namespace-key', value: 'namespace-value' },
                                clusterLabel: { key: 'cluster-key', value: 'cluster-value' },
                            },
                        },
                        image: null,
                        expiration: null,
                    },
                    {
                        name: '',
                        deployment: null,
                        image: { name: 'docker.io/library/archlinux:latest' },
                        expiration: null,
                    },
                    {
                        name: '',
                        deployment: null,
                        image: { name: 'docker.io/library/ghost:latest' },
                        expiration: null,
                    },
                ],
                scope: [
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing',
                        label: { key: 'app', value: 'include1' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value1' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value1' },
                    },
                    {
                        cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                        namespace: 'ui-testing2',
                        label: { key: 'app', value: 'include2' },
                        namespaceLabel: { key: 'namespace-key', value: 'namespace-value2' },
                        clusterLabel: { key: 'cluster-key', value: 'cluster-value2' },
                    },
                ],
                severity: 'LOW_SEVERITY',
                enforcementActions: [],
                notifiers: ['10a830c7-dc0b-4d9e-9505-4ae3b72d6b50'],
                lastUpdated: '2024-08-08T19:27:43.987955873Z',
                SORTName: 'Test policy',
                SORTLifecycleStage: 'BUILD,DEPLOY',
                SORTEnforcement: false,
                policyVersion: '1.1',
                policySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Dockerfile Line',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    { key: 'ENV', value: 'myapp=test' },
                                    { key: 'USER', value: 'root' },
                                ],
                            },
                            {
                                fieldName: 'Image Signature Verified By',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        arrayValue: [
                                            'io.stackrox.signatureintegration.bef8ab45-2f06-4937-9a97-5c8b5b049f54',
                                        ],
                                    },
                                ],
                            },
                            {
                                fieldName: 'Environment Variable',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        source: 'RAW',
                                        key: 'SOMEVAR',
                                        value: 'val_with=equals',
                                    },
                                    {
                                        source: 'RAW',
                                        key: 'OTHERVAR',
                                        value: 'normal_value',
                                    },
                                ],
                            },
                        ],
                    },
                    {
                        sectionName: 'Policy Section 2',
                        policyGroups: [
                            {
                                fieldName: 'Image Remote',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'library/nginx' }],
                            },
                            {
                                fieldName: 'CVSS',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ key: '>=', value: '5' }],
                            },
                        ],
                    },
                ],
                mitreAttackVectors: [
                    { tactic: 'TA0002', techniques: ['T1053.003'] },
                    { tactic: 'TA0004', techniques: ['T1037.003', 'T1037.001'] },
                ],
                criteriaLocked: false,
                mitreVectorsLocked: false,
                isDefault: false,
                excludedImageNames: [
                    'docker.io/library/archlinux:latest',
                    'docker.io/library/ghost:latest',
                ],
                excludedDeploymentScopes: [
                    {
                        name: 'archlinux',
                        scope: {
                            cluster: '5c5c9aae-9c92-4648-88a2-9e593c225fa1',
                            namespace: 'kube-*',
                            label: { key: 'app', value: 'archlinux' },
                            namespaceLabel: { key: 'namespace-key', value: 'namespace-value' },
                            clusterLabel: { key: 'cluster-key', value: 'cluster-value' },
                        },
                    },
                ],
                excludedWorkloadKinds: [],
                serverPolicySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Dockerfile Line',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'ENV=myapp=test' }, { value: 'USER=root' }],
                            },
                            {
                                fieldName: 'Image Signature Verified By',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'io.stackrox.signatureintegration.bef8ab45-2f06-4937-9a97-5c8b5b049f54',
                                    },
                                ],
                            },
                            {
                                fieldName: 'Environment Variable',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [
                                    {
                                        value: 'RAW=SOMEVAR=val_with=equals',
                                    },
                                    {
                                        value: 'RAW=OTHERVAR=normal_value',
                                    },
                                ],
                            },
                        ],
                    },
                    {
                        sectionName: 'Policy Section 2',
                        policyGroups: [
                            {
                                fieldName: 'Image Remote',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: 'library/nginx' }],
                            },
                            {
                                fieldName: 'CVSS',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ value: '>=5' }],
                            },
                        ],
                    },
                ],
                source: 'IMPERATIVE',
                evaluationFilter: null,
            };

            expect(getServerPolicy(clientPolicy)).toEqual(serverPolicy);
        });

        test('normalizes all-empty exclusion deployment scope to null for server policy', () => {
            const clientPolicy = {
                id: 'e73359bd-68d0-48d6-8e3c-f81cf85e2574',
                name: 'Test policy',
                description: 'a description',
                rationale: 'Rationale here',
                remediation: 'Guidance here',
                disabled: false,
                categories: ['Cryptocurrency Mining'],
                lifecycleStages: ['DEPLOY'] as const,
                eventSource: 'NOT_APPLICABLE' as const,
                exclusions: [],
                scope: [],
                excludedImageNames: [],
                excludedDeploymentScopes: [
                    {
                        name: 'nginx',
                        scope: initialExcludedDeployment.scope,
                    },
                ],
                excludedWorkloadKinds: [],
                serverPolicySections: [],
                policySections: [],
                severity: 'LOW_SEVERITY' as const,
                enforcementActions: [],
                notifiers: [],
                lastUpdated: null,
                SORTName: '',
                SORTLifecycleStage: '',
                SORTEnforcement: false,
                mitreAttackVectors: [],
                criteriaLocked: false,
                mitreVectorsLocked: false,
                isDefault: false,
                policyVersion: '1.1',
                source: 'IMPERATIVE' as const,
                evaluationFilter: null,
            } satisfies ClientPolicy;

            const serverPolicy = getServerPolicy(clientPolicy);

            expect(serverPolicy.exclusions?.[0]?.deployment?.scope).toBeNull();
            expect(serverPolicy.exclusions?.[0]?.deployment?.name).toBe('nginx');
        });

        test('trims exclusion scope label key/value so whitespace-only becomes null scope', () => {
            const clientPolicy = {
                id: 'e73359bd-68d0-48d6-8e3c-f81cf85e2574',
                name: 'Test policy',
                description: 'a description',
                rationale: 'Rationale here',
                remediation: 'Guidance here',
                disabled: false,
                categories: ['Cryptocurrency Mining'],
                lifecycleStages: ['DEPLOY'] as const,
                eventSource: 'NOT_APPLICABLE' as const,
                exclusions: [],
                scope: [],
                excludedImageNames: [],
                excludedDeploymentScopes: [
                    {
                        name: 'nginx',
                        scope: {
                            cluster: '',
                            clusterLabel: null,
                            namespace: '',
                            namespaceLabel: null,
                            label: { key: '   ', value: '  ' },
                        },
                    },
                ],
                excludedWorkloadKinds: [],
                serverPolicySections: [],
                policySections: [],
                severity: 'LOW_SEVERITY' as const,
                enforcementActions: [],
                notifiers: [],
                lastUpdated: null,
                SORTName: '',
                SORTLifecycleStage: '',
                SORTEnforcement: false,
                mitreAttackVectors: [],
                criteriaLocked: false,
                mitreVectorsLocked: false,
                isDefault: false,
                policyVersion: '1.1',
                source: 'IMPERATIVE' as const,
                evaluationFilter: null,
            } satisfies ClientPolicy;

            expect(getServerPolicy(clientPolicy).exclusions?.[0]?.deployment?.scope).toBeNull();
        });

        test('serializes selected workload kinds as a single exclude-by-kind exclusion', () => {
            const serverPolicy = getServerPolicy({
                ...initialPolicy,
                excludedWorkloadKinds: ['JOB', 'CRON_JOB'],
            });

            expect(serverPolicy.exclusions).toEqual([
                {
                    deployment: null,
                    image: null,
                    excludeByKind: { kinds: ['CRON_JOB', 'JOB'] },
                },
            ]);
            expect(getClientWizardPolicy(serverPolicy).excludedWorkloadKinds).toEqual([
                'CRON_JOB',
                'JOB',
            ]);
        });

        test('splits a combined image and kind exclusion into client fields', () => {
            const serverPolicy = getServerPolicy(initialPolicy);
            serverPolicy.exclusions = [
                {
                    deployment: null,
                    image: { name: 'nginx' },
                    excludeByKind: { kinds: ['JOB'] },
                },
            ];

            const clientPolicy = getClientWizardPolicy(serverPolicy);

            expect(clientPolicy.excludedImageNames).toEqual(['nginx']);
            expect(clientPolicy.excludedWorkloadKinds).toEqual(['JOB']);
            expect(getServerPolicy(clientPolicy).exclusions).toEqual([
                {
                    deployment: null,
                    image: null,
                    excludeByKind: { kinds: ['JOB'] },
                },
                {
                    image: { name: 'nginx' },
                    deployment: null,
                },
            ]);
        });
    });

    describe('isExcludedDeploymentScopeEmpty', () => {
        test('returns true for null and initialScope (empty PolicyScope)', () => {
            expect(isExcludedDeploymentScopeEmpty(null)).toBe(true);
            expect(isExcludedDeploymentScopeEmpty(initialScope)).toBe(true);
        });

        test('returns false when cluster, namespace, or label is set', () => {
            expect(
                isExcludedDeploymentScopeEmpty({
                    cluster: 'id',
                    clusterLabel: null,
                    namespace: '',
                    namespaceLabel: null,
                    label: null,
                })
            ).toBe(false);
            expect(
                isExcludedDeploymentScopeEmpty({
                    cluster: '',
                    clusterLabel: null,
                    namespace: 'ns',
                    namespaceLabel: null,
                    label: null,
                })
            ).toBe(false);
            expect(
                isExcludedDeploymentScopeEmpty({
                    cluster: '',
                    clusterLabel: null,
                    namespace: '',
                    namespaceLabel: null,
                    label: { key: 'k', value: '' },
                })
            ).toBe(false);
        });
    });

    describe('getPolicyOriginLabel', () => {
        it('should return the origin display value for a policy', () => {
            expect(
                getPolicyOriginLabel({ isDefault: true, source: 'IMPERATIVE' } as const)
            ).toEqual('System');
            expect(
                getPolicyOriginLabel({ isDefault: false, source: 'IMPERATIVE' } as const)
            ).toEqual('Locally managed');
            expect(
                getPolicyOriginLabel({ isDefault: true, source: 'DECLARATIVE' } as const)
            ).toEqual('System');
            expect(
                getPolicyOriginLabel({ isDefault: false, source: 'DECLARATIVE' } as const)
            ).toEqual('Externally managed');
        });
    });

    describe('getLifeCyclesUpdates', () => {
        it('should add another lifecycle without modifying other values', () => {
            expect(
                getLifeCyclesUpdates(
                    {
                        lifecycleStages: ['BUILD'],
                        eventSource: 'NOT_APPLICABLE',
                        enforcementActions: ['FAIL_BUILD_ENFORCEMENT'],
                        excludedImageNames: ['docker.io/library/archlinux:latest'],
                        excludedWorkloadKinds: ['CRON_JOB'],
                    },
                    ['BUILD', 'DEPLOY']
                )
            ).toEqual({
                lifecycleStages: ['BUILD', 'DEPLOY'],
                eventSource: 'NOT_APPLICABLE',
                enforcementActions: ['FAIL_BUILD_ENFORCEMENT'],
                excludedImageNames: ['docker.io/library/archlinux:latest'],
                excludedWorkloadKinds: ['CRON_JOB'],
            });
        });

        it('should clear the excluded image names and build enforcement action when the build lifecycle is removed', () => {
            expect(
                getLifeCyclesUpdates(
                    {
                        lifecycleStages: ['BUILD', 'DEPLOY'],
                        eventSource: 'NOT_APPLICABLE',
                        excludedImageNames: ['docker.io/library/archlinux:latest'],
                        excludedWorkloadKinds: ['JOB'],
                        enforcementActions: ['FAIL_BUILD_ENFORCEMENT', 'SCALE_TO_ZERO_ENFORCEMENT'],
                    },
                    ['DEPLOY']
                )
            ).toEqual({
                lifecycleStages: ['DEPLOY'],
                eventSource: 'NOT_APPLICABLE',
                enforcementActions: ['SCALE_TO_ZERO_ENFORCEMENT'],
                excludedImageNames: [],
                excludedWorkloadKinds: ['JOB'],
            });
        });

        it('should clear the deployment enforcement actions when the deploy lifecycle is removed', () => {
            expect(
                getLifeCyclesUpdates(
                    {
                        lifecycleStages: ['BUILD', 'DEPLOY'],
                        eventSource: 'NOT_APPLICABLE',
                        enforcementActions: ['FAIL_BUILD_ENFORCEMENT', 'SCALE_TO_ZERO_ENFORCEMENT'],
                        excludedImageNames: ['docker.io/library/archlinux:latest'],
                        excludedWorkloadKinds: ['CRON_JOB', 'JOB'],
                    },
                    ['BUILD']
                )
            ).toEqual({
                lifecycleStages: ['BUILD'],
                eventSource: 'NOT_APPLICABLE',
                enforcementActions: ['FAIL_BUILD_ENFORCEMENT'],
                excludedImageNames: ['docker.io/library/archlinux:latest'],
                excludedWorkloadKinds: [],
            });
        });
    });

    describe('Disallowed Annotation policy values', () => {
        it('keeps key and value ordered through server and client conversion', () => {
            const annotationKey = 'admission.stackrox.io/break-glass';
            const annotationValue = 'ticket-1234';

            expect(formatValueStr({ key: annotationKey, value: annotationValue }, 'Disallowed Annotation')).toEqual(
                `${annotationKey}=${annotationValue}`
            );
            expect(parseValueStr(`${annotationKey}=${annotationValue}`, 'Disallowed Annotation')).toEqual({
                key: annotationKey,
                value: annotationValue,
            });

            const clientPolicy: ClientPolicy = {
                ...initialPolicy,
                lifecycleStages: ['DEPLOY'],
                policySections: [
                    {
                        sectionName: 'Policy Section 1',
                        policyGroups: [
                            {
                                fieldName: 'Disallowed Annotation',
                                booleanOperator: 'OR',
                                negate: false,
                                values: [{ key: annotationKey, value: annotationValue }],
                            },
                        ],
                    },
                ],
            };

            const roundTripped = getClientWizardPolicy(getServerPolicy(clientPolicy));
            expect(roundTripped.policySections[0].policyGroups[0].values[0]).toEqual({
                key: annotationKey,
                value: annotationValue,
            });
        });
    });

    describe('EPSS policy values', () => {
        it('parses and formats a percent comparison', () => {
            expect(parseValueStr('>=75', 'EPSS')).toEqual({ key: '>=', value: '75' });
            expect(parseValueStr('75', 'EPSS')).toEqual({ key: '=', value: '75' });
            expect(formatValueStr({ key: '=', value: '75' }, 'EPSS')).toEqual('75');
            expect(formatValueStr({ key: '>=', value: '50' }, 'EPSS')).toEqual('>=50');
        });

        it('starts a new EPSS criterion with an empty comparator and value', () => {
            const card = getEmptyPolicyFieldCard({ name: 'EPSS' });
            expect(card.values).toEqual([{ value: '' }]);
        });
    });

    describe('containerTypeFilterApplies', () => {
        it('applies to deploy-time policies and runtime policies with a deployment event source', () => {
            expect(containerTypeFilterApplies(['DEPLOY'], 'NOT_APPLICABLE')).toBe(true);
            expect(containerTypeFilterApplies(['BUILD', 'DEPLOY'], 'NOT_APPLICABLE')).toBe(true);
            expect(containerTypeFilterApplies(['RUNTIME'], 'DEPLOYMENT_EVENT')).toBe(true);
            expect(containerTypeFilterApplies(['BUILD'], 'NOT_APPLICABLE')).toBe(false);
            expect(containerTypeFilterApplies(['RUNTIME'], 'NOT_APPLICABLE')).toBe(false);
            expect(containerTypeFilterApplies(['RUNTIME'], 'AUDIT_LOG_EVENT')).toBe(false);
            expect(containerTypeFilterApplies(['RUNTIME'], 'NODE_EVENT')).toBe(false);
            expect(containerTypeFilterApplies([], 'NOT_APPLICABLE')).toBe(false);
        });
    });

    describe('workload kind exclusion displayed text', () => {
        test('formats review labels and wizard info text', () => {
            expect(formatWorkloadKindList(['JOB', 'CRON_JOB'])).toEqual('CronJobs, Jobs');
            expect(formatWorkloadKindExclusionMessage([])).toEqual(
                'Policy will not exclude any workload kinds.'
            );
            expect(formatWorkloadKindExclusionMessage(['JOB'])).toEqual(
                'Policy will exclude Jobs.'
            );
            expect(formatWorkloadKindExclusionMessage(['CRON_JOB', 'JOB'])).toEqual(
                'Policy will exclude CronJobs and Jobs.'
            );
        });
    });
});
