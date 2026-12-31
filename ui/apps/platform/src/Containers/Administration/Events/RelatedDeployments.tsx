import { useCallback, useState } from 'react';
import { Link } from 'react-router-dom-v5-compat';
import { Content, ExpandableSection, Pagination, Title } from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';

import DateDistance from 'Components/DateDistance';
import TbodyUnified from 'Components/TableStateTemplates/TbodyUnified';
import useRestQuery from 'hooks/useRestQuery';
import { vulnerabilitiesAllImagesPath } from 'routePaths';
import { fetchDeploymentsCount, listDeployments } from 'services/DeploymentsService';
import { getTableUIState } from 'utils/getTableUIState';
import { getUrlQueryStringForSearchFilter } from 'utils/searchUtils';

const DEFAULT_PER_PAGE = 10;
const sortOption = { field: 'Deployment', reversed: false };

export type RelatedDeploymentsProps = {
    imageId: string;
    loadOnExpand?: boolean;
};

function RelatedDeployments({ imageId, loadOnExpand = false }: RelatedDeploymentsProps) {
    const [isExpanded, setIsExpanded] = useState(false);
    const [shouldLoad, setShouldLoad] = useState(!loadOnExpand);
    const [page, setPage] = useState(1);
    const [perPage, setPerPage] = useState(DEFAULT_PER_PAGE);
    const fetchPage = useCallback(async () => {
        const filter = { 'Image ID': `"${imageId}"` };
        const [deployments, count] = await Promise.all([
            listDeployments(filter, sortOption, page, perPage),
            fetchDeploymentsCount(filter),
        ]);
        return { deployments, count };
    }, [imageId, page, perPage]);
    const { data, isLoading, error } = useRestQuery(fetchPage, { enabled: shouldLoad });
    const count = data?.count;
    const tableState = getTableUIState({
        isLoading,
        error,
        data: data?.deployments,
        searchFilter: {},
    });

    if (tableState.type === 'EMPTY' && count === 0) {
        return (
            <div>
                <Title headingLevel="h3" size="md">
                    No deployments currently use this image
                </Title>
                <Content component="p">
                    Deployments that previously used this image may have been deleted or updated.
                </Content>
            </div>
        );
    }

    const content = isExpanded && (
        <>
            {count !== undefined && count > 0 && (
                <Pagination
                    itemCount={count}
                    page={page}
                    perPage={perPage}
                    onSetPage={(_, newPage) => setPage(newPage)}
                    onPerPageSelect={(_, newPerPage) => {
                        setPerPage(newPerPage);
                        setPage(1);
                    }}
                    isCompact
                />
            )}
            <Table variant="compact" aria-label="Related deployments">
                <Thead noWrap>
                    <Tr>
                        <Th>Deployment</Th>
                        <Th>Cluster</Th>
                        <Th>Namespace</Th>
                        <Th>Created</Th>
                    </Tr>
                </Thead>
                <TbodyUnified
                    tableState={tableState}
                    colSpan={4}
                    errorProps={{ title: 'Unable to load related deployments' }}
                    emptyProps={{
                        title: 'No deployments on this page',
                        message: 'Select an earlier page to see related deployments.',
                    }}
                    renderer={({ data: deployments }) => (
                        <Tbody>
                            {deployments.map(
                                ({ id, name, clusterId, cluster, namespace, created }) => (
                                    <Tr key={id}>
                                        <Td dataLabel="Deployment">
                                            <Link
                                                to={`${vulnerabilitiesAllImagesPath}/deployments/${id}`}
                                            >
                                                {name}
                                            </Link>
                                        </Td>
                                        <Td dataLabel="Cluster">
                                            <Link
                                                to={`${vulnerabilitiesAllImagesPath}?${getUrlQueryStringForSearchFilter({ 'Cluster ID': [clusterId] })}`}
                                            >
                                                {cluster}
                                            </Link>
                                        </Td>
                                        <Td dataLabel="Namespace">
                                            <Link
                                                to={`${vulnerabilitiesAllImagesPath}?${getUrlQueryStringForSearchFilter({ 'Cluster ID': [clusterId], Namespace: [`"${namespace}"`] })}`}
                                            >
                                                {namespace}
                                            </Link>
                                        </Td>
                                        <Td dataLabel="Created">
                                            <DateDistance date={created} />
                                        </Td>
                                    </Tr>
                                )
                            )}
                        </Tbody>
                    )}
                />
            </Table>
        </>
    );

    return (
        <ExpandableSection
            isExpanded={isExpanded}
            onToggle={(_event, expanded) => {
                setIsExpanded(expanded);
                setShouldLoad(true);
            }}
            toggleText={
                count === undefined ? 'Related deployments' : `Related deployments (${count})`
            }
        >
            {content}
        </ExpandableSection>
    );
}

export default RelatedDeployments;
