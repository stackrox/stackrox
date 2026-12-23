import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { useScopeValue } from 'ConsolePlugin/ScopeContext';
import { UserPermissionContext } from 'hooks/usePermissions';

import { fetchUserRolePermissions } from 'services/RolesService';
import type { Role } from 'services/RolesService';

// Outcome of the request for one namespace, with the response absent when
// the request was denied.
type SettledRequest = {
    namespace: string | undefined;
    response?: Role;
};

export function UserPermissionProvider({ children }: { children: ReactNode }) {
    // Permission responses report the token minted for the active namespace,
    // so refetch whenever the console's active namespace changes: a user who
    // lacks cluster-wide access gets an empty map on all namespaces but must
    // recover the permissions of a namespace they can read once selected.
    // The scope header is injected by the axios adapter at request time; the
    // namespace keys the fetch deliberately.
    const { namespace } = useScopeValue();
    // Outcome of the most recent request, tagged with its namespace. It is
    // the only source the published map may come from, and it is reset
    // during render on a namespace change so the switched-to scope is
    // pending immediately instead of exposing the previous scope's outcome.
    const [settled, setSettled] = useState<SettledRequest | null>(null);
    const [prevNamespace, setPrevNamespace] = useState(namespace);
    if (prevNamespace !== namespace) {
        setPrevNamespace(namespace);
        setSettled(null);
    }

    useEffect(() => {
        let isCurrentRequest = true;
        fetchUserRolePermissions().then(
            ({ response }) => {
                if (isCurrentRequest) {
                    setSettled({ namespace, response });
                }
            },
            () => {
                if (isCurrentRequest) {
                    setSettled({ namespace });
                }
            }
        );
        return () => {
            isCurrentRequest = false;
        };
    }, [namespace]);

    // Publish an outcome only of the active namespace's own request, once it
    // settles: pending scopes and denied requests expose the empty map. The
    // tag guards the window before a superseded request's cleanup runs, where
    // its late response still arrives tagged for its own scope.
    const userRolePermissions =
        settled !== null && settled.namespace === namespace
            ? (settled.response ?? { resourceToAccess: {} })
            : { resourceToAccess: {} };
    const isLoadingPermissions = settled === null || settled.namespace !== namespace;

    return (
        <UserPermissionContext.Provider value={{ userRolePermissions, isLoadingPermissions }}>
            {children}
        </UserPermissionContext.Provider>
    );
}
