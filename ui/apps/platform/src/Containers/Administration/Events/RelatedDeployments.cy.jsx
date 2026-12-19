import RelatedDeployments from './RelatedDeployments';

const imageId = '360728af-a641-40ae-9bbf-10624841947d';
const title = 'No deployments currently use this image';
const message = 'Deployments that previously used this image may have been deleted or updated.';

describe('Related deployments for an unused image', () => {
    beforeEach(() => {
        const query = { query: `Image ID:"${imageId}"` };
        cy.intercept({ pathname: '/v1/deployments', query }, { deployments: [] }).as('list');
        cy.intercept({ pathname: '/v1/deploymentscount', query }, { count: 0 }).as('count');
    });

    it('shows the message after expansion in the events list', () => {
        cy.mount(<RelatedDeployments imageId={imageId} loadOnExpand />);
        cy.findByRole('button', { name: 'Related deployments', expanded: false });
        cy.get('@list.all').should('have.length', 0);
        cy.get('@count.all').should('have.length', 0);
        cy.findByRole('button', { name: 'Related deployments' }).click();
        cy.findByRole('heading', { name: title }).should('be.visible');
        cy.findByText(message).should('be.visible');
        cy.findByRole('table').should('not.exist');
    });

    it('shows the message immediately after the details lookup', () => {
        cy.mount(<RelatedDeployments imageId={imageId} />);
        cy.findByRole('heading', { name: title }).should('be.visible');
        cy.findByText(message).should('be.visible');
        cy.findByRole('button', { name: /Related deployments/ }).should('not.exist');
    });
});
