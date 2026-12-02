import { useEffect, useState } from 'react';
import type { ReactElement } from 'react';
import {
    Alert,
    Card,
    CardBody,
    CardHeader,
    CardTitle,
    Flex,
    FlexItem,
} from '@patternfly/react-core';

import { fetchCertExpiryForComponent } from 'services/CredentialExpiryService';
import type { CertExpiryComponent } from 'types/credentialExpiryService.proto';
import {
    getCredentialExpiryPhrase,
    getCredentialExpiryVariant,
    nameOfComponent,
} from 'utils/credentialExpiry';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

import { ErrorIcon, SpinnerIcon, healthIconMap } from '../CardHeaderIcons';

type CertificateCardProps = {
    component: CertExpiryComponent;
    pollingCount: number;
};

function CertificateCard({ component, pollingCount }: CertificateCardProps): ReactElement {
    const [isFetching, setIsFetching] = useState(false);
    const [errorMessageFetching, setErrorMessageFetching] = useState('');
    const [expirationDate, setExpirationDate] = useState('');

    const [currentDatetime, setCurrentDatetime] = useState<Date | null>(null);

    useEffect(() => {
        setIsFetching(true);
        fetchCertExpiryForComponent(component)
            .then((expiry) => {
                setErrorMessageFetching('');
                setExpirationDate(expiry);
                setCurrentDatetime(new Date());
            })
            .catch((error) => {
                setErrorMessageFetching(getAxiosErrorMessage(error));
                setExpirationDate('');
                setCurrentDatetime(null);
            })
            .finally(() => {
                setIsFetching(false);
            });
    }, [component, pollingCount]);

    const title = `${nameOfComponent[component]} certificate`;

    /*
     * Wait for isFetching only until response to the initial request.
     * Otherwise phrase temporarily disappears during each subsequent request.
     */
    const isFetchingInitialRequest = isFetching && pollingCount === 0;

    const icon = isFetchingInitialRequest
        ? SpinnerIcon
        : !expirationDate || !currentDatetime
          ? ErrorIcon
          : healthIconMap[getCredentialExpiryVariant(expirationDate, currentDatetime)];

    return (
        <Card isCompact>
            <CardHeader>
                <Flex className="pf-v6-u-flex-grow-1">
                    <FlexItem>{icon}</FlexItem>
                    <FlexItem>
                        <CardTitle component="h2">{title}</CardTitle>
                    </FlexItem>
                    {currentDatetime && expirationDate && (
                        <FlexItem>
                            {getCredentialExpiryPhrase(expirationDate, currentDatetime)}
                        </FlexItem>
                    )}
                </Flex>
            </CardHeader>
            <CardBody>
                {expirationDate &&
                    currentDatetime &&
                    getCredentialExpiryVariant(expirationDate, currentDatetime) !== 'success' && (
                        <Flex>
                            <FlexItem>
                                Investigate Central status for problems with updating the
                                certificate. Please contact your administrator.
                            </FlexItem>
                        </Flex>
                    )}
                {errorMessageFetching && (
                    <Alert
                        isInline
                        variant="warning"
                        title={errorMessageFetching}
                        component="p"
                        className="pf-v6-u-mt-md"
                    />
                )}
            </CardBody>
        </Card>
    );
}

export default CertificateCard;
