import { createContext, useContext, useMemo, useRef } from 'react';
import type { MutableRefObject, ReactNode } from 'react';
import { useActiveNamespace } from '@openshift-console/dynamic-plugin-sdk';

export type AuthScope = { namespace?: string };

type ScopeContextValue = {
    // ref is read by the axios adapter at request time.
    ref: MutableRefObject<AuthScope>;
    // scope re-renders consumers when the active namespace changes, so
    // request hooks can key on it and refetch scope-dependent data.
    scope: AuthScope;
};

const ScopeContext = createContext<ScopeContextValue>({ ref: { current: {} }, scope: {} });

/**
 * Provider that automatically tracks the active namespace and updates scope.
 * Provides a ref object via context - the ref's .current value is read by axios at request time.
 */
export function ScopeProvider({ children }: { children: ReactNode }) {
    const [namespace] = useActiveNamespace();
    const scopeRef = useRef<AuthScope>({});

    const scope = useMemo(() => ({ namespace }), [namespace]);
    scopeRef.current = scope;
    const value = useMemo(() => ({ ref: scopeRef, scope }), [scope]);

    return <ScopeContext.Provider value={value}>{children}</ScopeContext.Provider>;
}

/**
 * Hook to access the scope ref.
 * Returns a ref object whose .current property contains the current auth scope.
 */
export function useScope() {
    return useContext(ScopeContext).ref;
}

/**
 * Hook to access the current auth scope as a value.
 * Unlike the scope ref, reading it subscribes the caller to namespace changes.
 */
export function useScopeValue() {
    return useContext(ScopeContext).scope;
}
