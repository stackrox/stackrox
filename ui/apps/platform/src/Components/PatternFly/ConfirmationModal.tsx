import type { ReactElement, ReactNode } from 'react';
import { Button, Modal, ModalBody, ModalFooter, ModalHeader } from '@patternfly/react-core';

type ConfirmationModalProps = {
    ariaLabelledBy?: string; // distinguish if page has multiple confirmation modals
    title: string;
    confirmText: string;
    onConfirm: () => void;
    onCancel: () => void;
    isConfirmDisabled?: boolean;
    isOpen: boolean;
    isLoading?: boolean; // if modal remains open until finally block of request promise
    isDestructive?: boolean;
    children: ReactNode;
};

function ConfirmationModal({
    ariaLabelledBy = 'confirmation-modal-title',
    title,
    confirmText,
    onConfirm,
    onCancel,
    isConfirmDisabled = false,
    isOpen,
    isLoading,
    isDestructive = true,
    children,
}: ConfirmationModalProps): ReactElement {
    return (
        <Modal isOpen={isOpen} variant="small" onClose={onCancel} aria-labelledby={ariaLabelledBy}>
            <ModalHeader title={title || ''} titleIconVariant="warning" labelId={ariaLabelledBy} />
            <ModalBody>{children}</ModalBody>
            <ModalFooter>
                <Button
                    key="confirm"
                    variant={isDestructive ? 'danger' : 'primary'}
                    onClick={onConfirm}
                    isDisabled={isConfirmDisabled || isLoading}
                    isLoading={isLoading}
                >
                    {confirmText}
                </Button>
                <Button key="cancel" variant="link" onClick={onCancel} isDisabled={isLoading}>
                    Cancel
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default ConfirmationModal;
