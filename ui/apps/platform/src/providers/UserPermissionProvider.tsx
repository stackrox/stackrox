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
    // The namespace is not read by the request itself, whose scope header the
    // axios adapter injects at request time; it keys the fetch deliberately.
    const { namespace } = useScopeValue();
    // eslint-disable-next-line @eslint-react/exhaustive-deps -- namespace is an intentional refetch trigger.
    const requestFn = useCallback(() => fetchUserRolePermissions(), [namespace]);
    const { data, isLoading } = useRestQuery(requestFn);
    const userRolePermissions = data?.response ?? { resourceToAccess: {} };
    const isLoadingPermissions = isLoading;

    return (
        <UserPermissionContext.Provider value={{ userRolePermissions, isLoadingPermissions }}>
            {children}
        </UserPermissionContext.Provider>
    );
}
