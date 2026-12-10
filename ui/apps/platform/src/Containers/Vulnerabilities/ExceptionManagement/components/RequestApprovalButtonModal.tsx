import { useState } from 'react';
import {
    Alert,
    Button,
    Form,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
    TextArea,
    pluralize,
} from '@patternfly/react-core';
import * as yup from 'yup';
import { useFormik } from 'formik';
import isEqual from 'lodash/isEqual';

import useModal from 'hooks/useModal';
import { approveVulnerabilityException } from 'services/VulnerabilityExceptionService';
import type { VulnerabilityException } from 'services/VulnerabilityExceptionService';
import FormLabelGroup from 'Components/PatternFly/FormLabelGroup';
import useRestMutation from 'hooks/useRestMutation';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

const ariaLabelledBy = 'request-approval-title';

type RequestApprovalButtonModalProps = {
    exception: VulnerabilityException;
    onSuccess: (vulnerabilityException: VulnerabilityException) => void;
};

const initialValues = {
    rationale: '',
};

const validationSchema = yup.object().shape({
    rationale: yup.string().required('Approval rationale is required'),
});

function RequestApprovalButtonModal({ exception, onSuccess }: RequestApprovalButtonModalProps) {
    const approveRequestMutation = useRestMutation(approveVulnerabilityException);

    const { isModalOpen, openModal, closeModal } = useModal();
    const [errorMessage, setErrorMessage] = useState<string | null>(null);

    const formik = useFormik({
        initialValues,
        validationSchema,
        onSubmit: (values, helpers) => {
            const payload = {
                id: exception.id,
                comment: values.rationale,
            };
            approveRequestMutation.mutate(payload, {
                onSuccess: (exception) => {
                    onSuccess(exception);
                    onClose();
                },
                onError: (error) => {
                    setErrorMessage(getAxiosErrorMessage(error));
                    helpers.setSubmitting(false);
                },
            });
        },
    });

    function onClose() {
        formik.resetForm();
        closeModal();
    }

    const modalTitle = `Approve ${
        exception.targetState === 'DEFERRED' ? 'deferral' : 'false positive'
    } for ${pluralize(exception.cves.length, 'CVE')}`;

    const isFormModified = !isEqual(formik.values, formik.initialValues);
    const hasErrors = Object.keys(formik.errors).length > 0;
    const isSubmitDisabled = !isFormModified || hasErrors || formik.isSubmitting;

    return (
        <>
            <Button variant="primary" onClick={openModal}>
                Approve request
            </Button>
            <Modal
                variant="small"
                isOpen={isModalOpen}
                onClose={onClose}
                aria-labelledby={ariaLabelledBy}
            >
                <ModalHeader title={modalTitle} labelId={ariaLabelledBy} />
                {errorMessage && (
                    <Alert isInline variant="danger" title={errorMessage} component="p" />
                )}
                <ModalBody>
                    <Form>
                        <FormLabelGroup
                            isRequired
                            label="Approval rationale"
                            fieldId="rationale"
                            errors={formik.errors}
                        >
                            <TextArea
                                type="text"
                                id="rationale"
                                value={formik.values.rationale}
                                onChange={(event) => formik.handleChange(event)}
                                onBlur={formik.handleBlur}
                            />
                        </FormLabelGroup>
                    </Form>
                </ModalBody>
                <ModalFooter>
                    <Button
                        key="approve"
                        variant="primary"
                        isLoading={formik.isSubmitting}
                        isDisabled={isSubmitDisabled}
                        onClick={() => formik.handleSubmit()}
                    >
                        Approve
                    </Button>
                    <Button key="cancel" variant="link" onClick={onClose}>
                        Cancel
                    </Button>
                </ModalFooter>
            </Modal>
        </>
    );
}

export default RequestApprovalButtonModal;
