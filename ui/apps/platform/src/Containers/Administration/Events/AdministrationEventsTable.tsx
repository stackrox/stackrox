import type { ReactElement } from 'react';
import { Flex } from '@patternfly/react-core';
import { Link } from 'react-router-dom-v5-compat';
import { ExpandableRowContent, Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';

import WatchedImageLabel from 'Components/WatchedImageLabel';
import IconText from 'Components/PatternFly/IconText/IconText';
import type { UseURLSortResult } from 'hooks/useURLSort';
import {
    hasAdministrationEventsFilter,
    lastOccurredAtField,
    numOccurrencesField,
} from 'services/AdministrationEventsService';
import type { AdministrationEvent } from 'services/AdministrationEventsService';
import type { SearchFilter } from 'types/search';
import { administrationEventsBasePath } from 'routePaths';

import { getLevelIcon, getLevelText } from './AdministrationEvent';
import AdministrationEventHintMessage from './AdministrationEventHintMessage';

import AdministrationEventsEmptyState from './AdministrationEventsEmptyState';
import RelatedDeployments from './RelatedDeployments';
import useWatchedEventImages from './useWatchedEventImages';

const colSpan = 5;

export type AdministrationEventsTableProps = {
    events: AdministrationEvent[];
    getSortParams: UseURLSortResult['getSortParams'];
    searchFilter: SearchFilter;
};

function AdministrationEventsTable({
    events,
    getSortParams,
    searchFilter,
}: AdministrationEventsTableProps): ReactElement {
    const isWatched = useWatchedEventImages(events);
    return (
        <Table variant="compact">
            <Thead>
                <Tr>
                    <Th>Domain</Th>
                    <Th modifier="nowrap">Resource type</Th>
                    <Th>Level</Th>
                    <Th sort={getSortParams(lastOccurredAtField)}>Last occurred</Th>
                    <Th sort={getSortParams(numOccurrencesField)}>Count</Th>
                </Tr>
            </Thead>
            {events.length === 0 ? (
                <AdministrationEventsEmptyState
                    colSpan={colSpan}
                    hasFilter={hasAdministrationEventsFilter(searchFilter)}
                />
            ) : (
                events.map((event) => {
                    const { domain, id, lastOccurredAt, level, numOccurrences, resource } = event;
                    const { type: resourceType } = resource;

                    return (
                        <Tbody key={id} isExpanded>
                            <Tr style={{ borderBottom: 'none' }}>
                                <Td dataLabel="Domain" modifier="nowrap">
                                    <Link to={`${administrationEventsBasePath}/${id}`}>
                                        {domain}
                                    </Link>
                                </Td>
                                <Td dataLabel="Resource type" modifier="nowrap">
                                    <Flex alignItems={{ default: 'alignItemsCenter' }}>
                                        {resourceType}
                                        {isWatched(resource) && <WatchedImageLabel />}
                                    </Flex>
                                </Td>
                                <Td dataLabel="Level">
                                    <IconText
                                        icon={getLevelIcon(level)}
                                        text={getLevelText(level)}
                                    />
                                </Td>
                                <Td dataLabel="Last occurred" modifier="nowrap">
                                    {lastOccurredAt}
                                </Td>
                                <Td dataLabel="Count">{numOccurrences}</Td>
                            </Tr>
                            <Tr>
                                <Td colSpan={colSpan}>
                                    <ExpandableRowContent>
                                        <AdministrationEventHintMessage event={event} />
                                        {resourceType === 'Image' && resource.id && (
                                            <RelatedDeployments
                                                imageId={resource.id}
                                                loadOnExpand
                                            />
                                        )}
                                    </ExpandableRowContent>
                                </Td>
                            </Tr>
                        </Tbody>
                    );
                })
            )}
        </Table>
    );
}

export default AdministrationEventsTable;
