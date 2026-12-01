import { useCallback, useEffect } from 'react';

import useRestQuery from 'hooks/useRestQuery';
import { fetchCVECount, fetchDeploymentCount, fetchImageCount } from 'services/VulnMgmtService';
import type { CountResponse } from 'services/VulnMgmtService';

import type { SeverityTab } from '../../types';
import { severityLabelToSeverity } from '../../utils/searchUtils';
import { useVulnMgmtCacheVersion } from './useVulnMgmtCacheVersion';

export type SeverityCounts = Partial<Record<SeverityTab, number>>;

export function severityScopedQuery(query: string, severity: SeverityTab): string {
    const severityFilter = `Severity:${severityLabelToSeverity(severity)}`;
    return query ? `${query}+${severityFilter}` : severityFilter;
}

/**
 * Runs a single count request. Each count is cached with the existing REST cache
 * (keyed by URL) and refetched when a mutation invalidates the cache.
 */
function useCount(requestFn: () => Promise<CountResponse | undefined>): {
    count: number | undefined;
    isLoading: boolean;
} {
    const cacheVersion = useVulnMgmtCacheVersion();
    const { data, isLoading, refetch } = useRestQuery(requestFn);

    useEffect(() => {
        if (cacheVersion > 0) {
            refetch();
        }
    }, [cacheVersion, refetch]);

    return { count: data?.count, isLoading };
}

/**
 * Fetches the CVE count for each severity as an independent request. Each request
 * carries its own severity predicate, so the database can use the composite
 * (severity, state, isfixable, imageidv2) index instead of scanning the full
 * observed set in one aggregate. Badges render as the individual counts arrive.
 */
export function useVulnMgmtSeverityCounts(query: string): {
    counts: SeverityCounts;
    isLoading: boolean;
} {
    const criticalRequest = useCallback(
        () => fetchCVECount(severityScopedQuery(query, 'Critical')),
        [query]
    );
    const importantRequest = useCallback(
        () => fetchCVECount(severityScopedQuery(query, 'Important')),
        [query]
    );
    const moderateRequest = useCallback(
        () => fetchCVECount(severityScopedQuery(query, 'Moderate')),
        [query]
    );
    const lowRequest = useCallback(() => fetchCVECount(severityScopedQuery(query, 'Low')), [query]);
    const unknownRequest = useCallback(
        () => fetchCVECount(severityScopedQuery(query, 'Unknown')),
        [query]
    );

    const critical = useCount(criticalRequest);
    const important = useCount(importantRequest);
    const moderate = useCount(moderateRequest);
    const low = useCount(lowRequest);
    const unknown = useCount(unknownRequest);

    return {
        counts: {
            Critical: critical.count,
            Important: important.count,
            Moderate: moderate.count,
            Low: low.count,
            Unknown: unknown.count,
        },
        isLoading: [critical, important, moderate, low, unknown].some((count) => count.isLoading),
    };
}

/**
 * Fetches the image and deployment counts. These are independent of the CVE
 * badge counts and are requested only after the page has rendered, since they
 * are considerably more expensive than the per-severity CVE counts.
 */
export function useVulnMgmtEntityCounts(
    query: string,
    enabled: boolean
): {
    imageCount: number | undefined;
    deploymentCount: number | undefined;
    isLoading: boolean;
} {
    const imageRequest = useCallback(
        (): Promise<CountResponse | undefined> =>
            enabled ? fetchImageCount(query) : Promise.resolve(undefined),
        [enabled, query]
    );
    const deploymentRequest = useCallback(
        (): Promise<CountResponse | undefined> =>
            enabled ? fetchDeploymentCount(query) : Promise.resolve(undefined),
        [enabled, query]
    );

    const image = useCount(imageRequest);
    const deployment = useCount(deploymentRequest);

    return {
        imageCount: image.count,
        deploymentCount: deployment.count,
        isLoading: image.isLoading || deployment.isLoading,
    };
}
