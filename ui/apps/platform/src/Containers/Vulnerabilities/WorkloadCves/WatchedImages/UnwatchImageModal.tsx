import { Alert, Content, Flex } from '@patternfly/react-core';

import ConfirmationModal from 'Components/PatternFly/ConfirmationModal';
import { unwatchImage } from 'services/imageService';
import useRestMutation from 'hooks/useRestMutation';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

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
        <ConfirmationModal
            title="Unwatch image"
            confirmText="Unwatch image"
            isOpen={isOpen}
            onCancel={onCloseModal}
            onConfirm={() => unwatchImageMutation.mutate(unwatchImageName)}
            isConfirmDisabled={unwatchImageMutation.isSuccess}
            isLoading={unwatchImageMutation.isLoading}
            isDestructive={false}
        >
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
        </ConfirmationModal>
    );
}

export default UnwatchImageModal;
