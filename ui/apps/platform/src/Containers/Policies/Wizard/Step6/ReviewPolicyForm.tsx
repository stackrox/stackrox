import { useEffect, useState } from 'react';
import type { ReactElement } from 'react';
import { Alert, Button, Divider, Flex, FlexItem, Spinner, Title } from '@patternfly/react-core';
import { useFormikContext } from 'formik';

import { checkDryRun, startDryRun } from 'services/PoliciesService';
import type { DryRunAlert } from 'services/PoliciesService';
import type { ClientPolicy } from 'types/policy.proto';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

import {
    getClientWizardPolicy,
    getServerPolicy,
    isRuntimePolicy,
} from '../../policies.utils';
import PolicyDetailContent from '../../Detail/PolicyDetailContent';
import PreviewViolations from './PreviewViolations';

import './ReviewPolicyForm.css';

const buildAndDeployPreviewMessage =
    'The policy settings you have selected will generate violations for the Build or Deploy lifecycle stages. Runtime violations are not available in this preview because they are generated in response to future events.';
const runtimeOnlyPreviewMessage =
    'Runtime violations are not available in this preview because they are generated in response to future events.';

type ReviewPolicyFormProps = {
    isBadRequest: boolean;
    policyErrorMessage: string;
    setIsBadRequest: (isBadRequest: boolean) => void;
    setIsValidOnServer: (isValidOnServer: boolean) => void;
    setPolicyErrorMessage: (message: string) => void;
};

function ReviewPolicyForm({
    isBadRequest,
    policyErrorMessage,
    setIsBadRequest,
    setIsValidOnServer,
    setPolicyErrorMessage,
}: ReviewPolicyFormProps): ReactElement {
    const { values } = useFormikContext<ClientPolicy>();

    const [showPolicyResults, setShowPolicyResults] = useState(true);
    const [isRunningDryRun, setIsRunningDryRun] = useState(false);
    const [jobIdOfDryRun, setJobIdOfDryRun] = useState('');
    const [counterToCheckDryRun, setCounterToCheckDryRun] = useState(0);
    const [checkDryRunErrorMessage, setCheckDryRunErrorMessage] = useState('');
    const [alertsFromDryRun, setAlertsFromDryRun] = useState<DryRunAlert[]>([]);

    const isRuntimeOnlyPolicy = isRuntimePolicy(values.lifecycleStages);

    // Start "dry run" job for preview of violations.
    useEffect(() => {
        setPolicyErrorMessage('');
        setIsBadRequest(false);
        setCheckDryRunErrorMessage('');
        setAlertsFromDryRun([]);
        setJobIdOfDryRun('');
        setCounterToCheckDryRun(0);

        if (isRuntimeOnlyPolicy) {
            setIsRunningDryRun(false);
            setIsValidOnServer(true);
            return;
        }

        setIsValidOnServer(false);
        setIsRunningDryRun(true);

        startDryRun(getServerPolicy(values))
            .then((jobId) => {
                setIsValidOnServer(true);
                setJobIdOfDryRun(jobId);
            })
            .catch((error) => {
                setIsRunningDryRun(false);
                setPolicyErrorMessage(getAxiosErrorMessage(error));
                if (error.response?.status === 400) {
                    setIsBadRequest(true);
                }
            });
    }, [isRuntimeOnlyPolicy, setIsBadRequest, setIsValidOnServer, setPolicyErrorMessage, values]);

    // Poll "dry run" job for preview of violations.
    useEffect(() => {
        if (jobIdOfDryRun) {
            checkDryRun(jobIdOfDryRun)
                .then(({ pending, result }) => {
                    if (pending) {
                        // To make another request, increment counterToCheckDryRun which is in useEffect dependencies.
                        setCounterToCheckDryRun((counter) => counter + 1);
                    } else {
                        setIsRunningDryRun(false);
                        setJobIdOfDryRun('');
                        setCounterToCheckDryRun(0);
                        setAlertsFromDryRun(result.alerts);
                    }
                })
                .catch((error) => {
                    setIsRunningDryRun(false);
                    setCheckDryRunErrorMessage(getAxiosErrorMessage(error));
                    setJobIdOfDryRun('');
                    setCounterToCheckDryRun(0);
                });
        }
    }, [jobIdOfDryRun, counterToCheckDryRun]);

    /*
     * flex_1 so columns have equal width.
     * alignSelfStretch so columns have equal height for border.
     */

    return (
        <Flex
            spaceItems={{ default: 'spaceItemsNone' }}
            fullWidth={{ default: 'fullWidth' }}
            flexWrap={{ default: 'nowrap' }}
        >
            <Flex
                direction={{ default: 'column' }}
                spaceItems={{ default: 'spaceItemsNone' }}
                fullWidth={{ default: 'fullWidth' }}
            >
                <Flex
                    flex={{ default: 'flex_1' }}
                    direction={{ default: 'column' }}
                    alignSelf={{ default: 'alignSelfStretch' }}
                    className="review-policy pf-v6-u-p-lg"
                >
                    <Flex direction={{ default: 'column', xl: 'row' }}>
                        <FlexItem flex={{ default: 'flex_1' }}>
                            <Title headingLevel="h2">Review policy</Title>
                            <div className="pf-v6-u-mt-sm">
                                Review policy settings and violations.
                            </div>
                        </FlexItem>
                        <FlexItem
                            className="pf-v6-u-pr-md"
                            alignSelf={{ default: 'alignSelfCenter' }}
                        >
                            <Button
                                variant="secondary"
                                onClick={() => setShowPolicyResults((prev) => !prev)}
                            >
                                Preview policy violations
                            </Button>
                        </FlexItem>
                    </Flex>
                    {policyErrorMessage && (
                        <Alert
                            title={isBadRequest ? 'Policy is invalid' : 'Policy request failure'}
                            component="p"
                            variant="danger"
                            isInline
                        >
                            {policyErrorMessage}
                        </Alert>
                    )}
                </Flex>
                <Divider component="div" />
                <FlexItem className="pf-v6-u-p-lg">
                    {/*
                      Round-trip through server format so scope/exclusions match what will be
                      saved, then convert back to client ValueObj shape for criteria display.
                      Passing getServerPolicy(values) alone leaves compound fields like
                      Disallowed Annotation as "key=value" strings, so Review shows Key/Value swapped.
                    */}
                    <PolicyDetailContent
                        policy={getClientWizardPolicy(getServerPolicy(values))}
                        isReview
                    />
                </FlexItem>
            </Flex>
            {showPolicyResults && (
                <>
                    <Divider component="div" orientation={{ default: 'vertical' }} />
                    <Flex
                        direction={{ default: 'column' }}
                        alignSelf={{ default: 'alignSelfStretch' }}
                        className="preview-violations pf-v6-u-p-lg pf-v6-u-w-50"
                    >
                        <Title headingLevel="h2">Preview violations</Title>
                        <div className="pf-v6-u-mb-md pf-v6-u-mt-sm">
                            {isRuntimeOnlyPolicy
                                ? runtimeOnlyPreviewMessage
                                : buildAndDeployPreviewMessage}
                        </div>
                        {!isRuntimeOnlyPolicy && (
                            <div className="pf-v6-u-mb-md">
                                Before you save the policy, verify that the violations seem
                                accurate.
                            </div>
                        )}
                        {values.disabled && (
                            <Alert
                                className="pf-v6-u-mb-md"
                                isInline
                                variant="info"
                                title="Policy disabled"
                                component="p"
                            >
                                <p>Violations will not be generated unless the policy is enabled</p>
                            </Alert>
                        )}
                        <Divider component="div" />
                        {isRuntimeOnlyPolicy ? (
                            <Alert
                                title="Preview inactive for runtime policies"
                                component="p"
                                variant="info"
                                isInline
                            >
                                Runtime policy violations will be generated only after the policy is
                                saved and enabled.
                            </Alert>
                        ) : isRunningDryRun ? (
                            <Flex justifyContent={{ default: 'justifyContentCenter' }}>
                                <FlexItem>
                                    <Spinner />
                                </FlexItem>
                            </Flex>
                        ) : checkDryRunErrorMessage ? (
                            <Alert
                                title="Violations request failure"
                                component="p"
                                variant="warning"
                                isInline
                            >
                                {checkDryRunErrorMessage}
                            </Alert>
                        ) : (
                            <PreviewViolations
                                alertsFromDryRun={alertsFromDryRun}
                                noViolationsMessage="No deployments have Build or Deploy type violations."
                            />
                        )}
                    </Flex>
                </>
            )}
        </Flex>
    );
}

export default ReviewPolicyForm;
