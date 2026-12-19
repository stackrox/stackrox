import withAuth from '../../../helpers/basicAuth';
import pf6 from '../../../selectors/pf6';

import {
    eventAlias,
    eventsAlias,
    eventsCountAlias,
    getDescriptionListGroupSelector,
    getDescriptionListTermSelector,
    getFilterQueryForPage,
    interactAndWaitForAdministrationEvents,
    selectFilter,
    visitAdministrationEventFromTableRow,
    visitAdministrationEvents,
} from './AdministrationEvents.helpers';

const event = {
    id: 'fd8dc19a-ab81-5f91-90b7-a6078f69e73f',
    type: 'ADMINISTRATION_EVENT_TYPE_LOG_MESSAGE',
    level: 'ADMINISTRATION_EVENT_LEVEL_ERROR',
    message:
        'error enriching image "quay.io/rhacs-eng/qa:nginx-unprivileged-1.15.12": image enrichment error: error getting metadata for image: quay.io/rhacs-eng/qa:nginx-unprivileged-1.15.12 error: getting metadata from registry: "Public Quay.io": failed to get the manifest digest: Head "https://quay.io/v2/rhacs-eng/qa/manifests/nginx-unprivileged-1.15.12": http: non-successful response (status=401 body="")',
    hint: 'An issue occurred scanning the image. Please ensure that:\n- Scanner can access the registry.\n- Correct credentials are configured for the particular registry / repository.\n- The scanned manifest exists within the registry / repository.',
    domain: 'Image Scanning',
    resource: {
        type: 'Image',
        id: '',
        name: 'gke.gcr.io/calico/node:v3.23.5-gke.10@sha256:c682a6c56c3407d59ecef7bab624b058c9a9d2e2c4feb3dd8c34e667aea47bd0',
    },
    numOccurrences: '1',
    lastOccurredAt: '2023-09-15T18:11:34.269927Z',
    createdAt: '2023-09-15T18:11:34.269927Z',
};

const staticResponseMapForEvent = {
    [eventAlias]: {
        body: { event },
    },
};

const events = [event];

const staticResponseMapForEvents = {
    [eventsAlias]: {
        body: { events },
    },
    [eventsCountAlias]: {
        body: { count: events.length },
    },
};

const staticResponseMapForEvents0 = {
    [eventsAlias]: {
        body: { events: [] },
    },
    [eventsCountAlias]: {
        body: { count: 0 },
    },
};

describe('Administration Events table', () => {
    withAuth();

    it('displays table head cells', () => {
        visitAdministrationEvents(staticResponseMapForEvents);

        cy.get('th:contains("Domain")');
        cy.get('th:contains("Resource type")');
        cy.get('th:contains("Level")');
        cy.get('th:contains("Last occurred")');
        cy.get('th:contains("Count")');
    });

    it('identifies a watched image in the table and on its event page', () => {
        cy.intercept('GET', '/v1/watchedimages', {
            watchedImages: [{ name: 'gke.gcr.io/calico/node:v3.23.5-gke.10' }],
        });
        visitAdministrationEvents(staticResponseMapForEvents);
        cy.get(pf6.tableCell('Resource type')).findByText('Watched image').should('be.visible');
        visitAdministrationEventFromTableRow(0, staticResponseMapForEvent);

        const { createdAt, id, lastOccurredAt, numOccurrences, resource } = event;
        const { name: resourceName, type: resourceType } = resource;

        cy.get('h1:contains("Image Scanning")');
        cy.findByText('Watched image').should('be.visible');
        cy.get(getDescriptionListGroupSelector('Resource type', resourceType));
        cy.get(getDescriptionListGroupSelector('Resource name', resourceName));
        cy.get(getDescriptionListTermSelector('Resource ID')).should('not.exist');
        cy.get(getDescriptionListGroupSelector('Event type', 'Log'));
        cy.get(getDescriptionListGroupSelector('Event ID', id));
        cy.get(getDescriptionListGroupSelector('Created', createdAt));
        cy.get(getDescriptionListGroupSelector('Last occurred', lastOccurredAt));
        cy.get(getDescriptionListGroupSelector('Count', numOccurrences));
    });

    it('has link from event page to table', () => {
        visitAdministrationEvents(staticResponseMapForEvents);
        visitAdministrationEventFromTableRow(0, staticResponseMapForEvent);

        interactAndWaitForAdministrationEvents(() => {
            cy.get('a.pf-v6-c-breadcrumb__link:contains("Administration events")').click();
        }, staticResponseMapForEvents);
    });

    it('links an image event to its current workloads', () => {
        const imageId = 'c41b1d86-4d38-5f6b-b130-7842be0f65ce';
        const deployment = {
            id: '357148f9-c93a-409f-a70d-2f264610d26f',
            name: 'calico-node',
            clusterId: '4a253f67-3ac3-4fdb-bd1f-692660cdc182',
            cluster: 'production',
            namespace: 'kube-system',
            created: event.createdAt,
        };
        const query = { query: `Image ID:"${imageId}"` };
        cy.intercept({ pathname: '/v1/deployments', query }, { deployments: [deployment] }).as(
            'relatedDeployments'
        );
        cy.intercept({ pathname: '/v1/deploymentscount', query }, { count: 1 }).as(
            'relatedDeploymentsCount'
        );
        const imageEvent = { ...event, resource: { ...event.resource, id: imageId } };
        visitAdministrationEvents({
            ...staticResponseMapForEvents,
            [eventsAlias]: { body: { events: [imageEvent] } },
        });
        const allImages = '/main/vulnerabilities/all-images';
        cy.findByRole('button', { name: 'Related deployments', expanded: false });
        cy.get('@relatedDeployments.all').should('have.length', 0);
        cy.get('@relatedDeploymentsCount.all').should('have.length', 0);
        cy.findByRole('button', { name: 'Related deployments' }).click();
        cy.findByRole('table', { name: 'Related deployments' })
            .findByRole('link', { name: deployment.name })
            .should('have.attr', 'href', `${allImages}/deployments/${deployment.id}`);

        visitAdministrationEventFromTableRow(0, {
            [eventAlias]: { body: { event: imageEvent } },
        });
        cy.findByRole('link', { name: imageId }).should(
            'have.attr',
            'href',
            `${allImages}/images/${imageId}`
        );
        cy.findByRole('button', { name: 'Related deployments (1)' }).click();
        cy.get(pf6.tableCell('Deployment'))
            .findByRole('link', { name: deployment.name })
            .should('have.attr', 'href', `${allImages}/deployments/${deployment.id}`);
        const clusterQuery = getFilterQueryForPage('Cluster ID', deployment.clusterId);
        cy.get(pf6.tableCell('Cluster'))
            .findByRole('link', { name: deployment.cluster })
            .invoke('prop', 'href')
            .should('include', `${allImages}?${clusterQuery}`);
        cy.get(pf6.tableCell('Namespace'))
            .findByRole('link', { name: deployment.namespace })
            .invoke('prop', 'href')
            .should(
                'include',
                `${allImages}?${clusterQuery}&${getFilterQueryForPage('Namespace', `"${deployment.namespace}"`)}`
            );
    });

    it('keeps the event time range and returns to page one when filtering by workload', () => {
        const from = '2023-09-15T00:00:00Z';
        const until = '2023-09-16T00:00:00Z';
        visitAdministrationEvents(
            { ...staticResponseMapForEvents, [eventsCountAlias]: { body: { count: 11 } } },
            `?page=2&s[from]=${from}&s[until]=${until}`
        );
        cy.get(`@${eventsAlias}`)
            .its('request.query')
            .should('include', { 'pagination.offset': '10' });
        interactAndWaitForAdministrationEvents(() => {
            cy.findByRole('combobox', { name: 'Filter results by Cluster name' }).type(
                'production{enter}'
            );
        }, staticResponseMapForEvents);
        cy.get(`@${eventsAlias}`).its('request.query').should('include', {
            'filter.from': from,
            'filter.until': until,
            'filter.workloadQuery': 'Cluster:production',
            'pagination.offset': '0',
        });
    });

    it('selects filter for Domain', () => {
        visitAdministrationEvents(staticResponseMapForEvents);

        const value = 'Image Scanning';

        interactAndWaitForAdministrationEvents(
            () => {
                selectFilter('Domain filter menu toggle', value);
            },
            staticResponseMapForEvents // events might not be correct for filter
        );

        cy.location('search').should('contain', getFilterQueryForPage('Event Domain', value));
    });

    it('selects filter for Resource type', () => {
        visitAdministrationEvents(staticResponseMapForEvents);

        const value = 'Image';

        interactAndWaitForAdministrationEvents(
            () => {
                selectFilter('Resource type filter menu toggle', value);
            },
            staticResponseMapForEvents // events might not be correct for filter
        );

        cy.location('search').should('contain', getFilterQueryForPage('Resource Type', value));
    });

    it('selects filter for Level', () => {
        visitAdministrationEvents(staticResponseMapForEvents);

        interactAndWaitForAdministrationEvents(
            () => {
                selectFilter('Level filter menu toggle', 'Error');
            },
            staticResponseMapForEvents // events might not be correct for filter
        );

        cy.location('search').should(
            'contain',
            getFilterQueryForPage('Event Level', 'ADMINISTRATION_EVENT_LEVEL_ERROR')
        );
    });

    it('renders No administration events found', () => {
        visitAdministrationEvents(staticResponseMapForEvents0);

        interactAndWaitForAdministrationEvents(() => {
            selectFilter('Level filter menu toggle', 'Unknown');
        });

        cy.location('search').should(
            'contain',
            getFilterQueryForPage('Event Level', 'ADMINISTRATION_EVENT_LEVEL_UNKNOWN')
        );

        cy.get('h2:contains("No administration events found")');
        cy.get('p:contains("Modify filters and try again")');
    });

    it('renders No administration events', () => {
        visitAdministrationEvents(staticResponseMapForEvents0);

        cy.get('h2:contains("No administration events")');

        cy.get('h2:contains("No administration events found")').should('not.exist');
        cy.get('p:contains("Modify filters and try again")').should('not.exist');
    });
});
