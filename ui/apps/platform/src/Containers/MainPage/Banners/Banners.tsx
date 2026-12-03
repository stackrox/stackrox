import type { ReactElement } from 'react';

import useIsScannerV4Enabled from 'hooks/useIsScannerV4Enabled';

import CredentialExpiryBanner from './CredentialExpiryBanner';
import DatabaseStatusBanner from './DatabaseStatusBanner';
import OutdatedVersionBanner from './OutdatedVersionBanner';
import ServerStatusBanner from './ServerStatusBanner';

function Banners(): ReactElement {
    // Assume MainPage renders this element only after feature flags and permissions are available.
    const isScannerV4Enabled = useIsScannerV4Enabled();

    return (
        <>
            <CredentialExpiryBanner component="CENTRAL" />
            <CredentialExpiryBanner component="CENTRAL_DB" />
            {isScannerV4Enabled && <CredentialExpiryBanner component="SCANNER_V4" />}
            <OutdatedVersionBanner />
            <DatabaseStatusBanner />
            <ServerStatusBanner />
        </>
    );
}

export default Banners;
