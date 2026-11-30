import withAuth from '../helpers/basicAuth';
import {
    assertCannotFindThePage,
    visit,
    visitWithStaticResponseForPermissions,
} from '../helpers/visit';

const legacyVulnerabilityDashboardPath = '/main/vulnerability-management';

function setTelemetryEnabled(enabled: boolean) {
    cy.intercept('GET', '/v1/config/public', (req) => {
        req.on('response', (res) => {
            res.body.telemetry = { enabled, lastSetTime: null };
        });
    });
}

describe('Basic Telemetry Configuration Checks', () => {
    withAuth();

    it('should call the correct configuration endpoints on app startup', () => {
        setTelemetryEnabled(true);

        // Ensure that the follow up telemetry config call is made
        cy.intercept('GET', '/v1/telemetry/config').as('telemetryConfig');
        cy.visit('/');
        cy.wait('@telemetryConfig');
    });

    it('should report one legacy page view after telemetry initializes', () => {
        setTelemetryEnabled(true);
        let releaseTelemetryConfig: () => void;
        cy.intercept(
            'GET',
            '/v1/telemetry/config',
            (req) =>
                new Promise<void>((resolve) => {
                    releaseTelemetryConfig = () => {
                        req.reply({ storageKeyV1: 'test-key', endpoint: '', userId: '' });
                        resolve();
                    };
                })
        );

        cy.spyTelemetry();
        visit(legacyVulnerabilityDashboardPath);
        cy.contains('h1', 'Vulnerability Management').should('be.visible');
        cy.getTelemetryEvents().its('page').should('be.empty');
        cy.wrap(null)
            .should(() => expect(releaseTelemetryConfig).to.be.a('function'))
            .then(() => releaseTelemetryConfig());
        cy.getTelemetryEvents().should(({ page }) => {
            expect(page).to.have.length(1);
            expect(page[0].type).to.equal('Page Viewed');
            expect(page[0].properties.path).to.equal(legacyVulnerabilityDashboardPath);
        });
    });

    it('should skip a legacy vulnerability page view when access is denied', () => {
        setTelemetryEnabled(true);

        cy.spyTelemetry();
        visitWithStaticResponseForPermissions(legacyVulnerabilityDashboardPath, {
            body: { resourceToAccess: { Deployment: 'READ_ACCESS', Image: 'NO_ACCESS' } },
        });
        assertCannotFindThePage();
        cy.getTelemetryEvents().its('page').should('be.empty');
    });

    it('should skip a page view for an unmatched legacy vulnerability URL', () => {
        setTelemetryEnabled(true);

        cy.spyTelemetry();
        visit(`${legacyVulnerabilityDashboardPath}/not-a-route`);
        assertCannotFindThePage();
        cy.getTelemetryEvents().its('page').should('be.empty');
    });

    it('should skip the legacy vulnerability page view when telemetry is disabled', () => {
        setTelemetryEnabled(false);

        cy.spyTelemetry();
        visit(legacyVulnerabilityDashboardPath);
        cy.contains('h1', 'Vulnerability Management').should('be.visible');
        cy.getTelemetryEvents().its('page').should('be.empty');
    });

    it('should report a page view event when a page is loaded', () => {
        cy.spyTelemetry();
        cy.visit('/');
        cy.getTelemetryEvents().should((telemetryEvents) => {
            // Initial page view to '/'
            expect(telemetryEvents.page[0].type).to.equal('Page Viewed');
            expect(telemetryEvents.page[0].properties.path).to.equal('/');

            // Capture automatic redirect to '/main/dashboard'
            expect(telemetryEvents.page[1].type).to.equal('Page Viewed');
            expect(telemetryEvents.page[1].properties.path).to.equal('/main/dashboard');

            // Expect no events other than page views
            expect(telemetryEvents.track).to.have.length(0);
        });
    });
});
