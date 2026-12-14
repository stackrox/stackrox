import withAuth from '../../helpers/basicAuth';
import {
    integrationHealthVulnDefinitionsAlias,
    setClock,
    visitSystemHealth,
} from '../../helpers/systemHealth';

const statusSelector =
    'div:has(.pf-v6-c-card__header:contains("Scanner V4 Vulnerability Definitions"))';
const sourcesSelector = '[data-testid="vulnerability-definitions-sources"]';

describe('System Health Vulnerability Definitions', () => {
    withAuth();

    it('should have widget and up to date text', () => {
        const currentDatetime = new Date('2020-12-10T02:04:59.377369440Z'); // exactly 23 hours after last updated
        const lastUpdatedTimestamp = '2020-12-09T03:04:59.377369440Z';

        const staticResponseMap = {
            [integrationHealthVulnDefinitionsAlias]: { body: { lastUpdatedTimestamp } },
        };

        setClock(currentDatetime); // call before visit
        visitSystemHealth(staticResponseMap);

        cy.get(`${statusSelector}:contains("up to date")`);
    });

    it('should have widget and out of date text and time', () => {
        const currentDatetime = new Date('2020-12-10T03:04:59.377369440Z'); // exactly 24 hours after last updated
        const lastUpdatedTimestamp = '2020-12-09T03:04:59.377369440Z';

        const staticResponseMap = {
            [integrationHealthVulnDefinitionsAlias]: { body: { lastUpdatedTimestamp } },
        };

        setClock(currentDatetime); // call before visit
        visitSystemHealth(staticResponseMap);

        cy.get(`${statusSelector}:contains("out of date")`);
    });

    it('should have up to date text and source table when all sources are up to date', () => {
        const currentDatetime = new Date('2020-12-10T02:04:59.377369440Z');
        const lastUpdatedTimestamp = '2020-12-09T03:04:59.377369440Z'; // 23 hours before
        const sources = [
            { name: 'nvd', lastUpdatedTimestamp },
            { name: 'rhel-vex', lastUpdatedTimestamp: '2020-12-10T01:04:59.377369440Z' },
        ];

        const staticResponseMap = {
            [integrationHealthVulnDefinitionsAlias]: { body: { lastUpdatedTimestamp, sources } },
        };

        setClock(currentDatetime); // call before visit
        visitSystemHealth(staticResponseMap);

        cy.get(`${statusSelector} .pf-v6-c-card__header:contains("up to date")`);
        cy.get(`${statusSelector} ${sourcesSelector} tr:contains("nvd"):contains("up to date")`);
        cy.get(
            `${statusSelector} ${sourcesSelector} tr:contains("rhel-vex"):contains("up to date")`
        );
    });

    it('should have count of out of date sources when some sources are out of date', () => {
        const currentDatetime = new Date('2020-12-10T03:04:59.377369440Z');
        const lastUpdatedTimestamp = '2020-12-09T03:04:59.377369440Z'; // 24 hours before
        const sources = [
            { name: 'nvd', lastUpdatedTimestamp },
            { name: 'rhel-vex', lastUpdatedTimestamp: '2020-12-10T02:04:59.377369440Z' },
        ];

        const staticResponseMap = {
            [integrationHealthVulnDefinitionsAlias]: { body: { lastUpdatedTimestamp, sources } },
        };

        setClock(currentDatetime); // call before visit
        visitSystemHealth(staticResponseMap);

        cy.get(`${statusSelector} .pf-v6-c-card__header:contains("1 of 2 sources out of date")`);
        cy.get(`${statusSelector} ${sourcesSelector} tr:contains("nvd"):contains("out of date")`);
        cy.get(
            `${statusSelector} ${sourcesSelector} tr:contains("rhel-vex"):contains("up to date")`
        );
    });

    it('should show never for a source that was never loaded', () => {
        const currentDatetime = new Date('2020-12-10T02:04:59.377369440Z');
        const lastUpdatedTimestamp = '2020-12-10T01:04:59.377369440Z';
        const sources = [{ name: 'nvd', lastUpdatedTimestamp }, { name: 'osv' }];

        const staticResponseMap = {
            [integrationHealthVulnDefinitionsAlias]: { body: { lastUpdatedTimestamp, sources } },
        };

        setClock(currentDatetime); // call before visit
        visitSystemHealth(staticResponseMap);

        cy.get(`${statusSelector} .pf-v6-c-card__header:contains("1 of 2 sources out of date")`);
        cy.get(`${statusSelector} ${sourcesSelector} tr:contains("osv"):contains("never")`);
    });

    it('should show sources when the overall last updated time is unknown', () => {
        const currentDatetime = new Date('2020-12-10T02:04:59.377369440Z');
        const sources = [
            { name: 'nvd' },
            { name: 'rhel-vex', lastUpdatedTimestamp: '2020-12-10T01:04:59.377369440Z' },
        ];

        const staticResponseMap = {
            [integrationHealthVulnDefinitionsAlias]: { body: { sources } },
        };

        setClock(currentDatetime); // call before visit
        visitSystemHealth(staticResponseMap);

        cy.get(`${statusSelector} .pf-v6-c-card__header:contains("1 of 2 sources out of date")`);
        cy.get(`${statusSelector} ${sourcesSelector} tr:contains("nvd"):contains("never")`);
    });
});
