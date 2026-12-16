import { useEffect, useState } from 'react';
import type { ReactElement } from 'react';
import { Banner } from '@patternfly/react-core';

import { fetchCertExpiryForComponent } from 'services/CredentialExpiryService';
import type { CertExpiryComponent } from 'types/credentialExpiryService.proto';
import {
    getBannerVariant,
    getCredentialExpiryPhrase,
    getCredentialExpiryVariant,
    nameOfComponent,
} from 'utils/credentialExpiry';
import type { CredentialExpiryVariant } from 'utils/credentialExpiry';

type CredentialExpiryBannerProps = {
    component: CertExpiryComponent;
};

function CredentialExpiryBanner({ component }: CredentialExpiryBannerProps): ReactElement | null {
    const [expirationDate, setExpirationDate] = useState('');
    const [type, setType] = useState<CredentialExpiryVariant>('success');
    const [phrase, setPhrase] = useState('');
    useEffect(() => {
        fetchCertExpiryForComponent(component)
            .then((expiry) => {
                setExpirationDate(expiry);
                const now = new Date();
                setType(getCredentialExpiryVariant(expiry, now));
                setPhrase(getCredentialExpiryPhrase(expiry, now));
            })
            .catch((e) => {
                // ignored because it's either a temporary network issue,
                //   or symptom of a larger problem
                // Either way, we don't want to spam the logimbue service

                // eslint-disable-next-line no-console
                console.warn(`Failed to fetch certification expiration for ${component}`, e);
            });
    }, [component]);

    if (!expirationDate) {
        return null;
    }
    if (type === 'success') {
        return null;
    }
    const name = nameOfComponent[component];

    return (
        <Banner className="pf-v6-u-text-align-center" color={getBannerVariant(type)}>
            {`${name} certificate ${phrase}. `}
            Investigate Central status for problems with updating the certificate. Contact your
            administrator.
        </Banner>
    );
}

export default CredentialExpiryBanner;
