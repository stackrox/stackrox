import { useMemo } from 'react';
import {
    DescriptionList,
    DescriptionListDescription,
    DescriptionListGroup,
    DescriptionListTerm,
    List,
    ListItem,
} from '@patternfly/react-core';

import type { ClusterHealthStatus } from 'types/cluster.proto';

import { healthStatusLabels } from '../../cluster.constants';
import { buildScannerDbVersionMessage, buildStatusMessage } from '../../cluster.helpers';
import ClusterHealthPanel from '../ClusterHealthPanel';
import ScannerStatus from './ScannerStatus';

export type ScannerPanelProps = {
    healthStatus: ClusterHealthStatus;
};

function resolveDbHealthStatus(desiredPods?: number, readyPods?: number): string {
    if (!desiredPods) {
        return 'n/a';
    }
    return healthStatusLabels[readyPods ? 'HEALTHY' : 'UNHEALTHY'];
}

function ScannerPanel({ healthStatus }: ScannerPanelProps) {
    const { scannerHealthInfo, scannerHealthStatus, sensorHealthStatus, lastContact } =
        healthStatus;

    const statusMessage = useMemo(
        () => buildStatusMessage(scannerHealthStatus, lastContact, sensorHealthStatus),
        [scannerHealthStatus, sensorHealthStatus, lastContact]
    );

    const dbVersion = buildScannerDbVersionMessage(scannerHealthInfo?.databaseStatus);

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
                                    scannerHealthInfo?.totalReadyDbPods
                                )}
                            </DescriptionListDescription>
                        </DescriptionListGroup>
                        {dbVersion && (
                            <DescriptionListGroup>
                                <DescriptionListTerm>Database version</DescriptionListTerm>
                                <DescriptionListDescription>{dbVersion}</DescriptionListDescription>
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
