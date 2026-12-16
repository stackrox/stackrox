import { useMemo, useRef, useState } from 'react';
import type { FormEvent, KeyboardEvent, MouseEvent as ReactMouseEvent, Ref } from 'react';
import {
    Button,
    Flex,
    MenuToggle,
    Select,
    SelectList,
    SelectOption,
    Skeleton,
    TextInputGroup,
    TextInputGroupMain,
    TextInputGroupUtilities,
    debounce,
} from '@patternfly/react-core';
import type { MenuToggleElement, SelectOptionProps } from '@patternfly/react-core';
import { SearchIcon, TimesIcon } from '@patternfly/react-icons';
import { useQuery } from '@apollo/client';
import SEARCH_AUTOCOMPLETE_QUERY from 'queries/searchAutocomplete';
import type { SearchAutocompleteQueryResponse } from 'queries/searchAutocomplete';
import {
    formatKeyValue,
    getRequestQueryStringForSearchFilter,
    isKeyValueSearchTerm,
    isNumericSearchTerm,
    wrapInQuotes,
} from 'utils/searchUtils';
import type { SearchFilter } from 'types/search';
import { ensureString } from 'utils/ensure';

type AutocompleteSelectProps = {
    searchCategory: string;
    searchTerm: string;
    value: string;
    onChange: (value: string) => void;
    onSearch: (value: string) => void;
    textLabel: string;
    searchFilter: SearchFilter;
    additionalContextFilter?: SearchFilter;
    isDisabled?: boolean;
};

function getSelectOptions(
    data: SearchAutocompleteQueryResponse | undefined,
    isLoading: boolean,
    filterValue: string
): SelectOptionProps[] {
    if (isLoading) {
        return [
            {
                isDisabled: true,
                value: 'autocomplete-options-loading',
                children: (
                    <Flex
                        direction={{ default: 'column' }}
                        spaceItems={{ default: 'spaceItemsMd' }}
                    >
                        <Skeleton screenreaderText="Loading suggested options" width="100%" />
                    </Flex>
                ),
            },
        ];
    }

    if (data && data.searchAutocomplete && data.searchAutocomplete.length !== 0) {
        const options: SelectOptionProps[] = data.searchAutocomplete.map((optionValue) => {
            return {
                value: optionValue,
                children: optionValue,
            };
        });
        return options;
    }

    if (filterValue === '') {
        return [
            {
                isDisabled: true,
                value: filterValue,
                children: 'No options',
            },
        ];
    }

    return [
        {
            value: filterValue,
            children: `Add "${filterValue}"`,
        },
    ];
}

function AutocompleteSelect({
    searchCategory,
    searchTerm,
    value,
    onChange,
    onSearch,
    textLabel,
    searchFilter,
    additionalContextFilter,
    isDisabled = false,
}: AutocompleteSelectProps) {
    const [isOpen, setIsOpen] = useState(false);
    const [filterValue, setFilterValue] = useState('');
    const [isTyping, setIsTyping] = useState(false);
    const [focusedItemIndex, setFocusedItemIndex] = useState<number | null>(null);
    const [activeItem, setActiveItem] = useState<string | null>(null);
    const textInputRef = useRef<HTMLInputElement>();

    const setFilterValueDebounced = useMemo(
        () =>
            debounce((newValue: string) => {
                setFilterValue(newValue);
                setActiveItem(null);
                setFocusedItemIndex(null);
                setIsTyping(false);
            }, 500),
        []
    );

    let autocompleteFilterValue = filterValue ? `r/${filterValue}` : '';
    if (filterValue && isKeyValueSearchTerm(searchTerm)) {
        autocompleteFilterValue = formatKeyValue(filterValue, (v) => `r/${v}`).join(',');
    } else if (filterValue && isNumericSearchTerm(searchTerm)) {
        // Numeric fields reject the r/ (Regex) modifier; send the typed value as-is.
        autocompleteFilterValue = filterValue;
    }
    const autocompleteSearchString = `${searchTerm}:${autocompleteFilterValue}`;

    const searchContext = {
        ...searchFilter,
        ...additionalContextFilter,
    };
    const filteredSearchContext = Object.keys(searchContext).reduce((acc, key) => {
        // Autocomplete requests for some filters never return results if there is a 'Fixable' search filter
        // included in the query.
        // We also need to exclude the current search term from the autocomplete query otherwise following
        // autocomplete requests will return only the current search term as a suggestion.
        // Cluster search binds Image CVE Count and Severity to the wrong tables, so the name list is empty.
        // The namespace filter drops those same terms and keeps Platform Component, which selects entities
        // that contain a user-workload deployment.
        const omitFromClusterSuggestions =
            searchCategory === 'CLUSTERS' && (key === 'Image CVE Count' || key === 'Severity');
        if (
            key !== 'Fixable' &&
            key.toLowerCase() !== searchTerm.toLowerCase() &&
            !omitFromClusterSuggestions
        ) {
            acc[key] = searchContext[key];
        }
        return acc;
    }, {});
    const autocompleteContextString = getRequestQueryStringForSearchFilter(filteredSearchContext);

    const autocompleteQuery =
        autocompleteContextString !== ''
            ? [autocompleteContextString, autocompleteSearchString].join('+')
            : autocompleteSearchString;

    const { data: rawData, loading: isLoading } = useQuery<SearchAutocompleteQueryResponse>(
        SEARCH_AUTOCOMPLETE_QUERY,
        {
            variables: {
                query: autocompleteQuery,
                categories: searchCategory,
            },
        }
    );
    // Filter out empty strings
    const data: SearchAutocompleteQueryResponse = {
        searchAutocomplete: rawData?.searchAutocomplete?.filter((item) => item !== '').sort() ?? [],
    };

    const selectOptions: SelectOptionProps[] = getSelectOptions(
        data,
        isLoading || isTyping,
        filterValue
    );

    const onToggleClick = () => {
        setIsOpen((prev) => !prev);
    };

    // Wraps the value in quotes if it's an actual autocomplete suggestion from the backend,
    // otherwise returns it unchanged. This provides exact-match search for suggestions
    // and regex search for manual/fallback entries. Numeric fields are excluded (they reject the
    // exact-match quote modifier).
    const applySelectedText = (rawValue: string | number) => {
        const value = ensureString(rawValue);
        const isAutocompleteSuggestion = data.searchAutocomplete.includes(value);
        const useExactMatch = isAutocompleteSuggestion && !isNumericSearchTerm(searchTerm);
        const valueToApply = useExactMatch ? wrapInQuotes(value) : value;
        onChange(valueToApply);
        onSearch(valueToApply);
        setFilterValue('');
    };

    const onSelect = (
        _event: ReactMouseEvent<Element, MouseEvent> | undefined,
        value: string | number | undefined
    ) => {
        if (value) {
            applySelectedText(value);
        }
        setIsOpen(false);
        setFocusedItemIndex(null);
        setActiveItem(null);
    };

    const onTextInputChange = (_event: FormEvent<HTMLInputElement>, value: string) => {
        onChange(value);
        if (!isOpen) {
            setIsOpen(true);
        } else if (isOpen && value === '') {
            setIsOpen(false);
        }
        setFilterValueDebounced(value);
        setIsTyping(true);
    };

    const handleMenuArrowKeys = (key: 'ArrowUp' | 'ArrowDown') => {
        let indexToFocus;

        if (isOpen) {
            if (key === 'ArrowUp') {
                // When no index is set or at the first index, focus to the last, otherwise decrement focus index
                if (focusedItemIndex === null || focusedItemIndex === 0) {
                    indexToFocus = selectOptions.length - 1;
                } else {
                    indexToFocus = focusedItemIndex - 1;
                }
            }

            if (key === 'ArrowDown') {
                // When no index is set or at the last index, focus to the first, otherwise increment focus index
                if (focusedItemIndex === null || focusedItemIndex === selectOptions.length - 1) {
                    indexToFocus = 0;
                } else {
                    indexToFocus = focusedItemIndex + 1;
                }
            }

            setFocusedItemIndex(indexToFocus);
            const focusedItem = selectOptions.filter((option) => !option.isDisabled)[indexToFocus];
            setActiveItem(`select-typeahead-${focusedItem?.value?.replace(' ', '-space-')}`);
        }
    };

    const onInputKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
        const enabledMenuItems = selectOptions.filter((option) => !option.isDisabled);
        const focusedItem = focusedItemIndex !== null ? enabledMenuItems[focusedItemIndex] : null;

        switch (event.key) {
            case 'Enter':
                if (isOpen && focusedItem) {
                    applySelectedText(focusedItem.value);
                } else if (value) {
                    // Manual text entry - apply without quotes for regex search
                    onSearch(value);
                    onChange('');
                    setFilterValue('');
                }

                setIsOpen(false);
                setFocusedItemIndex(null);
                setActiveItem(null);

                break;
            case 'Tab':
            case 'Escape':
                setIsOpen(false);
                setActiveItem(null);
                break;
            case 'ArrowUp':
            case 'ArrowDown':
                event.preventDefault();
                handleMenuArrowKeys(event.key);
                break;
            default:
        }
    };

    const toggle = (toggleRef: Ref<MenuToggleElement>) => (
        <MenuToggle
            ref={toggleRef}
            variant="typeahead"
            onClick={onToggleClick}
            isExpanded={isOpen}
            isDisabled={isDisabled}
            isFullWidth
            aria-labelledby="Filter results menu toggle"
        >
            <TextInputGroup isPlain>
                <TextInputGroupMain
                    value={value}
                    onClick={onToggleClick}
                    onChange={onTextInputChange}
                    onKeyDown={onInputKeyDown}
                    autoComplete="off"
                    innerRef={textInputRef}
                    placeholder={textLabel}
                    {...(activeItem && { 'aria-activedescendant': activeItem })}
                    role="combobox"
                    isExpanded={isOpen}
                    aria-controls="select-typeahead-listbox"
                    aria-label={textLabel}
                    icon={<SearchIcon />}
                />
                <TextInputGroupUtilities>
                    {!!value && (
                        <Button
                            icon={<TimesIcon aria-hidden />}
                            variant="plain"
                            onClick={() => {
                                onChange('');
                                setFilterValue('');
                                textInputRef?.current?.focus();
                            }}
                            aria-label="Clear input value"
                            isDisabled={isDisabled}
                        />
                    )}
                </TextInputGroupUtilities>
            </TextInputGroup>
        </MenuToggle>
    );

    return (
        <Select
            isOpen={isOpen && !isDisabled}
            selected={value}
            onSelect={onSelect}
            onOpenChange={() => {
                setIsOpen(false);
            }}
            toggle={toggle}
        >
            <SelectList id="select-typeahead-listbox" aria-label="Filter results select menu">
                {selectOptions.map((option, index) => (
                    <SelectOption
                        key={option.value || option.children}
                        isFocused={focusedItemIndex === index}
                        isSelected={false}
                        className={option.className}
                        onClick={() => {
                            applySelectedText(option.value);
                        }}
                        id={`select-typeahead-${option?.value?.replace(' ', '-space-')}`}
                        {...option}
                        ref={null}
                    />
                ))}
            </SelectList>
        </Select>
    );
}

export default AutocompleteSelect;
