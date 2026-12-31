import ComponentTestProvider from 'test-utils/ComponentTestProvider';
import { UserPermissionContext } from 'hooks/usePermissions';

import AdministrationEventDescription from './AdministrationEventDescription';
import AdministrationEventsTable from './AdministrationEventsTable';

const watched = 'quay.io/example/app:stable';
const otherTag = 'quay.io/example/app:dev';
const uuid = '360728af-a641-40ae-9bbf-10624841947d';
const otherUuid = '360728af-a641-40ae-9bbf-10624841947e';
const digest = `sha256:${'c'.repeat(64)}`;

function imageEvent(domain, id, name = '') {
    return {
        id: domain,
        domain,
        resource: { type: 'Image', id, name },
        level: 'ADMINISTRATION_EVENT_LEVEL_ERROR',
        lastOccurredAt: '2026-01-01',
        numOccurrences: '1',
        message: 'Scan failed',
    };
}

function mount(content, permissions) {
    cy.mount(
        <ComponentTestProvider>
            <UserPermissionContext.Provider
                value={{
                    userRolePermissions: { resourceToAccess: permissions },
                    isLoadingPermissions: false,
                }}
            >
                {content}
            </UserPermissionContext.Provider>
        </ComponentTestProvider>
    );
}

describe('Watched images in administration events', () => {
    it('resolves unnamed image events by UUID or digest in batches', () => {
        const events = [
            imageEvent('Watched UUID', uuid),
            imageEvent('Repeated UUID', uuid),
            imageEvent('Unwatched UUID', otherUuid),
            imageEvent('Shared digest', digest),
        ];
        cy.intercept('GET', '/v1/watchedimages', { watchedImages: [{ name: watched }] }).as(
            'watches'
        );
        cy.intercept('GET', '/v1/search?*', {
            results: [
                { id: otherUuid, name: otherTag },
                { id: uuid, name: watched },
            ],
        }).as('uuids');
        cy.intercept('GET', '/v1/images?*', {
            images: [
                { id: digest, name: otherTag },
                { id: digest, name: watched },
            ],
        }).as('digests');

        mount(
            <AdministrationEventsTable
                events={events}
                getSortParams={() => undefined}
                searchFilter={{}}
            />,
            { Image: 'READ_ACCESS', WatchedImage: 'READ_ACCESS' }
        );

        cy.wait('@uuids')
            .its('request.query')
            .should('include', {
                categories: 'IMAGES',
                query: `Image ID:"${uuid}","${otherUuid}"`,
            });
        cy.wait('@digests')
            .its('request.query')
            .should('include', { query: `Image Sha:"${digest}"` });
        ['Watched UUID', 'Repeated UUID', 'Shared digest'].forEach((domain) => {
            cy.findByRole('link', { name: domain })
                .closest('tr')
                .findByText('Watched image')
                .should('be.visible');
        });
        cy.findByRole('link', { name: 'Unwatched UUID' })
            .closest('tr')
            .findByText('Watched image')
            .should('not.exist');
        cy.get('@watches.all').should('have.length', 1);
        cy.get('@uuids.all').should('have.length', 1);
        cy.get('@digests.all').should('have.length', 1);
    });

    it('resolves a named event on the details page with only watch-list access', () => {
        cy.intercept('GET', '/v1/watchedimages', { watchedImages: [{ name: watched }] });
        cy.intercept('GET', '/v1/search?*').as('uuids');
        cy.intercept('GET', '/v1/images?*').as('digests');
        mount(
            <AdministrationEventDescription
                event={imageEvent('Named image', '', `${watched}@${digest}`)}
            />,
            { WatchedImage: 'READ_ACCESS' }
        );
        cy.findByText('Watched image').should('be.visible');
        cy.get('@uuids.all').should('have.length', 0);
        cy.get('@digests.all').should('have.length', 0);
    });
});
