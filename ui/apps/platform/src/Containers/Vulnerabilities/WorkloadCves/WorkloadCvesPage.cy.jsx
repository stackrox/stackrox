import { Route, Routes } from 'react-router-dom-v5-compat';

import { UserPermissionContext } from 'hooks/usePermissions';
import ComponentTestProvider from 'test-utils/ComponentTestProvider';
import { graphqlUrl } from 'test-utils/apiEndpoints';

import WorkloadCvesPage from './WorkloadCvesPage';

function mountView(view, suffix = '', namespaceAccess = 'READ_ACCESS') {
    cy.window().then((win) =>
        win.history.replaceState({}, '', `/main/vulnerabilities/${view}${suffix}`)
    );
    cy.mount(
        <ComponentTestProvider>
            <UserPermissionContext.Provider
                value={{
                    userRolePermissions: { resourceToAccess: { Namespace: namespaceAccess } },
                }}
            >
                <Routes>
                    <Route
                        path="/main/vulnerabilities/:view/*"
                        element={<WorkloadCvesPage view={view} />}
                    />
                </Routes>
            </UserPermissionContext.Provider>
        </ComponentTestProvider>
    );
}

describe('Workload vulnerability navigation', () => {
    beforeEach(() => {
        cy.intercept('GET', '**/v1/watchedimages', { watchedImages: [] });
        cy.intercept('POST', graphqlUrl('autocomplete'), {
            data: { searchAutocomplete: [] },
        }).as('autocomplete');
        cy.intercept('POST', graphqlUrl('getImageCVEList'), { data: { imageCVEs: [] } }).as('cves');
        cy.intercept('POST', graphqlUrl('getImageList'), { data: { images: [] } }).as('images');
        cy.intercept('POST', graphqlUrl('getUnfilteredImageCount'), {
            data: { imageCount: 0 },
        });
        cy.intercept('POST', graphqlUrl('getEntityTypeCounts'), {
            data: { imageCount: 0, deploymentCount: 0, imageCVECount: 0 },
        }).as('counts');
        cy.intercept('POST', graphqlUrl('getNamespaceViewNamespaces'), {
            data: { namespaces: [] },
        }).as('namespaces');
    });

    it('scopes the CVE and image lists to inactive images and skips deployment counts', () => {
        mountView('inactive-images');
        cy.wait('@counts').its('request.body.variables.includeDeployments').should('eq', false);
        cy.wait('@cves')
            .its('request.body.variables.query')
            .should('contain', 'Inactive Image:true');
        cy.findByRole('link', { name: 'Namespace view' }).should('not.exist');
        cy.findByRole('group', { name: 'Entity type toggle items' }).within(() => {
            cy.findByRole('button', { name: /CVEs?$/ }).should('have.attr', 'aria-pressed', 'true');
            cy.findByRole('button', { name: /Deployments?$/ }).should('not.exist');
            cy.findByRole('button', { name: /Images?$/ }).click();
        });
        cy.wait('@images')
            .its('request.body.variables')
            .should(({ query, includeDeployments }) => {
                expect(query).to.contain('Inactive Image:true');
                expect(includeDeployments).to.equal(false);
            });
    });

    ['namespace-view', 'deployments/example'].forEach((path) => {
        it(`shows page not found for inactive-images/${path}`, () => {
            mountView('inactive-images', `/${path}`);
            cy.contains('Cannot find the page').should('be.visible');
            cy.get('@namespaces.all').should('be.empty');
        });
    });

    it('opens Namespace view on a workload view with Namespace read access', () => {
        mountView('user-workloads');
        cy.contains('a', 'Namespace view').click();
        cy.findByRole('heading', { name: 'Namespace view' }).should('be.visible');
        cy.wait('@namespaces');
    });

    it('denies a direct Namespace view URL without Namespace read access', () => {
        mountView('user-workloads', '/namespace-view', 'NO_ACCESS');
        cy.contains('Cannot find the page').should('be.visible');
        cy.get('@namespaces.all').should('be.empty');
    });
});
