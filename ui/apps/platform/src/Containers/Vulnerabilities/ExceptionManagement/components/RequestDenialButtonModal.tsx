import { useState } from 'react';
import {
    Alert,
    Button,
    Content,
    Flex,
    Form,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
    TextArea,
} from '@patternfly/react-core';
import * as yup from 'yup';
import { useFormik } from 'formik';
import isEqual from 'lodash/isEqual';

import useModal from 'hooks/useModal';
import { denyVulnerabilityException } from 'services/VulnerabilityExceptionService';
import type { VulnerabilityException } from 'services/VulnerabilityExceptionService';
import useRestMutation from 'hooks/useRestMutation';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

import FormLabelGroup from 'Components/PatternFly/FormLabelGroup';

const ariaLabelledBy = 'request-denial-title';

type RequestDenialButtonModalProps = {
    exception: VulnerabilityException;
    onSuccess: (vulnerabilityException: VulnerabilityException) => void;
};

const initialValues = {
    rationale: '',
};

const validationSchema = yup.object().shape({
    rationale: yup.string().required('Denial rationale is required'),
});

function RequestDenialButtonModal({ exception, onSuccess }: RequestDenialButtonModalProps) {
    const denyRequestMutation = useRestMutation(denyVulnerabilityException);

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
            denyRequestMutation.mutate(payload, {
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

    const isFormModified = !isEqual(formik.values, formik.initialValues);
    const hasErrors = Object.keys(formik.errors).length > 0;
    const isSubmitDisabled = !isFormModified || hasErrors || formik.isSubmitting;

    return (
        <>
            <Button variant="secondary" onClick={openModal}>
                Deny request
            </Button>
            <Modal
                variant="small"
                isOpen={isModalOpen}
                onClose={onClose}
                aria-labelledby={ariaLabelledBy}
            >
                <ModalHeader title="Deny request" labelId={ariaLabelledBy} />
                <ModalBody>
                    <Flex direction={{ default: 'column' }}>
                        {errorMessage && (
                            <Alert isInline variant="danger" title={errorMessage} component="p" />
                        )}
                        <Alert
                            variant="warning"
                            isInline
                            title="Denying the request will return the CVEs to the 'Observed' status."
                            component="p"
                        >
                            <Content component="p">CVE count: {exception.cves.length}</Content>
                        </Alert>
                        <Form>
                            <FormLabelGroup
                                isRequired
                                label="Denial rationale"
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
                    </Flex>
                </ModalBody>
                <ModalFooter>
                    <Button
                        key="approve"
                        variant="danger"
                        isLoading={formik.isSubmitting}
                        isDisabled={isSubmitDisabled}
                        onClick={() => formik.handleSubmit()}
                    >
                        Deny
                    </Button>
                    <Button key="cancel" variant="link" onClick={onClose}>
                        Cancel
                    </Button>
                </ModalFooter>
            </Modal>
        </>
    );
}

export default RequestDenialButtonModal;
