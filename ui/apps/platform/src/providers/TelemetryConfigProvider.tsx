import { useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

import useRestQuery from 'hooks/useRestQuery';
import usePublicConfig from 'hooks/usePublicConfig';
import { TelemetryConfigContext } from 'hooks/useTelemetryConfig';
import { initializeAnalytics } from 'init/initializeAnalytics';
import { fetchTelemetryConfig } from 'services/TelemetryConfigService';
import type { TelemetryConfig } from 'services/TelemetryConfigService';

export type TelemetryConfigContextType = {
    telemetryConfig: TelemetryConfig | undefined;
    isLoadingTelemetryConfig: boolean;
    errorTelemetryConfig: Error | undefined;
    isTelemetryConfigured: boolean;
    isAnalyticsReady: boolean;
};

export function TelemetryConfigProvider({ children }: { children: ReactNode }) {
    const { publicConfig, isLoadingPublicConfig } = usePublicConfig();
    const isTelemetryEnabled = publicConfig?.telemetry?.enabled === true;
    const [isAnalyticsInitialized, setIsAnalyticsInitialized] = useState(false);
    const isAnalyticsReady = isTelemetryEnabled && isAnalyticsInitialized;

    const telemetryConfigFetcher = useMemo(() => {
        if (publicConfig && !isLoadingPublicConfig) {
            return fetchTelemetryConfig;
        }
        return () =>
            new Promise<Awaited<ReturnType<typeof fetchTelemetryConfig>> | undefined>((resolve) =>
                resolve(undefined)
            );
    }, [publicConfig, isLoadingPublicConfig]);

    const { data, isLoading, error } = useRestQuery(telemetryConfigFetcher);

    const value: TelemetryConfigContextType = useMemo(
        () => ({
            telemetryConfig: data,
            isLoadingTelemetryConfig: isLoading,
            errorTelemetryConfig: error,
            isTelemetryConfigured: !isLoading && data !== undefined,
            isAnalyticsReady,
        }),
        [data, isLoading, error, isAnalyticsReady]
    );

    useEffect(() => {
        if (isTelemetryEnabled && data) {
            initializeAnalytics(data.storageKeyV1, data.endpoint, data.userId);
            setIsAnalyticsInitialized(true);
        }
    }, [data, isTelemetryEnabled]);

    return (
        <TelemetryConfigContext.Provider value={value}>{children}</TelemetryConfigContext.Provider>
    );
}
