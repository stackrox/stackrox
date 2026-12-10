import { FeatureFlagsContext } from 'hooks/useFeatureFlags';
import { UserPermissionContext } from 'hooks/usePermissions';
import ComponentTestProvider from 'test-utils/ComponentTestProvider';
import { graphqlUrl } from 'test-utils/apiEndpoints';
import {
    vulnManagementImagesPath,
    vulnManagementPath,
    vulnerabilitiesAllImagesPath,
} from 'routePaths';
import { getQueryObject } from 'utils/queryStringUtils';

import ImagesAtMostRisk from './ImagesAtMostRisk';

/**
 * @typedef {typeof vulnCounts} VulnCounts
 */

/**
 * @param {string} id
 * @param {string} remote
 * @param {string} fullName
 * @param {number} priority
 * @param {VulnCounts} imageVulnerabilityCounter
 */
function makeMockImage(id, remote, fullName, priority, imageVulnerabilityCounter) {
    return {
        id,
        name: { remote, fullName },
        priority,
        imageVulnerabilityCounter,
    };
}

const totalImportant = 120;
const fixableImportant = 80;
const totalCritical = 100;
const fixableCritical = 60;

const vulnCounts = {
    important: {
        total: totalImportant,
        fixable: fixableImportant,
    },
    critical: {
        total: totalCritical,
        fixable: fixableCritical,
    },
};

const mockImages = [1, 2, 3, 4, 5, 6].map((n) =>
    makeMockImage(`${n}`, `name-${n}`, `reg/name-${n}:tag`, n, vulnCounts)
);

const mock = {
    data: {
        images: mockImages,
    },
};

function setup({ search = '', flattenImageData = true, canReadDeployments = true } = {}) {
    window.history.pushState({}, document.title, window.location.pathname + search);

    const featureFlags = {
        isFeatureFlagEnabled: (flag) => flag === 'ROX_FLATTEN_IMAGE_DATA' && flattenImageData,
    };
    const permissions = {
        userRolePermissions: {
            resourceToAccess: {
                Image: 'READ_ACCESS',
                ...(canReadDeployments ? { Deployment: 'READ_ACCESS' } : {}),
            },
        },
        isLoadingPermissions: false,
    };
    cy.intercept('POST', graphqlUrl('getImagesAtMostRisk'), (req) => {
        req.reply(mock);
    });

    cy.mount(
        <ComponentTestProvider>
            <FeatureFlagsContext.Provider value={featureFlags}>
                <UserPermissionContext.Provider value={permissions}>
                    <ImagesAtMostRisk />
                </UserPermissionContext.Provider>
            </FeatureFlagsContext.Provider>
        </ComponentTestProvider>
    );
}

function assertViewAllVulnerableImagesQuery(expectedQuery) {
    cy.findByRole('link', { name: 'View all vulnerable images' })
        .invoke('attr', 'href')
        .should((href) => {
            const [pathname, search] = href.split('?');
            expect(pathname).to.equal(vulnerabilitiesAllImagesPath);
            expect(getQueryObject(search)).to.deep.equal(expectedQuery);
        });
}

describe(Cypress.spec.relative, () => {
    it('should render the correct title based on selected options', () => {
        setup();

        // Default is display all images
        cy.findByText('Images at most risk');

        // Change to display only active images
        cy.findByLabelText('Options').click();
        cy.findByText('Active images').click();

        cy.findByText('Active images at most risk');
    });

    it('should render the correct text and number of CVEs under each column', () => {
        setup();

        // Note that in this case the mock data uses the same number of CVEs for every image
        // so we will expect multiple elements matching the below text queries

        // Default should show fixable CVEs
        cy.findAllByText(`${fixableCritical} fixable`).should('have.length', mockImages.length);
        cy.findAllByText(`${fixableImportant} fixable`).should('have.length', mockImages.length);

        // Switch to show total CVEs
        cy.findByLabelText('Options').click();
        cy.findByText('All CVEs').click();

        cy.findAllByText(`${totalCritical} CVEs`).should('have.length', mockImages.length);
        cy.findAllByText(`${totalImportant} CVEs`).should('have.length', mockImages.length);
    });

    it('opens the image Vulnerabilities tab and preserves Dashboard scope on the results list', () => {
        setup({
            search: '?s[Cluster][0]=production&s[Namespace%20ID][0]=ns-123&s[Severity][0]=Critical',
        });

        cy.findByRole('heading', { name: 'Active images at most risk' });
        const secondImageInList = mockImages[1];
        cy.findByRole('link', { name: secondImageInList.name.remote }).click();

        cy.location('pathname').should(
            'eq',
            `${vulnerabilitiesAllImagesPath}/images/${secondImageInList.id}`
        );
        cy.location('search').should((search) => {
            expect(getQueryObject(search)).to.deep.equal({
                vulnerabilityState: 'OBSERVED',
                detailsTab: 'Vulnerabilities',
            });
        });

        cy.go('back');
        cy.findByRole('link', { name: 'View all vulnerable images' }).click();
        cy.location('pathname').should('eq', vulnerabilitiesAllImagesPath);
        cy.location('search').should((search) => {
            expect(getQueryObject(search)).to.deep.equal({
                vulnerabilityState: 'OBSERVED',
                entityTab: 'Image',
                s: {
                    Cluster: ['"production"'],
                    'Namespace ID': ['"ns-123"'],
                    Severity: ['Critical', 'Important'],
                    Fixable: ['Fixable'],
                },
            });
        });
    });

    it('links to vulnerable images with the default widget options when there is no scope', () => {
        setup();

        assertViewAllVulnerableImagesQuery({
            vulnerabilityState: 'OBSERVED',
            entityTab: 'Image',
            s: { Severity: ['Critical', 'Important'], Fixable: ['Fixable'] },
        });
    });

    it('omits the Fixable filter from the link when All CVEs is selected', () => {
        setup();

        cy.findByLabelText('Options').click();
        cy.findByRole('button', { name: 'All CVEs' }).click();

        assertViewAllVulnerableImagesQuery({
            vulnerabilityState: 'OBSERVED',
            entityTab: 'Image',
            s: { Severity: ['Critical', 'Important'] },
        });
    });

    it('does not add an image status filter to the link when Active images is selected', () => {
        setup();

        cy.findByLabelText('Options').click();
        cy.findByRole('button', { name: 'Active images' }).click();
        cy.findByRole('heading', { name: 'Active images at most risk' });

        // VM 2.0 has no visible filter for active images.
        assertViewAllVulnerableImagesQuery({
            vulnerabilityState: 'OBSERVED',
            entityTab: 'Image',
            s: { Severity: ['Critical', 'Important'], Fixable: ['Fixable'] },
        });
    });

    it('keeps working image links when the flattened image data model is disabled', () => {
        setup({ flattenImageData: false });

        const firstImage = mockImages[0];
        cy.findByRole('link', { name: firstImage.name.remote }).click();
        cy.location('pathname').should('eq', `${vulnManagementPath}/image/${firstImage.id}`);
        cy.location('hash').should('eq', '#image-findings');

        cy.findByRole('link', { name: 'View all images' }).click();
        cy.location('pathname').should('eq', vulnManagementImagesPath);
    });

    it('keeps image risk visible for users without access to vulnerability results', () => {
        setup({ canReadDeployments: false });

        cy.findByText(mockImages[0].name.remote).should('be.visible');
        cy.findByRole('link', { name: mockImages[0].name.remote }).should('not.exist');
        cy.findByRole('link', { name: 'View all vulnerable images' }).should('not.exist');
    });

    it('should contain a button that resets the widget options to default', () => {
        setup();

        const getMenuButton = (name) => cy.findByRole('button', { name });

        cy.findByLabelText('Options').click();

        getMenuButton('Fixable CVEs').should('have.attr', 'aria-pressed', 'true');
        getMenuButton('All CVEs').should('have.attr', 'aria-pressed', 'false');
        getMenuButton('Active images').should('have.attr', 'aria-pressed', 'false');
        getMenuButton('All images').should('have.attr', 'aria-pressed', 'true');

        // Change some options
        getMenuButton('All CVEs').click();
        getMenuButton('Active images').click();

        getMenuButton('Fixable CVEs').should('have.attr', 'aria-pressed', 'false');
        getMenuButton('All CVEs').should('have.attr', 'aria-pressed', 'true');
        getMenuButton('Active images').should('have.attr', 'aria-pressed', 'true');
        getMenuButton('All images').should('have.attr', 'aria-pressed', 'false');

        cy.findByLabelText('Revert to default options').click();

        // re-open menu
        cy.findByLabelText('Options').click();

        // Check return to defaults
        getMenuButton('Fixable CVEs').should('have.attr', 'aria-pressed', 'true');
        getMenuButton('All CVEs').should('have.attr', 'aria-pressed', 'false');
        getMenuButton('Active images').should('have.attr', 'aria-pressed', 'false');
        getMenuButton('All images').should('have.attr', 'aria-pressed', 'true');
    });
});
