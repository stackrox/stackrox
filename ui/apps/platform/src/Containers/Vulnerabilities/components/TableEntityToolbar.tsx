import type { ReactElement, ReactNode } from 'react';
import {
    Pagination,
    Toolbar,
    ToolbarContent,
    ToolbarGroup,
    ToolbarItem,
} from '@patternfly/react-core';

import type { UseURLPaginationResult } from 'hooks/useURLPagination';

import { DynamicTableLabel } from 'Components/DynamicIcon';

export type TableEntityToolbarProps = {
    /** The toolbar component used for searching, filtering, and displaying filter chips */
    filterToolbar: ReactNode;
    /** The toolbar component used for toggling between different entities for the given CVE context */
    entityToggleGroup: ReactNode;
    /** The current table pagination object */
    pagination: UseURLPaginationResult;
    /** The total number of rows in the table controlled by this toolbar */
    tableRowCount: number;
    /**
     * When true, the total row count is not yet known (e.g. its count query is still
     * resolving). The pagination renders in an indeterminate "of many" mode: the total
     * is shown as "many" (same full layout, so no jump when it resolves) and Next/Last
     * advance only while the current page is full. The list itself is unaffected and
     * remains viewable.
     */
    isRowCountPending?: boolean;
    /**
     * Number of rows currently loaded on the active page. Used, while isRowCountPending,
     * to decide whether a Next page likely exists.
     */
    currentPageItemCount?: number;
    /** Whether or not a filter is currently applied to the table */
    isFiltered: boolean;
    /**
     * Any additional children to be rendered in the toolbar.
     *  These will be rendered between the entityToggleGroup and the pagination.
     */
    children?: ReactNode;
};

/**
 * The TableEntityToolbar component is a toolbar used throughout VM 2.0 to display the filter toolbar, entity toggle group, and pagination.
 */
function TableEntityToolbar({
    filterToolbar,
    entityToggleGroup,
    pagination,
    tableRowCount,
    isRowCountPending = false,
    currentPageItemCount = 0,
    isFiltered,
    children,
}: TableEntityToolbarProps): ReactElement {
    const { page, perPage, setPage, setPerPage } = pagination;
    // While the real count is pending, enable Next only when the current page is full
    // (so there is likely another page), otherwise cap at the last loaded row. The lower
    // bound keeps the current page from ever appearing beyond the last page (e.g. "2 of 1")
    // during the transition while the next page's rows are still loading.
    const provisionalItemCount = Math.max(
        (page - 1) * perPage + currentPageItemCount + (currentPageItemCount === perPage ? 1 : 0),
        (page - 1) * perPage + 1
    );
    const itemCount = isRowCountPending ? provisionalItemCount : tableRowCount;
    return (
        <>
            {filterToolbar}
            <Toolbar>
                <ToolbarContent>
                    <ToolbarGroup className="pf-v6-u-flex-grow-1">
                        <ToolbarItem>{entityToggleGroup}</ToolbarItem>
                        {isFiltered && (
                            <ToolbarItem alignSelf="center">
                                <DynamicTableLabel />
                            </ToolbarItem>
                        )}
                    </ToolbarGroup>
                    <ToolbarGroup align={{ default: 'alignStart' }}>
                        {children}
                        <ToolbarItem variant="pagination">
                            <Pagination
                                itemCount={itemCount}
                                page={page}
                                perPage={perPage}
                                toggleTemplate={
                                    isRowCountPending
                                        ? ({ firstIndex = 0, lastIndex = 0 }) => (
                                              <>
                                                  <b>
                                                      {firstIndex} - {lastIndex}
                                                  </b>{' '}
                                                  of many
                                              </>
                                          )
                                        : undefined
                                }
                                onSetPage={(_, newPage) => setPage(newPage)}
                                onPerPageSelect={(_, newPerPage) => {
                                    setPerPage(newPerPage);
                                }}
                            />
                        </ToolbarItem>
                    </ToolbarGroup>
                </ToolbarContent>
            </Toolbar>
        </>
    );
}

export default TableEntityToolbar;
