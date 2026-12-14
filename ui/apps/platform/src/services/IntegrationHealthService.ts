import type { IntegrationHealth } from 'types/integrationHealth.proto';

import axios from './instance';

/**
 * Fetch array of integration health objects.
 */

export const fetchBackupIntegrationsHealth = () =>
    axios
        .get<{ integrationHealth: IntegrationHealth[] }>('/v1/integrationhealth/externalbackups')
        .then((response) => response?.data?.integrationHealth ?? []);

export const fetchImageIntegrationsHealth = () =>
    axios
        .get<{ integrationHealth: IntegrationHealth[] }>('/v1/integrationhealth/imageintegrations')
        .then((response) => response?.data?.integrationHealth ?? []);

export const fetchNotifierIntegrationsHealth = () =>
    axios
        .get<{ integrationHealth: IntegrationHealth[] }>('/v1/integrationhealth/notifiers')
        .then((response) => response?.data?.integrationHealth ?? []);

export const fetchDeclarativeConfigurationsHealth = () =>
    axios
        .get<{ integrationHealth: IntegrationHealth[] }>('/v1/integrationhealth/declarativeconfigs')
        .then((response) => response?.data?.integrationHealth ?? []);

export type ScannerComponent = 'SCANNER' | 'SCANNER_V4';

export type VulnerabilityDefinitionsSource = {
    name: string;
    lastUpdatedTimestamp?: string; // ISO 8601 timestamp, absent if the source was never loaded
};

export type VulnerabilityDefinitionsInfo = {
    lastUpdatedTimestamp?: string; // ISO 8601 timestamp, absent if any source time is unknown
    sources?: VulnerabilityDefinitionsSource[]; // Scanner V4 only
};

export const fetchVulnerabilityDefinitionsInfo = (component: ScannerComponent) => {
    return axios
        .get<VulnerabilityDefinitionsInfo>(
            `/v1/integrationhealth/vulndefinitions?component=${component}`
        )
        .then((response) => response?.data ?? {});
};
