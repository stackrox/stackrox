import { useMemo } from 'react';
import {
    DescriptionList,
    DescriptionListDescription,
    DescriptionListGroup,
    DescriptionListTerm,
    List,
    ListItem,
} from '@patternfly/react-core';

import type { ClusterHealthStatus, ScannerV4DatabaseStatus } from 'types/cluster.proto';

import { healthStatusLabels } from '../../cluster.constants';
import { buildStatusMessage } from '../../cluster.helpers';
import ClusterHealthPanel from '../ClusterHealthPanel';
import ScannerStatus from './ScannerStatus';

export type ScannerPanelProps = {
    healthStatus: ClusterHealthStatus;
};

function resolveDbHealthStatus(
    desiredPods?: number,
    readyPods?: number,
    databaseStatus?: ScannerV4DatabaseStatus | null
): string {
    if (!desiredPods) {
        return 'n/a';
    }
    if (!readyPods) {
        return healthStatusLabels.UNHEALTHY;
    }
    if (databaseStatus?.mode === 'MODE_INVALID') {
        return healthStatusLabels.UNHEALTHY;
    }
    if (databaseStatus?.mode === 'MODE_FALLBACK') {
        return healthStatusLabels.DEGRADED;
    }
    return healthStatusLabels.HEALTHY;
}

function ScannerPanel({ healthStatus }: ScannerPanelProps) {
    const { scannerHealthInfo, scannerHealthStatus, sensorHealthStatus, lastContact } =
        healthStatus;

    // Only worth a row when the database is not on the major it should be.
    const databaseStatus = scannerHealthInfo?.databaseStatus;
    const databaseVersion =
        databaseStatus && databaseStatus.mode !== 'MODE_NORMAL'
            ? databaseStatus.runningPostgresVersion
            : '';

    const statusMessage = useMemo(
        () => buildStatusMessage(scannerHealthStatus, lastContact, sensorHealthStatus),
        [scannerHealthStatus, sensorHealthStatus, lastContact]
    );

    return (
        <ClusterHealthPanel header={<ScannerStatus healthStatus={healthStatus} />}>
            <DescriptionList>
                <DescriptionListGroup>
                    <DescriptionListTerm>Status</DescriptionListTerm>
                    <DescriptionListDescription>{statusMessage}</DescriptionListDescription>
                </DescriptionListGroup>
                {scannerHealthInfo && (
                    <>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Pods ready</DescriptionListTerm>
                            <DescriptionListDescription>
                                {scannerHealthInfo?.totalReadyAnalyzerPods ?? 'n/a'}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Pods expected</DescriptionListTerm>
                            <DescriptionListDescription>
                                {scannerHealthInfo?.totalDesiredAnalyzerPods ?? 'n/a'}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        <DescriptionListGroup>
                            <DescriptionListTerm>Database</DescriptionListTerm>
                            <DescriptionListDescription>
                                {resolveDbHealthStatus(
                                    scannerHealthInfo?.totalDesiredDbPods,
                                    scannerHealthInfo?.totalReadyDbPods,
                                    databaseStatus
                                )}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        {databaseVersion && (
                            <DescriptionListGroup>
                                <DescriptionListTerm>Database version</DescriptionListTerm>
                                <DescriptionListDescription>
                                    PostgresDB {databaseVersion}
                                </DescriptionListDescription>
                            </DescriptionListGroup>
                        )}
                    </>
                )}
                {scannerHealthInfo?.statusErrors && scannerHealthInfo.statusErrors.length > 0 && (
                    <DescriptionListGroup>
                        <DescriptionListTerm>Errors</DescriptionListTerm>
                        <DescriptionListDescription>
                            <List>
                                {scannerHealthInfo.statusErrors.map((err) => (
                                    <ListItem key={err}>{err}</ListItem>
                                ))}
                            </List>
                        </DescriptionListDescription>
                    </DescriptionListGroup>
                )}
            </DescriptionList>
        </ClusterHealthPanel>
    );
}

export default ScannerPanel;
