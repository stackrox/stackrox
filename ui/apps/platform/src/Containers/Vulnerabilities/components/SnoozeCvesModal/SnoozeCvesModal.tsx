import {
    Alert,
    Button,
    Content,
    Flex,
    Form,
    FormGroup,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
    Radio,
} from '@patternfly/react-core';
import { useFormik } from 'formik';
import type { FormikHelpers } from 'formik';

import { durations, snoozeDurations } from 'constants/timeWindows';
import useRestMutation from 'hooks/useRestMutation';
import { suppressVulns, unsuppressVulns } from 'services/VulnerabilitiesService';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';
import type { ValueOf } from 'utils/type.utils';
import type { SnoozeAction, SnoozeableCveType } from './useSnoozeCveModal';

const durationOptions = ['DAY', 'WEEK', 'MONTH', 'UNSET'] as const;

type FormValues = {
    cves: string[];
    duration: ValueOf<typeof durations>;
};

const ariaLabelledBy = 'snooze-CVEs-title';

export type SnoozeCvesModalProps = {
    action: SnoozeAction;
    cveType: SnoozeableCveType;
    cves: { cve: string }[];
    onSuccess: (action: SnoozeAction, duration: ValueOf<typeof durations>) => void;
    onClose: () => void;
};

function SnoozeCvesModal({ action, cveType, cves, onSuccess, onClose }: SnoozeCvesModalProps) {
    const { error, mutate, isSuccess, isError } = useRestMutation<FormValues, unknown>(
        ({ cves, duration }) => {
            return action === 'SNOOZE'
                ? suppressVulns(cveType, cves, duration)
                : unsuppressVulns(cveType, cves);
        }
    );

    const { values, setFieldValue, submitForm, isSubmitting } = useFormik<FormValues>({
        initialValues: {
            cves: cves.map(({ cve }) => cve),
            duration: durations.UNSET,
        },
        onSubmit: (formValues: FormValues, helpers: FormikHelpers<FormValues>) => {
            const callbackOptions = {
                onSuccess: () => onSuccess(action, formValues.duration),
                onSettled: () => helpers.setSubmitting(false),
            };

            mutate(formValues, callbackOptions);
        },
    });

    const title = action === 'SNOOZE' ? 'Snooze CVEs' : 'Unsnooze CVEs';
    const text =
        action === 'SNOOZE'
            ? 'Snoozed CVEs will not appear in vulnerability reports or trigger policy violations'
            : 'Unsnoozed CVEs will appear in vulnerability reports and trigger policy violations';

    return (
        <Modal onClose={onClose} isOpen variant="small" aria-labelledby={ariaLabelledBy}>
            <ModalHeader title={title} labelId={ariaLabelledBy} />
            <ModalBody>
                <Flex direction={{ default: 'column' }} spaceItems={{ default: 'spaceItemsMd' }}>
                    {isSuccess && (
                        <Alert
                            variant="success"
                            isInline
                            title="Request submitted successfully"
                            component="p"
                        />
                    )}
                    {isError && (
                        <Alert
                            variant="danger"
                            isInline
                            title="There was an error submitting the request"
                            component="p"
                        >
                            {getAxiosErrorMessage(error)}
                        </Alert>
                    )}
                    <Content component="p">{text}</Content>
                    {action === 'SNOOZE' && (
                        <Form style={{ minHeight: 0 }}>
                            <FormGroup fieldId="snooze-duration" label="Snooze duration">
                                <Flex
                                    direction={{ default: 'column' }}
                                    spaceItems={{ default: 'spaceItemsXs' }}
                                >
                                    {durationOptions.map((option) => (
                                        <Radio
                                            id={`snooze-duration-${option}`}
                                            key={option}
                                            isDisabled={isSubmitting || isSuccess}
                                            isChecked={values.duration === durations[option]}
                                            name={option}
                                            onChange={() =>
                                                setFieldValue('duration', durations[option])
                                            }
                                            label={snoozeDurations[option]}
                                        />
                                    ))}
                                </Flex>
                            </FormGroup>
                        </Form>
                    )}
                </Flex>
            </ModalBody>
            <ModalFooter>
                <Button
                    key="perform-modal-action"
                    isLoading={isSubmitting}
                    isDisabled={isSubmitting || isSuccess}
                    onClick={submitForm}
                    countOptions={{ isRead: true, count: cves.length }}
                >
                    <span>{action === 'SNOOZE' ? 'Snooze CVEs' : 'Unsnooze CVEs'}</span>
                </Button>
                <Button
                    key="close-modal"
                    isDisabled={isSubmitting}
                    variant="link"
                    onClick={onClose}
                >
                    {isSuccess ? 'Close' : 'Cancel'}
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default SnoozeCvesModal;
