import { useState } from 'react';
import {
    Alert,
    Button,
    Content,
    Flex,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
} from '@patternfly/react-core';

import { cancelVulnerabilityException } from 'services/VulnerabilityExceptionService';
import type { VulnerabilityException } from 'services/VulnerabilityExceptionService';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';
import useModal from 'hooks/useModal';
import useRestMutation from 'hooks/useRestMutation';

const ariaLabelledBy = 'request-cancel-title';

type RequestCancelButtonModalProps = {
    exception: VulnerabilityException;
    onSuccess: (vulnerabilityException: VulnerabilityException) => void;
};

function RequestCancelButtonModal({ exception, onSuccess }: RequestCancelButtonModalProps) {
    const cancelRequestMutation = useRestMutation(cancelVulnerabilityException);

    const { isModalOpen, openModal, closeModal } = useModal();
    const [errorMessage, setErrorMessage] = useState<string | null>(null);

    function cancelRequest() {
        const payload = {
            id: exception.id,
        };
        cancelRequestMutation.mutate(payload, {
            onSuccess: (exception) => {
                onSuccess(exception);
                closeModal();
            },
            onError: (error) => {
                setErrorMessage(getAxiosErrorMessage(error));
            },
        });
    }

    return (
        <>
            <Button variant="secondary" onClick={openModal}>
                Cancel request
            </Button>
            <Modal
                variant="small"
                isOpen={isModalOpen}
                onClose={closeModal}
                aria-labelledby={ariaLabelledBy}
            >
                <ModalHeader title="Cancel request" labelId={ariaLabelledBy} />
                <ModalBody>
                    <Flex>
                        {errorMessage && (
                            <Alert isInline variant="danger" title={errorMessage} component="p" />
                        )}
                        <Alert
                            variant="warning"
                            isInline
                            title="Cancelling the request will return the CVEs to the 'Observed' status."
                            component="p"
                        >
                            <Content component="p">CVE count: {exception.cves.length}</Content>
                        </Alert>
                    </Flex>
                </ModalBody>
                <ModalFooter>
                    <Button
                        key="approve"
                        variant="primary"
                        isLoading={cancelRequestMutation.isLoading}
                        isDisabled={cancelRequestMutation.isLoading}
                        onClick={cancelRequest}
                    >
                        Cancel request
                    </Button>
                    <Button key="cancel" variant="link" onClick={closeModal}>
                        Cancel
                    </Button>
                </ModalFooter>
            </Modal>
        </>
    );
}

export default RequestCancelButtonModal;
