import ComponentTestProvider from 'test-utils/ComponentTestProvider';

import NavigationSidebar from './NavigationSidebar';

function mountSidebar(restoreLegacyNavigation) {
    window.history.pushState({}, document.title, '/main/vulnerabilities/user-workloads');

    cy.mount(
        <ComponentTestProvider>
            <NavigationSidebar
                hasReadAccess={() => true}
                isFeatureFlagEnabled={(flag) =>
                    flag === 'ROX_VULN_MGMT_LEGACY_NAV' && restoreLegacyNavigation
                }
            />
        </ComponentTestProvider>
    );
}

describe(Cypress.spec.relative, () => {
    it('hides the legacy dashboard and its separator by default', () => {
        mountSidebar(false);

        cy.findByRole('button', { name: 'Vulnerability Management' })
            .closest('li')
            .within(() => {
                cy.findByRole('link', { name: 'Results' }).should('be.visible');
                cy.findByRole('link', { name: /Dashboard/ }).should('not.exist');
                cy.findByRole('separator').should('not.exist');
            });
    });

    it('restores the legacy dashboard and its separator when enabled', () => {
        mountSidebar(true);

        cy.findByRole('button', { name: 'Vulnerability Management' })
            .closest('li')
            .within(() => {
                cy.findByRole('link', { name: /Dashboard.*Deprecated/ })
                    .should('be.visible')
                    .and('have.attr', 'href', '/main/vulnerability-management');
                cy.findByRole('separator').should('exist');
            });
    });
});
