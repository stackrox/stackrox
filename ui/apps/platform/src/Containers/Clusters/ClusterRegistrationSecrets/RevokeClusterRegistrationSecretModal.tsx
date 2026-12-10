import type { ReactElement } from 'react';
import {
    Alert,
    Button,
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

import useAnalytics, { REVOKE_CLUSTER_REGISTRATION_SECRET } from 'hooks/useAnalytics';
import useRestMutation from 'hooks/useRestMutation';
import { revokeClusterRegistrationSecrets } from 'services/ClustersService';
import type { ClusterRegistrationSecret } from 'services/ClustersService';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

const ariaLabelledBy = 'revoke-crs-title';

export type RevokeClusterRegistrationSecretModalProps = {
    clusterRegistrationSecret: ClusterRegistrationSecret;
    onCloseModal: (wasRevoked: boolean) => void;
};

function RevokeClusterRegistrationSecretModal({
    clusterRegistrationSecret,
    onCloseModal,
}: RevokeClusterRegistrationSecretModalProps): ReactElement {
    const { analyticsTrack } = useAnalytics();
    const { mutate, isLoading, error } = useRestMutation(
        (ids: string[]) => revokeClusterRegistrationSecrets(ids),
        {
            onSuccess: ({ crsRevocationErrors }) => {
                if (crsRevocationErrors.length === 0) {
                    onCloseModal(true);
                }
                analyticsTrack(REVOKE_CLUSTER_REGISTRATION_SECRET);
            },
        }
    );

    function onRevokeClusterRegistrationSecret() {
        mutate([clusterRegistrationSecret.id]);
    }

    function onCancel() {
        onCloseModal(false);
    }

    // Absence of onClose prop to prevent clicking close while isRevokingClusterRegistrationSecret.
    return (
        <Modal variant="small" isOpen aria-labelledby={ariaLabelledBy}>
            <ModalHeader title="Revoke cluster registration secret" labelId={ariaLabelledBy} />
            <ModalBody>
                <Flex direction={{ default: 'column' }}>
                    <DescriptionList isHorizontal>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Name</DescriptionListTerm>
                            <DescriptionListDescription>
                                {clusterRegistrationSecret.name}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                    </DescriptionList>
                    {error !== undefined && (
                        <Alert
                            title="Revoke cluster registration secret failed"
                            variant="danger"
                            isInline
                            component="p"
                        >
                            {getAxiosErrorMessage(error)}
                        </Alert>
                    )}
                </Flex>
            </ModalBody>
            <ModalFooter>
                <Button
                    variant="danger"
                    onClick={onRevokeClusterRegistrationSecret}
                    isDisabled={isLoading}
                >
                    Revoke
                </Button>
                <Button variant="link" onClick={onCancel} isDisabled={isLoading}>
                    Cancel
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default RevokeClusterRegistrationSecretModal;
