// excerpt from services/ClustersService.ts

type ClusterRegistrationSecret = {
    id: string;
    name: string;
};

export function cleanupClusterRegistrationSecretsWithName(nameToDelete: string) {
    // Clean up existing CRSs, if they exist
    return cy.env(['ROX_AUTH_TOKEN']).then(({ ROX_AUTH_TOKEN }) => {
        const auth = { bearer: ROX_AUTH_TOKEN };

        cy.request({ url: '/v1/cluster-init/crs', auth }).as('listCrs');

        return cy
            .get('@listCrs')
            .then((res: Cypress.Response<{ items: ClusterRegistrationSecret[] }>) => {
                const automationTokens = res.body.items.filter(({ name }) => name === nameToDelete);
                const body = { ids: automationTokens.map(({ id }) => id) };
                return cy.request({
                    url: '/v1/cluster-init/crs/revoke',
                    body,
                    auth,
                    method: 'PATCH',
                });
            });
    });
}
