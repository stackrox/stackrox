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

import { unwatchImage } from 'services/imageService';
import useRestMutation from 'hooks/useRestMutation';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

const ariaLabelledBy = 'unwatch-image-title';

export type UnwatchImageModalProps = {
    unwatchImageName: string;
    isOpen: boolean;
    onClose: () => void;
    onWatchedImagesChange: () => void;
};

function UnwatchImageModal({
    unwatchImageName,
    isOpen,
    onClose,
    onWatchedImagesChange,
}: UnwatchImageModalProps) {
    const unwatchImageMutation = useRestMutation((name: string) => unwatchImage(name), {
        onSuccess: onWatchedImagesChange,
    });

    function onCloseModal() {
        onClose();
        unwatchImageMutation.reset();
    }

    return (
        <Modal isOpen={isOpen} variant="small" aria-labelledby={ariaLabelledBy}>
            <ModalHeader title="Unwatch image" labelId={ariaLabelledBy} />
            <ModalBody>
                <Flex direction={{ default: 'column' }}>
                    {unwatchImageMutation.isSuccess && (
                        <Alert
                            variant="success"
                            isInline
                            title="The image was successfully removed from the watch list"
                            component="p"
                        />
                    )}
                    {unwatchImageMutation.isError && (
                        <Alert
                            variant="danger"
                            isInline
                            title="There was an error removing the image from the watch list"
                            component="p"
                        >
                            {getAxiosErrorMessage(unwatchImageMutation.error)}
                        </Alert>
                    )}
                    <Content component="p">
                        This will remove the following image from the watch list:
                    </Content>
                    <Content component="p">{unwatchImageName}</Content>
                </Flex>
            </ModalBody>
            <ModalFooter>
                <Button
                    isDisabled={unwatchImageMutation.isLoading || unwatchImageMutation.isSuccess}
                    isLoading={unwatchImageMutation.isLoading}
                    onClick={() => unwatchImageMutation.mutate(unwatchImageName)}
                >
                    Unwatch image
                </Button>
                <Button variant="link" onClick={onCloseModal}>
                    Close
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default UnwatchImageModal;
