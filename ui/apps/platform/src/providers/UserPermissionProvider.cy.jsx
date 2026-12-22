import { ScopeProvider } from 'ConsolePlugin/ScopeContext';
import usePermissions from 'hooks/usePermissions';
import { UserPermissionProvider } from 'providers/UserPermissionProvider';

import { setActiveNamespaceForCypress } from '../../cypress/mocks/openshift-console-sdk';

function PermissionsProbe() {
    const { hasReadAccess } = usePermissions();
    return (
        <div>
            <span>deployment={hasReadAccess('Deployment') ? 'yes' : 'no'}</span>
            <span>image={hasReadAccess('Image') ? 'yes' : 'no'}</span>
        </div>
    );
}

describe('UserPermissionProvider', () => {
    it('refetches permissions when the active namespace changes', () => {
        cy.intercept('GET', '**/v1/mypermissions', {
            statusCode: 403,
            body: 'Forbidden',
        }).as('permissionsDenied');
        setActiveNamespaceForCypress('#ALL_NS#');

        cy.mount(
            <ScopeProvider>
                <UserPermissionProvider>
                    <PermissionsProbe />
                </UserPermissionProvider>
            </ScopeProvider>
        );

        // All Projects without cluster-wide access: the scoped permission
        // request is rejected and the permission map stays empty.
        cy.contains('deployment=no').should('be.visible');
        cy.wait('@permissionsDenied');

        // Selecting a namespace the user can read must refresh the map for
        // permission-gated views.
        cy.intercept('GET', '**/v1/mypermissions', {
            body: { resourceToAccess: { Deployment: 'READ_ACCESS' } },
        }).as('permissionsAllowed');
        cy.then(() => {
            setActiveNamespaceForCypress('payments');
        });

        cy.contains('deployment=yes').should('be.visible');
        cy.get('@permissionsAllowed.all').should('have.length', 1);
    });

    it('exposes an empty map after a denied refresh in another namespace', () => {
        cy.intercept('GET', '**/v1/mypermissions', {
            body: { resourceToAccess: { Deployment: 'READ_ACCESS' } },
        }).as('permissionsAllowed');
        setActiveNamespaceForCypress('payments');

        cy.mount(
            <ScopeProvider>
                <UserPermissionProvider>
                    <PermissionsProbe />
                </UserPermissionProvider>
            </ScopeProvider>
        );

        cy.contains('deployment=yes').should('be.visible');
        cy.wait('@permissionsAllowed');

        // Switching to All Projects without cluster-wide access rejects the
        // request; the payments map must not survive the denial.
        cy.intercept('GET', '**/v1/mypermissions', {
            statusCode: 403,
            body: 'Forbidden',
        }).as('permissionsDenied');
        cy.then(() => {
            setActiveNamespaceForCypress('#ALL_NS#');
        });

        cy.wait('@permissionsDenied');
        cy.contains('deployment=no').should('be.visible');
        cy.get('@permissionsDenied.all').should('have.length', 1);
    });
});
