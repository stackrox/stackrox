import { useEffect } from 'react';
import type { ReactElement } from 'react';
import {
    Card,
    CardBody,
    CardHeader,
    CardTitle,
    Content,
    Flex,
    FlexItem,
} from '@patternfly/react-core';

import useRestQuery from 'hooks/useRestQuery';
import { fetchScannerV4DatabaseStatus } from 'services/IntegrationHealthService';
import type { ScannerV4DatabaseStatus } from 'types/cluster.proto';
import { getAxiosErrorMessage } from 'utils/responseErrorUtils';

import { ErrorIcon, SpinnerIcon, SuccessIcon, WarningIcon } from '../CardHeaderIcons';

type DatabaseHealthInfo = {
    variant: 'success' | 'warning' | 'unknown';
    label: string;
    messages: string[];
};

function getDatabaseHealthInfo(
    status: ScannerV4DatabaseStatus | null | undefined
): DatabaseHealthInfo {
    if (status?.mode === 'MODE_FALLBACK') {
        return {
            variant: 'warning',
            label: 'upgrade incomplete',
            messages: [
                `The database is running PostgreSQL ${status.runningPostgresVersion} instead of ${status.expectedPostgresVersion}.`,
                'Scanning is unaffected, but the upgrade is retried every time the database starts and the next major version cannot be applied until it succeeds.',
                'Check the scanner-v4-db init container logs. The usual cause is not enough free space on the database volume.',
            ],
        };
    }

    if (status?.mode === 'MODE_NORMAL') {
        return {
            variant: 'success',
            label: 'no errors',
            messages: [],
        };
    }

    // Everything else is unknown: no status because Scanner V4 is not deployed in the
    // Central cluster, MODE_INVALID because it is but could not say, or a mode added
    // after this code was written. None is a problem to report, none is an all-clear.
    return {
        variant: 'unknown',
        label: 'version unknown',
        messages: [],
    };
}

type ScannerV4DatabaseHealthCardProps = {
    pollingCount: number;
};

function ScannerV4DatabaseHealthCard({
    pollingCount,
}: ScannerV4DatabaseHealthCardProps): ReactElement {
    const { data, isLoading, error, refetch } = useRestQuery(fetchScannerV4DatabaseStatus);

    useEffect(() => {
        if (pollingCount > 0) {
            refetch();
        }
    }, [pollingCount, refetch]);

    const databaseHealthInfo = getDatabaseHealthInfo(data);

    // Zero is the major the scanner could not determine, and rendering it as a condition
    // would put a bare "0" in the header.
    const runningMajor = data?.runningPostgresVersion ?? 0;

    // Only until the first response, so that the card does not flicker on every poll.
    const isLoadingInitialRequest = isLoading && pollingCount === 0;

    let icon = SpinnerIcon;
    if (!isLoadingInitialRequest) {
        if (error || databaseHealthInfo.variant === 'unknown') {
            icon = ErrorIcon;
        } else if (databaseHealthInfo.variant === 'warning') {
            icon = WarningIcon;
        } else {
            icon = SuccessIcon;
        }
    }

    return (
        <Card isCompact>
            <CardHeader>
                <Flex>
                    <FlexItem>{icon}</FlexItem>
                    <FlexItem>
                        <CardTitle component="h2">Scanner V4 database health</CardTitle>
                    </FlexItem>
                    {!isLoadingInitialRequest && !error && (
                        <FlexItem>{databaseHealthInfo.label}</FlexItem>
                    )}
                    {!error && runningMajor > 0 && (
                        <FlexItem align={{ default: 'alignRight' }}>
                            PostgreSQL {runningMajor}
                        </FlexItem>
                    )}
                </Flex>
            </CardHeader>
            {/* useRestQuery keeps the last response when a poll fails, so the error has to
                suppress it: describing a state that may no longer hold, next to the error
                saying it could not be read, is worse than saying only that it failed. */}
            {!error && databaseHealthInfo.messages.length > 0 && (
                <CardBody>
                    {databaseHealthInfo.messages.map((message) => (
                        <Content component="p" key={message}>
                            {message}
                        </Content>
                    ))}
                </CardBody>
            )}
            {error && (
                <CardBody>
                    <Content component="p">
                        There was an error querying the Scanner V4 database status:
                    </Content>
                    <Content component="p">{getAxiosErrorMessage(error)}</Content>
                </CardBody>
            )}
        </Card>
    );
}

export default ScannerV4DatabaseHealthCard;
