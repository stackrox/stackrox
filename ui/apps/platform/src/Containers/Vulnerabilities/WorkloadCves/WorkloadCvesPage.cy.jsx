import { Route, Routes } from 'react-router-dom-v5-compat';

import { FeatureFlagsContext } from 'hooks/useFeatureFlags';
import { MetadataContext } from 'hooks/useMetadata';
import { UserPermissionContext } from 'hooks/usePermissions';
import { PublicConfigContext } from 'hooks/usePublicConfig';
import ComponentTestProvider from 'test-utils/ComponentTestProvider';

import WorkloadCvesPage from './WorkloadCvesPage';

function mountView(view, suffix = '', namespaceAccess = 'READ_ACCESS') {
    cy.window().then((win) =>
        win.history.replaceState({}, '', `/main/vulnerabilities/${view}${suffix}`)
    );
    cy.mount(
        <ComponentTestProvider>
            <MetadataContext.Provider value={{ metadata: { version: '5.1.0' } }}>
                <PublicConfigContext.Provider
                    value={{ publicConfig: { telemetry: { enabled: false } } }}
                >
                    <FeatureFlagsContext.Provider value={{ isFeatureFlagEnabled: () => false }}>
                        <UserPermissionContext.Provider
                            value={{
                                userRolePermissions: {
                                    resourceToAccess: { Namespace: namespaceAccess },
                                },
                            }}
                        >
                            <Routes>
                                <Route
                                    path="/main/vulnerabilities/:view/*"
                                    element={<WorkloadCvesPage view={view} />}
                                />
                            </Routes>
                        </UserPermissionContext.Provider>
                    </FeatureFlagsContext.Provider>
                </PublicConfigContext.Provider>
            </MetadataContext.Provider>
        </ComponentTestProvider>
    );
}

describe('Workload vulnerability navigation', () => {
    beforeEach(() => {
        cy.intercept('GET', '**/v1/watchedimages', { watchedImages: [] });
        cy.intercept('POST', '**/graphql?opname=autocomplete', {
            data: { searchAutocomplete: [] },
        }).as('autocomplete');
        cy.intercept('POST', '**/graphql?opname=getImageCVEList', { data: { imageCVEs: [] } }).as(
            'cves'
        );
        cy.intercept('POST', '**/graphql?opname=getImageList', { data: { images: [] } }).as(
            'images'
        );
        cy.intercept('POST', '**/graphql?opname=getUnfilteredImageCount', {
            data: { imageCount: 0 },
        });
        cy.intercept('POST', '**/graphql?opname=getEntityTypeCounts', {
            data: { imageCount: 0, deploymentCount: 0, imageCVECount: 0 },
        }).as('counts');
        cy.intercept('POST', '**/graphql?opname=getNamespaceViewNamespaces', {
            data: { namespaces: [] },
        }).as('namespaces');
    });

    it('loads only images and CVEs even with conflicting bookmarked filters and tabs', () => {
        mountView('inactive-images', '?entityTab=Deployment&s[Inactive%20Image]=false');
        cy.wait('@counts').its('request.body.variables.includeDeployments').should('eq', false);
        cy.wait('@cves')
            .its('request.body.variables.query')
            .should('contain', 'Inactive Image:true')
            .and('not.contain', 'Inactive Image:false');
        cy.get('button#CVE').should('have.attr', 'aria-pressed', 'true');
        cy.get('button#Deployment').should('not.exist');
        cy.contains('a', 'Namespace view').should('not.exist');
        cy.get('button#Image').click();
        cy.wait('@images')
            .its('request.body.variables')
            .should(({ query, includeDeployments }) => {
                expect(query).to.contain('Inactive Image:true');
                expect(includeDeployments).to.equal(false);
            });
    });

    it('opens an inactive CVE on affected images when a bookmark requests deployments', () => {
        cy.intercept('POST', '**/graphql?opname=getImageCveMetadata', {
            data: {
                imageCVE: {
                    cve: 'CVE-2026-1234',
                    firstDiscoveredInSystem: null,
                    publishedOn: null,
                    distroTuples: [],
                },
            },
        });
        cy.intercept('POST', '**/graphql?opname=getImageCveSummaryData', {
            data: { totalImageCount: 0, imageCount: 0, imageCVE: null },
        }).as('summary');
        cy.intercept('POST', '**/graphql?opname=getImagesForCVE', { data: { images: [] } }).as(
            'affectedImages'
        );
        mountView('inactive-images', '/cves/CVE-2026-1234?entityTab=Deployment');
        cy.wait('@summary').its('request.body.variables.includeDeployments').should('eq', false);
        cy.wait('@affectedImages')
            .its('request.body.variables.query')
            .should('contain', 'Inactive Image:true');
        cy.get('button#Image').should('have.attr', 'aria-pressed', 'true');
        cy.get('button#Deployment').should('not.exist');
    });

    it('opens inactive image vulnerabilities when a bookmark requests deployment resources', () => {
        cy.intercept('POST', '**/graphql?opname=getImageDetails', { data: { image: null } });
        const zero = { total: 0, fixable: 0 };
        cy.intercept('POST', '**/graphql?opname=getCVEsForImage', {
            data: {
                imageV2: {
                    __typename: 'ImageV2',
                    id: 'example',
                    digest: 'example',
                    name: null,
                    metadata: null,
                    imageVulnerabilities: [],
                    imageVulnerabilityCount: 0,
                    imageCVECountBySeverity: {
                        __typename: 'ResourceCountByCVESeverity',
                        critical: zero,
                        important: zero,
                        moderate: zero,
                        low: zero,
                        unknown: zero,
                    },
                },
            },
        }).as('vulns');
        mountView('inactive-images', '/images/example?detailsTab=Resources');
        cy.wait('@vulns')
            .its('request.body.variables.query')
            .should('contain', 'Inactive Image:true');
        cy.findByRole('tab', { name: 'Resources' }).should('not.exist');
        cy.findByRole('tab', { name: 'Vulnerabilities' }).should(
            'have.attr',
            'aria-selected',
            'true'
        );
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
