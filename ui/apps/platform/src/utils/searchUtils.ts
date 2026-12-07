import qs from 'qs';
import cloneDeep from 'lodash/cloneDeep';

import type { RestSearchOption } from 'services/searchOptionsToQuery';
import type { Pagination } from 'services/types';
import type {
    ApiSortOption,
    ApiSortOptionSingle,
    GraphQLSortOption,
    SearchFilter,
    SearchQueryOptions,
} from 'types/search';
import { nodeAttributes } from 'Components/CompoundSearchFilter/attributes/node';
import { imageAttributes } from 'Components/CompoundSearchFilter/attributes/image';
import { imageCVEAttributes } from 'Components/CompoundSearchFilter/attributes/imageCVE';
import { imageComponentAttributes } from 'Components/CompoundSearchFilter/attributes/imageComponent';
import {
    Secret as deploymentSecretAttribute,
    ServiceAccount as deploymentServiceAccountAttribute,
    Type as deploymentTypeAttribute,
    deploymentAttributes,
} from 'Components/CompoundSearchFilter/attributes/deployment';
import { namespaceAttributes } from 'Components/CompoundSearchFilter/attributes/namespace';
import {
    clusterIdAttribute,
    clusterKubernetesVersionAttribute,
    clusterLabelAttribute,
    clusterNameAttribute,
    clusterPlatformTypeAttribute,
    clusterTypeAttribute,
} from 'Components/CompoundSearchFilter/attributes/cluster';
import { policyAttributes } from 'Components/CompoundSearchFilter/attributes/policy';
import { profileName } from 'Components/CompoundSearchFilter/attributes/profile';
import { virtualMachineAttributes } from 'Components/CompoundSearchFilter/attributes/virtualMachine';

import type { NonEmptyArray, ValueOf } from './type.utils';
import { safeGeneratePath } from './urlUtils';

/**
 *  Checks if the modifier exists in the searchOptions
 *
 *  @param {!Object[]} searchOptions an array of search options
 *  @param {!string} modifier
 *  @returns {boolean}
 */
export function hasSearchModifier(searchOptions, modifier) {
    return !!searchOptions.find(
        (option) => option.type === 'categoryOption' && option.value === modifier
    );
}

export function getViewStateFromSearch(
    search: Record<string, string | boolean>,
    key: string
): boolean {
    return !!(
        key &&
        search &&
        Object.keys(search).find((searchItem) => searchItem === key) && // key has to be present in current search criteria
        search[key] !== false &&
        search[key] !== 'false'
    ); // and the value of the search for that key cannot be false or the string "false", see https://stack-rox.atlassian.net/browse/ROX-4278
}

export function convertToRestSearch(workflowSearch: SearchFilter): RestSearchOption[] {
    const emptyArray: RestSearchOption[] = [];
    if (!workflowSearch) {
        return emptyArray;
    }

    const restSearch = Object.keys(workflowSearch).reduce((acc, key) => {
        const keyWithColon = `${key}:`;
        const value = workflowSearch[key];

        const searchOption: RestSearchOption = {
            label: keyWithColon,
            value: keyWithColon,
            type: 'categoryOption',
        };
        const searchValue = { label: value, value: value || '' };

        return searchValue.value ? acc.concat(searchOption, searchValue) : acc;
    }, emptyArray);

    return restSearch;
}

export function convertSortToGraphQLFormat({
    field,
    reversed,
}: ApiSortOptionSingle): GraphQLSortOption {
    return {
        id: field,
        desc: reversed,
    };
}

export function convertSortToRestFormat(
    graphqlSort: NonEmptyArray<GraphQLSortOption>
): Pick<ApiSortOptionSingle, 'field' | 'reversed'> {
    return {
        field: graphqlSort[0].id,
        reversed: graphqlSort[0].desc,
    };
}

/**
 * Determines whether or not a SearchFilter contains a valid value for
 * all keys. A valid value is either a non-empty string or non-empty array.
 */
export function isCompleteSearchFilter(searchFilter: SearchFilter) {
    return Object.values(searchFilter).every(
        (o) => Boolean(o) && (!Array.isArray(o) || o.length > 0)
    );
}

/**
 * Type Guard to determine if a 2-tuple SearchFilter entry contains a non-empty value
 */
function isNonEmptySearchEntry<Key>(
    entry: [Key, string | string[] | undefined]
): entry is [Key, string | string[]] {
    return typeof entry[1] !== 'undefined' && entry[1].length !== 0;
}

/*
 * Return request query string for search filter. Omit filter criterion:
 * If option does not have value.
 */
export function getRequestQueryStringForSearchFilter(searchFilter: SearchFilter): string {
    return Object.entries(searchFilter)
        .filter(isNonEmptySearchEntry)
        .map(([key, value]) => `${key}:${Array.isArray(value) ? value.join(',') : value}`)
        .join('+');
}

/**
 * Convert search filter string to SearchFilter object.
 *
 * @param searchString - Search filter format (e.g., "Cluster:production+Namespace:default")
 * @returns SearchFilter object with parsed key-value pairs (e.g., { Cluster: 'production', Namespace: 'default' })
 */
export function getSearchFilterFromSearchString(searchString: string): SearchFilter {
    const searchFilter: SearchFilter = {};

    if (!searchString || searchString === '') {
        return searchFilter;
    }

    // Split on '+' to get individual filter criteria
    const filterPairs = searchString.split('+');

    filterPairs.forEach((pair) => {
        const colonIndex = pair.indexOf(':');
        if (colonIndex > 0 && colonIndex < pair.length - 1) {
            const key = pair.substring(0, colonIndex).trim();
            const value = pair.substring(colonIndex + 1).trim();

            if (key && value) {
                // Split comma-separated values
                const values = value.split(',');

                // Store as array if multiple values, string if single value
                searchFilter[key] = values.length > 1 ? values : value;
            }
        }
    });

    return removeRegexSearchModifiers(searchFilter);
}

export function getUrlQueryStringForSearchFilter(
    searchFilter: SearchFilter,
    searchPrefix = 's'
): string {
    return qs.stringify(
        { [searchPrefix]: searchFilter },
        {
            arrayFormat: 'repeat',
            encodeValuesOnly: true,
        }
    );
}

/**
 * Helper function to determine if any search has been applied.
 *
 * @param searchFilter The `SearchFilter` value to check.
 *
 * @returns boolean, true if there are any search params
 */
export function getHasSearchApplied(searchFilter: SearchFilter): boolean {
    return Boolean(Object.keys(searchFilter).length);
}

/**
 * Helper function to flatten the value from a `SearchFilter` into a single Array.
 * Array state values stored in the URL are coerced into a singular `string` if they contain
 * one item, or are `undefined` if the key is not part of the `SearchFilter`.
 *
 * @param value The `SearchFilter` value to flatten.
 * @param fallback Fallback value to use if `value` is undefined. Typically this will be an empty array.
 *
 * @returns A one-dimensional array of strings, or the `fallback` value if input is undefined
 */
export function flattenFilterValue<UndefinedFallback>(
    value: string | string[] | undefined,
    fallback: UndefinedFallback
): string[] | UndefinedFallback {
    if (typeof value === 'undefined') {
        return fallback;
    }
    if (Array.isArray(value)) {
        return value;
    }
    return [value];
}

/**
 * Function to convert the standard list API pagination and query parameters into a
 * URL query string.
 *
 * @param options.searchFilter The `SearchFilter` to apply to the list query
 * @param options.sortOption The field to sort results by and whether to sort ascending or descending
 * @param options.page The page offset to return, pages are 1-indexed
 * @param options.perPage The number of items per page
 */
export function getListQueryParams({
    searchFilter = {},
    sortOption,
    page,
    perPage,
}: SearchQueryOptions): string {
    const query = getRequestQueryStringForSearchFilter(searchFilter);
    return qs.stringify(
        {
            query,
            pagination: getPaginationParams({ page, perPage, sortOption }),
        },
        { allowDots: true }
    );
}

/**
 * Builds query parameters for API endpoints where RawQuery is nested within
 * the request message (e.g. `{ query: { query, pagination } }`), rather than
 * being the top-level request parameter.
 *
 * @param options - Search query options (page, perPage, sortOption, searchFilter)
 * @param paramName - The name of the nested parameter (defaults to 'query').
 *                    Use 'reportParamQuery' for report history endpoints.
 * @param additionalParams - Additional top-level parameters to include alongside the nested query
 *                          (e.g., { includeRelationships: true })
 */
export function buildNestedRawQueryParams(
    { page, perPage, sortOption, searchFilter = {} }: SearchQueryOptions,
    paramName = 'query',
    additionalParams: Record<string, unknown> = {}
): string {
    const query = getRequestQueryStringForSearchFilter(searchFilter);
    const pagination = getPaginationParams({ page, perPage, sortOption });
    const queryParameters = {
        [paramName]: {
            query,
            pagination,
        },
        ...additionalParams,
    };
    return qs.stringify(queryParameters, { arrayFormat: 'repeat', allowDots: true });
}

/**
 * Calculates the API pagination limit and offset parameters given the
 * current page and number of items per page
 */
export function getPaginationParams({
    page,
    perPage,
    sortOption,
}: {
    page: number;
    perPage: number;
    sortOption?: ApiSortOption;
}): Pagination {
    const safePage = Math.max(1, page); // Prevent negative page numbers, page numbers are 1-indexed
    const safePerPage = Math.max(0, perPage); // Prevent negative perPage values
    const paginationBase = {
        offset: (safePage - 1) * safePerPage,
        limit: safePerPage,
    };

    if (typeof sortOption === 'undefined') {
        return paginationBase;
    }

    // When using multiple sort options, the API expects an array of sort options and the
    // plural form of `sortOption` is used.
    if (Array.isArray(sortOption)) {
        return { ...paginationBase, sortOptions: sortOption };
    }

    return { ...paginationBase, sortOption };
}

/**
 * Coerces a search filter value obtained from the URL into an array of strings.
 *
 * Array values will be returned unchanged.
 * String values will return an array of length one.
 * undefined values will return an empty array.
 *
 * @param searchValue The value of a single key from a `SearchFilter`
 * @returns An array of strings
 */
export function searchValueAsArray(searchValue: ValueOf<SearchFilter>): string[] {
    if (!searchValue) {
        return [];
    }
    if (Array.isArray(searchValue)) {
        return searchValue;
    }
    return [searchValue];
}

/**
 * Adds the StackRox bespoke flag for regex match, plus start-of-line and end-of-line character
 *
 * Non-string values will be returned unchanged.
 * String values will return as "r/^<original>$".
 *
 * @param {string} item
 * @returns {string}
 */
export function convertToExactMatch(item): unknown {
    if (typeof item !== 'string') {
        return item;
    }
    return convertSearchValueToExactMatch(item);
}

export function convertSearchValueToExactMatch(value: string) {
    return `r/^${value}$`;
}

/**
 * Adds acs regex flag to values in the searchFilter object
 *
 * All values are prefixed by default
 * If keysToTransform is provided, only those keys will be modified
 *
 * @param {Object} searchFilter Original searchFilter object
 * @param {Array<string>} [keysToTransform] Optional – The keys in the searchFilter object to transform
 * @returns {Object} New SearchFilter object where values (determined by keysToTransform) are prefixed with 'r/'
 */
export function addRegexPrefixToFilters(
    searchFilter: SearchFilter,
    keysToTransform: string[] | null = null
) {
    const modifiedFilter: SearchFilter = {};

    Object.keys(searchFilter).forEach((key) => {
        const value = searchFilter[key];
        const shouldTransform = !keysToTransform || keysToTransform.includes(key);

        if (shouldTransform) {
            if (Array.isArray(value)) {
                modifiedFilter[key] = value.map((item) => applyRegexPrefix(item));
            } else if (value) {
                modifiedFilter[key] = applyRegexPrefix(value);
            }
        } else {
            modifiedFilter[key] = value;
        }
    });

    return modifiedFilter;
}

// Uses the generatePath function from react-router in addition to adding the query params
// TODO: Fallback needed?
export const generatePathWithQuery = (
    pathTemplate: string,
    pathParams: Partial<Record<string, unknown>>,
    options: {
        customParams?: string | URLSearchParams | string[][] | Record<string, string>;
        searchFilter?: SearchFilter;
    } = {}
): string => {
    const { customParams = {}, searchFilter = {} } = options;
    const path = safeGeneratePath(pathTemplate, pathParams, pathTemplate);
    const customParamsString = new URLSearchParams(customParams).toString();
    const searchFilterString = getUrlQueryStringForSearchFilter(searchFilter);
    const queryParams = [customParamsString, searchFilterString].filter(Boolean).join('&');

    return queryParams ? `${path}?${queryParams}` : path;
};

export function hasSearchKeyValue(search: string, key: string, value: string | null) {
    const urlSearchParams = new URLSearchParams(search);
    const encodedValue = encodeURIComponent(value ?? '');

    return urlSearchParams.get(key) === value || urlSearchParams.get(key) === encodedValue;
}

/**
 * Finds a value in an object by key case-insensitively.
 *
 * @param obj The object to search in
 * @param targetKey The key to search for (case-insensitive)
 * @returns The value associated with the key, or undefined if not found
 */
export function getValueByCaseInsensitiveKey<T extends Record<string, unknown>>(
    obj: T,
    targetKey: string
): T[keyof T] | undefined {
    const foundKey = Object.keys(obj).find(
        (key) => key.toLowerCase() === targetKey.toLowerCase()
    ) as keyof T | undefined;
    return foundKey ? obj[foundKey] : undefined;
}

/**
 * Deletes the keys from the `SearchFilter` regardless of case. The backend search
 * API is case-insensitive, so we need to ensure that any keys we delete are also
 * deleted regardless of case.
 *
 * @param searchFilter The `SearchFilter` to delete the keys from
 * @param keysToDelete The keys to delete from the `SearchFilter`
 * @returns A new `SearchFilter` with the keys deleted
 */
export function deleteKeysCaseInsensitive(searchFilter: SearchFilter, keysToDelete: string[]) {
    const keysCaseInsensitive = keysToDelete.map((key) => key.toLowerCase());
    const nextFilter = structuredClone(searchFilter);
    Object.keys(nextFilter).forEach((key) => {
        if (keysCaseInsensitive.includes(key.toLowerCase())) {
            delete nextFilter[key];
        }
    });
    return nextFilter;
}

/*
 Search terms that will default to regex search.

 We only convert to regex search if the search field is of type 'text' or 'autocomplete'
*/
const regexSearchOptions = [
    nodeAttributes,
    imageAttributes,
    imageCVEAttributes,
    imageComponentAttributes,
    deploymentAttributes,
    // Deployment fields excluded from the aggregate but still regex-eligible.
    deploymentTypeAttribute,
    deploymentServiceAccountAttribute,
    deploymentSecretAttribute,
    namespaceAttributes,
    clusterIdAttribute,
    clusterKubernetesVersionAttribute,
    clusterLabelAttribute,
    clusterNameAttribute,
    clusterPlatformTypeAttribute,
    clusterTypeAttribute,
    policyAttributes,
    profileName,
    virtualMachineAttributes,
]
    .flat()
    .filter(({ inputType }) => inputType === 'text' || inputType === 'autocomplete')
    .map(({ searchTerm }) => searchTerm);

/*
 Search terms that use the key=value label format and need special handling
 in both regex and exact-match search modes.
*/
const keyValueSearchOptions: Set<string> = new Set(
    [
        'Cluster Label',
        'Deployment Annotation',
        'Deployment Label',
        'Image Label',
        'Namespace Annotation',
        'Namespace Label',
        'Node Annotation',
        'Node Label',
        'Pod Label',
        'Role Annotation',
        'Role Binding Annotation',
        'Role Binding Label',
        'Role Label',
    ].map((label) => label.toLowerCase())
);

export function isKeyValueSearchTerm(searchTerm: string): boolean {
    return keyValueSearchOptions.has(searchTerm.toLowerCase());
}

/*
 Numeric fields: the search API rejects string modifiers (regex "r/", exact-match quotes) on them,
 so autocomplete must send their values unmodified. Add numeric fields here as they are surfaced.
*/
const numericSearchOptions: Set<string> = new Set(['Port'].map((label) => label.toLowerCase()));

export function isNumericSearchTerm(searchTerm: string): boolean {
    return numericSearchOptions.has(searchTerm.toLowerCase());
}

export function isQuotedString(value: string): boolean {
    return value.startsWith('"') && value.endsWith('"') && value.length >= 2;
}

/**
 * Wraps a string in double quotes to indicate exact-match search values.
 */
export function wrapInQuotes(value: string): string {
    return `"${value}"`;
}

/**
 * Formats a label value by splitting on the first '=' and applying a formatter
 * to each half. If no '=' is present, the value is used for both sides with
 * a `r/.*` regex wildcard on the opposite side.
 *
 * Used for both exact-match (formatter = wrapInQuotes) and regex (formatter = r/ prefix)
 * label formatting.
 */
export function formatKeyValue(value: string, formatPart: (part: string) => string): string[] {
    const eqIndex = value.indexOf('=');
    if (eqIndex !== -1) {
        const key = value.slice(0, eqIndex);
        const val = value.slice(eqIndex + 1);
        const formattedKey = key ? formatPart(key) : 'r/.*';
        const formattedVal = val ? formatPart(val) : 'r/.*';
        return [`${formattedKey}=${formattedVal}`];
    }
    // No '=' present — emit two entries to match the value against either the
    // label key or the label value (OR semantics via comma-joined values).
    // The wildcard 'r/.*' always uses regex so it matches anything regardless of
    // whether the user's value is exact-match or regex.
    return [`${formatPart(value)}=r/.*`, `r/.*=${formatPart(value)}`];
}

/**
 * Adds the regex search modifier to the search filter for any search options that support it.
 * Skips regex wrapping for values that are already quoted (exact-match strings).
 *
 * Label search terms (e.g. "Deployment Label") receive special formatting because the
 * search API treats labels as key=value pairs:
 *   - With "=": app=reporting -> r/app=r/reporting (regex), "app"="reporting" (exact)
 *   - Without "=": visa -> [r/visa=r/.*, r/.*=r/visa] (matches key OR value)
 */
export function applyRegexSearchModifiers(searchFilter: SearchFilter): SearchFilter {
    const regexSearchFilter = cloneDeep(searchFilter);

    Object.entries(regexSearchFilter).forEach(([key, value]) => {
        if (regexSearchOptions.some((option) => option.toLowerCase() === key.toLowerCase())) {
            const isLabel = isKeyValueSearchTerm(key);
            regexSearchFilter[key] = searchValueAsArray(value).flatMap((val) => {
                if (isLabel) {
                    const rawValue = isQuotedString(val) ? val.slice(1, -1) : val;
                    const formatPart = isQuotedString(val) ? wrapInQuotes : (v: string) => `r/${v}`;
                    return formatKeyValue(rawValue, formatPart);
                }
                return applyRegexPrefix(val);
            });
        }
    });

    return regexSearchFilter;
}

function applyRegexPrefix(val: string): string {
    if (isQuotedString(val)) {
        return val;
    }
    return `r/${val}`;
}

function stripRegexPrefix(val: string): string {
    if (isQuotedString(val)) {
        return val;
    }
    return val.startsWith('r/') ? val.slice(2) : val;
}

// Strips formatting applied by formatPart in formatKeyValue: r/X→X, "X"→X, r/.*→''
function unwrapLabelPart(part: string): string {
    if (part === 'r/.*') {
        return '';
    }
    return isQuotedString(part) ? part.slice(1, -1) : stripRegexPrefix(part);
}

// Inverts formatKeyValue: re-merges split label key=value pairs.
// formatKeyValue produces X=r/.* + r/.*=X pairs for values without '=';
// this collapses them back and unwraps the regex/exact formatting from each part.
function reverseLabelValues(values: string[]): string[] {
    const valueSet = new Set(values);

    return values.flatMap((val) => {
        const eqIdx = val.indexOf('=');
        if (eqIdx === -1) {
            return [stripRegexPrefix(val)];
        }

        const keyPart = val.slice(0, eqIdx);
        const valPart = val.slice(eqIdx + 1);

        // Drop complement (r/.*=X) when its primary (X=r/.*) exists
        if (keyPart === 'r/.*' && valPart !== 'r/.*' && valueSet.has(`${valPart}=r/.*`)) {
            return [];
        }

        // Collapse no-= pair primary (X=r/.*) back to just X
        if (valPart === 'r/.*' && valueSet.has(`r/.*=${keyPart}`)) {
            return [isQuotedString(keyPart) ? keyPart : stripRegexPrefix(keyPart)];
        }

        // Unwrap key=value: strip r/ or quotes from each side, rejoin
        const isExact = isQuotedString(keyPart) || isQuotedString(valPart);
        const joined = `${unwrapLabelPart(keyPart)}=${unwrapLabelPart(valPart)}`;
        return [isExact ? wrapInQuotes(joined) : joined];
    });
}

/**
 * Reverses `applyRegexSearchModifiers`: strips `r/` prefixes and re-merges
 * split label key=value pairs back into the SearchFilter format used by the UI.
 */
export function removeRegexSearchModifiers(searchFilter: SearchFilter): SearchFilter {
    const cleanSearchFilter = cloneDeep(searchFilter);

    Object.entries(cleanSearchFilter).forEach(([key, value]) => {
        if (regexSearchOptions.some((option) => option.toLowerCase() === key.toLowerCase())) {
            const values = searchValueAsArray(value);
            cleanSearchFilter[key] = isKeyValueSearchTerm(key)
                ? reverseLabelValues(values)
                : values.map(stripRegexPrefix);
        }
    });

    return cleanSearchFilter;
}
