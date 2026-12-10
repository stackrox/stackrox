import type { ReactElement } from 'react';
import {
    Alert,
    Button,
    Flex,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
} from '@patternfly/react-core';

import SecureClusterUsingOperator from './SecureClusterUsingOperator';

const headingLevel = 'h2';
const ariaLabelledBy = 'installation-methods-title';

export type SecureClusterModalProps = {
    isModalOpen: boolean;
    setIsModalOpen: (isOpen: boolean) => void;
};

function SecureClusterModal({ isModalOpen, setIsModalOpen }): ReactElement {
    function onClose() {
        setIsModalOpen(false);
    }

    return (
        <Modal
            variant="large"
            isOpen={isModalOpen}
            onClose={onClose}
            aria-labelledby={ariaLabelledBy}
        >
            <ModalHeader title="View installation methods" labelId={ariaLabelledBy} />
            <ModalBody>
                <Flex direction={{ default: 'column' }}>
                    <SecureClusterUsingOperator headingLevel={headingLevel} />
                    <Alert
                        variant="info"
                        isInline
                        title="You can use a single cluster registration secret to register multiple clusters."
                        component="p"
                    />
                </Flex>
            </ModalBody>
            <ModalFooter>
                <Button key="Close" variant="primary" onClick={onClose}>
                    Close
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default SecureClusterModal;
