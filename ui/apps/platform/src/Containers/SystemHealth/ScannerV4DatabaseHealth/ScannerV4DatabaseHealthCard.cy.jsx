import ScannerV4DatabaseHealthCard from './ScannerV4DatabaseHealthCard';

const endpoint = '/v1/integrationhealth/scannerv4db';

// Central emits unpopulated fields, so a missing status arrives as an explicit null
// rather than an absent key. That is what it answers when Scanner V4 is not deployed
// in its own cluster.
function interceptStatus(status) {
    return cy.intercept('GET', endpoint, (req) => {
        req.reply({ status: status ?? null });
    });
}

const cardHeader = '.pf-v6-c-card__header';
const cardBody = '.pf-v6-c-card__body';

// The icons carry the verdict, so the tests have to assert them and not only the text.
// PatternFly renders them as a bare svg whose color attribute names the status; the
// unknown state uses an uncolored MinusIcon, so no status color is present at all.
const successIcon = `${cardHeader} svg[color*="status--success"]`;
const warningIcon = `${cardHeader} svg[color*="status--warning"]`;
const anyStatusIcon = `${cardHeader} svg[color*="status--"]`;

describe(Cypress.spec.relative, () => {
    it('should report no errors when the database runs the major version expected', () => {
        interceptStatus({
            mode: 'MODE_NORMAL',
            runningPostgresVersion: '16.15',
            expectedPostgresVersion: '16',
            lastUpdated: '2026-12-16T12:00:00Z',
        });

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />);

        cy.get(`${cardHeader}:contains("no errors")`);
        cy.get(`${cardHeader}:contains("PostgresDB 16.15")`);
        cy.get(successIcon);
        cy.get(cardBody).should('not.exist');
    });

    it('should warn and explain when the database fell back to the previous major', () => {
        interceptStatus({
            mode: 'MODE_FALLBACK',
            runningPostgresVersion: '15.17',
            expectedPostgresVersion: '16',
            lastUpdated: '2026-12-16T12:00:00Z',
        });

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />);

        cy.get(`${cardHeader}:contains("warning")`);
        cy.get(`${cardHeader}:contains("PostgresDB 15.17")`);
        cy.get(warningIcon);
        cy.get(`${cardBody}:contains("Running an unsupported configuration of PostgreSQL")`);
        cy.get(`${cardBody}:contains("Current version: 15.17")`);
        cy.get(`${cardBody}:contains("Required version: 16")`);
        // The remediation is the point of the card: say where to look.
        cy.get(`${cardBody}:contains("check the scanner-v4-db init container logs for the cause")`);
    });

    it('should not claim health when the database did not report a version', () => {
        interceptStatus({
            mode: 'MODE_INVALID',
            runningPostgresVersion: '',
            expectedPostgresVersion: '',
            lastUpdated: '2026-12-16T12:00:00Z',
        });

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />);

        cy.get(`${cardHeader}:contains("version unknown")`);
        cy.get(`${cardHeader}:contains("no errors")`).should('not.exist');
        cy.get(anyStatusIcon).should('not.exist');
        cy.get(cardBody).should('not.exist');
    });

    it('should not claim health when Scanner V4 is not deployed', () => {
        interceptStatus(null);

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />);

        cy.get(`${cardHeader}:contains("version unknown")`);
        cy.get(`${cardHeader}:contains("no errors")`).should('not.exist');
        cy.get(anyStatusIcon).should('not.exist');
        cy.get(cardBody).should('not.exist');
    });

    // A mode this release does not know must not fall through to the healthy branch.
    it('should not claim health for an unrecognized mode', () => {
        interceptStatus({
            mode: 'MODE_SOMETHING_NEWER',
            runningPostgresVersion: '17.0',
            expectedPostgresVersion: '17',
            lastUpdated: '2026-12-16T12:00:00Z',
        });

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />);

        // A version it did report must not be called unknown.
        cy.get(`${cardHeader}:contains("unsupported version")`);
        cy.get(`${cardHeader}:contains("PostgresDB 17.0")`);
        cy.get(`${cardHeader}:contains("no errors")`).should('not.exist');
        cy.get(anyStatusIcon).should('not.exist');
    });

    it('should surface a request failure instead of a status', () => {
        cy.intercept('GET', endpoint, (req) => {
            req.reply({ statusCode: 500, body: { message: 'internal error' } });
        });

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />);

        cy.get(
            `${cardBody}:contains("There was an error querying the Scanner V4 database status")`
        );
        cy.get(`${cardHeader}:contains("no errors")`).should('not.exist');
    });

    it('should refetch when the polling count increases', () => {
        interceptStatus({
            mode: 'MODE_NORMAL',
            runningPostgresVersion: '16.15',
            expectedPostgresVersion: '16',
            lastUpdated: '2026-12-16T12:00:00Z',
        }).as('status');

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />).then(({ rerender }) => {
            // Exactly one request on mount: the effect must not duplicate it.
            cy.get('@status.all').should('have.length', 1);
            cy.then(() => rerender(<ScannerV4DatabaseHealthCard pollingCount={1} />));
            cy.get('@status.all').should('have.length', 2);
        });
    });

    // useRestQuery keeps the last response when a poll fails. Reporting a state that may
    // no longer hold, beside an error saying it could not be read, contradicts itself.
    it('should not keep describing a stale status after a poll fails', () => {
        let requestCount = 0;
        cy.intercept('GET', endpoint, (req) => {
            requestCount += 1;
            if (requestCount === 1) {
                req.reply({
                    status: {
                        mode: 'MODE_FALLBACK',
                        runningPostgresVersion: '15.17',
                        expectedPostgresVersion: '16',
                        lastUpdated: '2026-12-16T12:00:00Z',
                    },
                });
            } else {
                req.reply({ statusCode: 500, body: { message: 'internal error' } });
            }
        }).as('status');

        cy.mount(<ScannerV4DatabaseHealthCard pollingCount={0} />).then(({ rerender }) => {
            cy.get(`${cardBody}:contains("Current version: 15.17")`);
            cy.then(() => rerender(<ScannerV4DatabaseHealthCard pollingCount={1} />));

            cy.get(
                `${cardBody}:contains("There was an error querying the Scanner V4 database status")`
            );
            cy.get(`${cardBody}:contains("Current version: 15.17")`).should('not.exist');
            cy.get(`${cardHeader}:contains("PostgresDB 15.17")`).should('not.exist');
        });
    });
});
