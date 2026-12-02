import { interceptRequests, waitForResponses } from '../../helpers/request';

import { visitSystemConfiguration } from '../systemConfig/systemConfig.helpers';

// credentialexpiry

function visitSystemConfigurationWithCredentialExpiryBanner(componentUpperCase, expiry) {
    const credentialExpiryAlias = 'credentialexpiry';

    const routeMatcherMap = {
        [credentialExpiryAlias]: {
            method: 'GET',
            url: `/v1/credentialexpiry?component=${componentUpperCase}`,
        },
    };

    const staticResponseMap = {
        [credentialExpiryAlias]: {
            body: { expiry },
        },
    };

    interceptRequests(routeMatcherMap, staticResponseMap);

    // Visit a page that has minimal chance for false positive.
    visitSystemConfiguration();

    waitForResponses(routeMatcherMap);
}

export function visitSystemConfigurationWithCentralCredentialExpiryBanner(expiry) {
    visitSystemConfigurationWithCredentialExpiryBanner('CENTRAL', expiry);
}

export function visitSystemConfigurationWithScannerV4CredentialExpiryBanner(expiry) {
    visitSystemConfigurationWithCredentialExpiryBanner('SCANNER_V4', expiry);
}
