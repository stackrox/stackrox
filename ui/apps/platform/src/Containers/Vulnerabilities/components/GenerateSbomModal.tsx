import {
    Alert,
    Button,
    Content,
    DescriptionList,
    DescriptionListDescription,
    DescriptionListGroup,
    DescriptionListTerm,
    Flex,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
} from '@patternfly/react-core';
import Raven from 'raven-js';

import { getAxiosErrorMessage } from 'utils/responseErrorUtils';
import useAnalytics, { IMAGE_SBOM_GENERATED } from 'hooks/useAnalytics';
import useRestMutation from 'hooks/useRestMutation';
import { generateAndSaveSbom } from 'services/ImageSbomService';
import type { GenerateSbomImageParams } from 'services/ImageSbomService';

const ariaLabelledBy = 'generate-sbom-title';

export type GenerateSbomModalProps = {
    onClose: () => void;
    image: GenerateSbomImageParams;
};

function GenerateSbomModal(props: GenerateSbomModalProps) {
    const { analyticsTrack } = useAnalytics();
    const { onClose, image } = props;
    const { mutate, isLoading, isSuccess, isError, error } = useRestMutation(generateAndSaveSbom, {
        onSuccess: () => analyticsTrack(IMAGE_SBOM_GENERATED),
        onError: (err) => Raven.captureException(err),
    });

    function onClickGenerateSbom() {
        mutate({ image });
    }

    return (
        <Modal isOpen onClose={onClose} variant="medium" aria-labelledby={ariaLabelledBy}>
            <ModalHeader
                title="Generate Software Bill of Materials (SBOM)"
                labelId={ariaLabelledBy}
            />
            <ModalBody>
                <Flex direction={{ default: 'column' }} spaceItems={{ default: 'spaceItemsLg' }}>
                    <Content component="p">
                        Generate and download the Software Bill of Materials (SBOM) in SPDX 2.3
                        format. This file contains a detailed list of all components and
                        dependencies included in the image.
                    </Content>
                    <DescriptionList isHorizontal>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Selected image:</DescriptionListTerm>
                            <DescriptionListDescription>{image.name}</DescriptionListDescription>
                        </DescriptionListGroup>
                        {image.digest && (
                            <DescriptionListGroup>
                                <DescriptionListTerm>Image digest:</DescriptionListTerm>
                                <DescriptionListDescription>
                                    {image.digest}
                                </DescriptionListDescription>
                            </DescriptionListGroup>
                        )}
                    </DescriptionList>
                    {isSuccess && (
                        <Alert
                            isInline
                            component="p"
                            variant="success"
                            title="Software Bill of Materials (SBOM) generated successfully"
                        />
                    )}
                    {isLoading && (
                        <Alert
                            isInline
                            component="p"
                            variant="info"
                            title="Generating, please do not navigate away from this modal"
                        />
                    )}
                    {isError && (
                        <Alert
                            isInline
                            component="p"
                            variant="danger"
                            title="There was an error generating the Software Bill of Materials (SBOM)"
                        >
                            {getAxiosErrorMessage(error)}
                        </Alert>
                    )}
                </Flex>
            </ModalBody>
            <ModalFooter>
                <Button
                    key="generate-sbom-action"
                    isLoading={isLoading}
                    isDisabled={isLoading}
                    onClick={onClickGenerateSbom}
                >
                    Generate SBOM
                </Button>
                <Button key="close-modal" variant="link" onClick={onClose}>
                    Close
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default GenerateSbomModal;
