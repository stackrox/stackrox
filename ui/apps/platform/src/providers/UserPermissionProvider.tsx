import { useCallback } from 'react';
import type { ReactNode } from 'react';
import { useScopeValue } from 'ConsolePlugin/ScopeContext';
import { UserPermissionContext } from 'hooks/usePermissions';

import { fetchUserRolePermissions } from 'services/RolesService';
import useRestQuery from 'hooks/useRestQuery';

export function UserPermissionProvider({ children }: { children: ReactNode }) {
    // Permission responses report the token minted for the active namespace,
    // so refetch whenever the console's active namespace changes: a user who
    // lacks cluster-wide access gets an empty map on all namespaces but must
    // recover the permissions of a namespace they can read once selected.
    // The scope header is injected by the axios adapter at request time; the
    // namespace tags the response so a stale one is never republished.
    const { namespace } = useScopeValue();
    const requestFn = useCallback(
        () => fetchUserRolePermissions().then(({ response }) => ({ namespace, response })),
        [namespace]
    );
    const { data, isLoading } = useRestQuery(requestFn);
    // A response fetched for another namespace — in flight or rejected after
    // a switch — must not leak permissions into the active scope.
    const userRolePermissions =
        data && data.namespace === namespace ? data.response : { resourceToAccess: {} };
    const isLoadingPermissions = isLoading;

    return (
        <UserPermissionContext.Provider value={{ userRolePermissions, isLoadingPermissions }}>
            {children}
        </UserPermissionContext.Provider>
    );
}
