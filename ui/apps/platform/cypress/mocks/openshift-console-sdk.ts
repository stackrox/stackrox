/**
 * Mock implementation of @openshift-console/dynamic-plugin-sdk for Cypress component tests.
 * The SDK expects to run inside the OpenShift Console environment and will fail in test runners.
 */
import { useEffect, useState } from 'react';

let activeNamespace: string | undefined;
const namespaceListeners = new Set<() => void>();

export function useActiveNamespace(): [string | undefined, () => void] {
    const [namespace, setNamespace] = useState(activeNamespace);
    useEffect(() => {
        const listener = () => setNamespace(activeNamespace);
        namespaceListeners.add(listener);
        return () => {
            namespaceListeners.delete(listener);
        };
    }, []);
    return [namespace, () => {}];
}

/**
 * Replaces the console's namespace bar: sets the active namespace and notifies
 * every mounted useActiveNamespace consumer, letting component tests drive the
 * namespace transitions that re-scope plugin requests.
 */
export function setActiveNamespaceForCypress(namespace: string | undefined) {
    activeNamespace = namespace;
    namespaceListeners.forEach((listener) => listener());
}
