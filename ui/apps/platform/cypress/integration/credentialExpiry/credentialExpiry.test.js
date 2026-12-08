import dateFns from 'date-fns';

import withAuth from '../../helpers/basicAuth';

import {
    visitSystemConfigurationWithCentralCredentialExpiryBanner,
    visitSystemConfigurationWithScannerV4CredentialExpiryBanner,
} from './credentialExpiry.helpers';

const centralCredentialExpiryBanner = '.pf-v6-c-banner:contains("Central certificate")';
const scannerV4CredentialExpiryBanner = '.pf-v6-c-banner:contains("Scanner V4 certificate")';

describe('Credential expiry', () => {
    withAuth();

    describe('for central', () => {
        it('should not display banner if central cert is expiring more than 14 days later', () => {
            const expiry = dateFns.addHours(dateFns.addDays(new Date(), 15), 1);

            visitSystemConfigurationWithCentralCredentialExpiryBanner(expiry);

            cy.get(centralCredentialExpiryBanner).should('not.exist');
        });

        it('should show a warning banner if the expiry date is within 4-14 days', () => {
            const expiry = dateFns.addDays(new Date(), 10);

            visitSystemConfigurationWithCentralCredentialExpiryBanner(expiry);

            cy.get(centralCredentialExpiryBanner).should('have.class', 'pf-m-yellow');
        });

        it('should show a danger banner if the expiry date is less than or equal to 3 days', () => {
            const expiry = dateFns.addDays(new Date(), 2);

            visitSystemConfigurationWithCentralCredentialExpiryBanner(expiry);

            cy.get(centralCredentialExpiryBanner).should('have.class', 'pf-m-red');
        });
    });

    describe('for scanner v4', () => {
        it('should not display banner if scanner v4 cert is expiring more than 14 days later', () => {
            const expiry = dateFns.addHours(dateFns.addDays(new Date(), 15), 1);

            visitSystemConfigurationWithScannerV4CredentialExpiryBanner(expiry);

            cy.get(scannerV4CredentialExpiryBanner).should('not.exist');
        });

        it('should show a warning banner if the expiry date is within 4-14 days', () => {
            const expiry = dateFns.addDays(new Date(), 10);

            visitSystemConfigurationWithScannerV4CredentialExpiryBanner(expiry);

            cy.get(scannerV4CredentialExpiryBanner).should('have.class', 'pf-m-yellow');
        });

        it('should show a danger banner if the expiry date is less than or equal to 3 days', () => {
            const expiry = dateFns.addDays(new Date(), 2);

            visitSystemConfigurationWithScannerV4CredentialExpiryBanner(expiry);

            cy.get(scannerV4CredentialExpiryBanner).should('have.class', 'pf-m-red');
        });
    });
});
