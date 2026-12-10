import {
    Button,
    ClipboardCopy,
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
    pluralize,
} from '@patternfly/react-core';
import differenceInCalendarDays from 'date-fns/difference_in_calendar_days';

import {
    isDeferralException,
    isFalsePositiveException,
} from 'services/VulnerabilityExceptionService';
import type {
    BaseVulnerabilityException,
    VulnerabilityDeferralException,
} from 'services/VulnerabilityExceptionService';
import { getDate } from 'utils/dateUtils';
import { ensureExhaustive } from 'utils/type.utils';
import { exceptionManagementPath } from 'routePaths';

function scopeDisplay(scope: BaseVulnerabilityException['scope']): string {
    if (scope.imageScope.remote === '.*') {
        return 'All images';
    }
    if (scope.imageScope.tag === '.*') {
        return `${scope.imageScope.registry}/${scope.imageScope.remote}:*`;
    }
    return `${scope.imageScope.registry}/${scope.imageScope.remote}:${scope.imageScope.tag}`;
}

function expiryDisplay(
    expiry: VulnerabilityDeferralException['deferralRequest']['expiry']
): string {
    const { expiryType } = expiry;
    switch (expiryType) {
        case 'ALL_CVE_FIXABLE':
            return 'When all CVEs are fixable';
        case 'ANY_CVE_FIXABLE':
            return 'When any CVE is fixable';
        case 'TIME': {
            if (expiry.expiresOn) {
                // Since the expiry here will always be in the future, we don't need to check which date is earlier
                const daysUntilExpiration = differenceInCalendarDays(expiry.expiresOn, new Date());
                return `${getDate(expiry.expiresOn)} (${pluralize(daysUntilExpiration, 'day')})`;
            }
            return 'Never';
        }
        default:
            return ensureExhaustive(expiryType);
    }
}

const ariaLabelledBy = 'completed-request-title';

export type CompletedExceptionRequestModalProps = {
    isUpdate?: boolean;
    exceptionRequest: BaseVulnerabilityException;
    onClose: () => void;
};

function CompletedExceptionRequestModal({
    isUpdate = false,
    exceptionRequest,
    onClose,
}: CompletedExceptionRequestModalProps) {
    let title = '';
    let requestedAction = '';

    if (isDeferralException(exceptionRequest)) {
        if (isUpdate) {
            title = 'Request for deferral update has been submitted';
        } else {
            title = 'Request for deferral has been submitted';
        }
        requestedAction = 'Deferral';
    }
    if (isFalsePositiveException(exceptionRequest)) {
        if (isUpdate) {
            title = 'Request for false positive update has been submitted';
        } else {
            title = 'Request for false positive has been submitted';
        }
        requestedAction = 'False positive';
    }

    const exceptionRequestURL = `${window.location.origin}${exceptionManagementPath}/requests/${exceptionRequest.id}`;

    return (
        <Modal onClose={onClose} isOpen variant="medium" aria-labelledby={ariaLabelledBy}>
            <ModalHeader title={title} labelId={ariaLabelledBy} />
            <ModalBody>
                <Flex direction={{ default: 'column' }}>
                    <Content component="p">
                        Use this link to share and discuss your request with your approver.
                    </Content>
                    <ClipboardCopy isReadOnly hoverTip="Copy" clickTip="Copied">
                        {exceptionRequestURL}
                    </ClipboardCopy>
                    <DescriptionList columnModifier={{ default: '2Col' }} className="pf-v6-u-pt-md">
                        <DescriptionListGroup>
                            <DescriptionListTerm>Requested action</DescriptionListTerm>
                            <DescriptionListDescription>
                                {requestedAction}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Scope</DescriptionListTerm>
                            <DescriptionListDescription>
                                {scopeDisplay(exceptionRequest.scope)}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Requested</DescriptionListTerm>
                            <DescriptionListDescription>
                                {getDate(exceptionRequest.createdAt)}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>CVEs</DescriptionListTerm>
                            <DescriptionListDescription>
                                {exceptionRequest.cves.length}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        {isDeferralException(exceptionRequest) && (
                            <DescriptionListGroup>
                                <DescriptionListTerm>Expires</DescriptionListTerm>
                                <DescriptionListDescription>
                                    {expiryDisplay(exceptionRequest.deferralRequest.expiry)}
                                </DescriptionListDescription>
                            </DescriptionListGroup>
                        )}
                    </DescriptionList>
                </Flex>
            </ModalBody>
            <ModalFooter>
                <Button key="confirm" variant="primary" onClick={onClose}>
                    Close
                </Button>
            </ModalFooter>
        </Modal>
    );
}

export default CompletedExceptionRequestModal;
