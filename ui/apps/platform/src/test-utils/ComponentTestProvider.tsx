import type { ReactNode } from 'react';
import { createStore } from 'redux';
import type { Store } from 'redux';
import { Provider } from 'react-redux';
import { BrowserRouter as Router } from 'react-router-dom';
// import { HistoryRouter as Router } from 'redux-first-history/rr6';
import { CompatRouter } from 'react-router-dom-v5-compat';
import { ApolloProvider } from '@apollo/client';
import noop from 'lodash/noop';

import { FeatureFlagsContext } from 'hooks/useFeatureFlags';
import { MetadataContext } from 'hooks/useMetadata';
import { PublicConfigContext } from 'hooks/usePublicConfig';

import configureApolloClient from 'init/configureApolloClient';

export type ComponentTestProviderProps = {
    children: ReactNode;
    reduxStore?: Store;
};

const defaultStore = createStore(() => ({}), {});

const defaultMetadata = {
    metadata: {
        version: '5.1.0',
        buildFlavor: 'release',
        releaseBuild: true,
        licenseStatus: 'VALID',
        compatibleSensorVersions: [],
    },
    isLoadingMetadata: false,
    isOutdatedVersion: false,
    error: undefined,
    refetchMetadata: noop,
};

const defaultPublicConfig = {
    publicConfig: { loginNotice: null, header: null, footer: null, telemetry: { enabled: false } },
    isLoadingPublicConfig: false,
    error: undefined,
    refetchPublicConfig: noop,
};

const defaultFeatureFlags = {
    isFeatureFlagEnabled: () => false,
    isLoadingFeatureFlags: false,
    error: undefined,
};

// Provides the base application providers for testing
export default function ComponentTestProvider({
    children,
    reduxStore = defaultStore,
}: ComponentTestProviderProps) {
    return (
        <Provider store={reduxStore}>
            <Router>
                <CompatRouter>
                    <ApolloProvider client={configureApolloClient()}>
                        <MetadataContext.Provider value={defaultMetadata}>
                            <PublicConfigContext.Provider value={defaultPublicConfig}>
                                <FeatureFlagsContext.Provider value={defaultFeatureFlags}>
                                    {children}
                                </FeatureFlagsContext.Provider>
                            </PublicConfigContext.Provider>
                        </MetadataContext.Provider>
                    </ApolloProvider>
                </CompatRouter>
            </Router>
        </Provider>
    );
}
