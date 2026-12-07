import imageCvesDescending from '../../fixtures/vulnmanagement/imageCves.json';
import { selectors } from './VulnerabilityManagement.selectors';
import withAuth from '../../helpers/basicAuth';
import { expectRequestedSort, getRouteMatcherMapForGraphQL } from '../../helpers/request';
import { visit } from '../../helpers/visit';
import {
    assertSortedItems,
    callbackForPairOfAscendingVulnerabilitySeverityValuesFromElements,
    callbackForPairOfDescendingVulnerabilitySeverityValuesFromElements,
} from '../../helpers/sort';
import {
    hasTableColumnHeadings,
    interactAndWaitForVulnerabilityManagementEntities,
    verifySecondaryEntities,
    visitVulnerabilityManagementEntities,
} from './VulnerabilityManagement.helpers';

const entitiesKey = 'image-cves';

describe('Vulnerability Management Image CVEs', () => {
    withAuth();

    it('should display table columns', () => {
        visitVulnerabilityManagementEntities(entitiesKey);

        hasTableColumnHeadings([
            '', // checkbox
            '', // hidden
            'CVE',
            'Operating System',
            'Fixable',
            'Severity',
            'CVSS Score',
            'Env. Impact',
            'Impact Score',
            'Entities',
            'Discovered Time',
            'Published',
            '', // hidden
        ]);
    });

    it('should sort the CVSS Score column', () => {
        const routes = getRouteMatcherMapForGraphQL(['searchOptions', 'getImageCves']);
        visit('/main/vulnerability-management/image-cves', routes, {
            getImageCves: (req) => {
                const results = req.body.variables.pagination.sortOption.reversed
                    ? imageCvesDescending
                    : [...imageCvesDescending].reverse();
                req.reply({ body: { data: { results, count: results.length } } });
            },
        });

        const thSelector = '.rt-th:contains("CVSS Score")';
        function assertScores(expected) {
            cy.get('.rt-tbody .rt-td:nth-child(7)').should((cells) => {
                const scores = Array.from(cells, (cell) => cell.textContent.trim());
                expect(scores).to.deep.equal(expected);
            });
        }

        cy.get(thSelector).should('have.class', '-sort-desc');
        assertScores(['9.8 V3', '4.3 V3', 'N/A']);

        cy.get(thSelector).click();
        cy.wait('@getImageCves')
            .its('request.body.variables')
            .then(expectRequestedSort({ field: 'CVSS', reversed: false }));
        cy.location('search').should('eq', '?sort[0][id]=CVSS&sort[0][desc]=false');
        cy.get(thSelector).should('have.class', '-sort-asc');
        assertScores(['N/A', '4.3 V3', '9.8 V3']);

        cy.get(thSelector).click();
        cy.location('search').should('eq', '?sort[0][id]=CVSS&sort[0][desc]=true');
        cy.get(thSelector).should('have.class', '-sort-desc');
        assertScores(['9.8 V3', '4.3 V3', 'N/A']);
    });

    // TODO Investigate whether not yet supported or incorrect field in payload.
    it.skip('should sort the Severity column', () => {
        visitVulnerabilityManagementEntities(entitiesKey);

        const thSelector = '.rt-th:contains("Severity")';
        const tdSelector = '.rt-td:nth-child(6)';

        // 0. Initial table state indicates that the column is not sorted.
        cy.get(thSelector)
            .should('not.have.class', '-sort-asc')
            .should('not.have.class', '-sort-desc');

        // 1. Sort ascending by the column.
        interactAndWaitForVulnerabilityManagementEntities(() => {
            cy.get(thSelector).click();
        }, entitiesKey);
        cy.location('search').should('eq', '?sort[0][id]=Severity&sort[0][desc]=false');

        cy.get(thSelector).should('have.class', '-sort-asc');
        cy.get(tdSelector).then((items) => {
            assertSortedItems(
                items,
                callbackForPairOfAscendingVulnerabilitySeverityValuesFromElements
            );
        });

        // 2. Sort descending by the column.
        interactAndWaitForVulnerabilityManagementEntities(() => {
            cy.get(thSelector).click();
        }, entitiesKey);
        cy.location('search').should('eq', '?sort[0][id]=Severity&sort[0][desc]=true');

        cy.get(thSelector).should('have.class', '-sort-desc');
        cy.get(tdSelector).then((items) => {
            assertSortedItems(
                items,
                callbackForPairOfDescendingVulnerabilitySeverityValuesFromElements
            );
        });
    });

    it('should display vulnerability descriptions', () => {
        visitVulnerabilityManagementEntities(entitiesKey);

        // Balance positive and negative assertions.
        cy.get(selectors.cveDescription).should('exist');
        cy.get(`${selectors.cveDescription}:contains("No description available")`).should(
            'not.exist'
        );
    });

    // Argument 3 in verify functions is index of column which has the links.
    // The one-based index includes checkbox, hidden, invisible.

    // Some tests might fail in local deployment.

    it('should display links for deployments', () => {
        verifySecondaryEntities(entitiesKey, 'deployments', 10);
    });

    it('should display links for images', () => {
        verifySecondaryEntities(entitiesKey, 'images', 10);
    });

    it('should display links for image-components', () => {
        verifySecondaryEntities(entitiesKey, 'image-components', 10);
    });
});
