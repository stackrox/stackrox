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

import { DangerIcon, ErrorIcon, SpinnerIcon, SuccessIcon, WarningIcon } from '../CardHeaderIcons';

type DatabaseHealthInfo = {
    variant: 'success' | 'warning' | 'invalid';
    label: string;
    messages: string[];
};

function getDatabaseHealthInfo(
    status: ScannerV4DatabaseStatus | null | undefined
): DatabaseHealthInfo {
    if (status?.mode === 'MODE_FALLBACK') {
        return {
            variant: 'warning',
            label: 'warning',
            messages: [
                'Running an unsupported configuration of PostgreSQL. The database upgrade did not complete and is retried on every restart. Please check the scanner-v4-db init container logs for the cause, and fix it before upgrading to the next major version.',
                `Current version: ${status.runningPostgresVersion}`,
                `Required version: ${status.expectedPostgresVersion}`,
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

    // MODE_INVALID: Scanner V4 database version is not supported
    return {
        variant: 'invalid',
        label: 'invalid',
        messages: [
            'Scanner V4 database is running an unsupported version. Please check the scanner-v4-db pod logs.',
        ],
    };
}

type ScannerV4DatabaseHealthCardProps = {
    pollingCount: number;
};

function ScannerV4DatabaseHealthCard({
    pollingCount,
}: ScannerV4DatabaseHealthCardProps): ReactElement | null {
    const { data, isLoading, error, refetch } = useRestQuery(fetchScannerV4DatabaseStatus);

    useEffect(() => {
        if (pollingCount > 0) {
            refetch();
        }
    }, [pollingCount, refetch]);

    // Don't render if Scanner V4 database status after loading
    if (!data && !error && !isLoading) {
        return null;
    }

    const databaseHealthInfo = getDatabaseHealthInfo(data);

    // Only until the first response, so that the card does not flicker on every poll.
    const isLoadingInitialRequest = isLoading && pollingCount === 0;

    let icon = SpinnerIcon;
    if (!isLoadingInitialRequest) {
        if (error) {
            icon = ErrorIcon;
        } else if (databaseHealthInfo.variant === 'warning') {
            icon = WarningIcon;
        } else if (databaseHealthInfo.variant === 'success') {
            icon = SuccessIcon;
        } else if (databaseHealthInfo.variant === 'invalid') {
            icon = DangerIcon;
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
                    {!error && data?.runningPostgresVersion && (
                        <FlexItem align={{ default: 'alignRight' }}>
                            PostgresDB {data.runningPostgresVersion}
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
