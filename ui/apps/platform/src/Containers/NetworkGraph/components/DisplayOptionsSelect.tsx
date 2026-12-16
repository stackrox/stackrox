import { Flex, FlexItem, SelectGroup, SelectOption } from '@patternfly/react-core';
import { PficonNetworkRangeIcon } from '@patternfly/react-icons';

import CheckboxSelect from 'Components/PatternFly/CheckboxSelect';

import NoPolicyRules from 'images/network-graph/no-policy-rules.svg?react';
import PortLabel from 'images/network-graph/tcp-icon.svg?react';
import RelatedEntity from 'images/network-graph/related-entity.svg?react';
import FilteredEntity from 'images/network-graph/filtered-entity.svg?react';

import { CidrBlockIcon, DeploymentIcon, NamespaceIcon } from '../common/NetworkGraphIcons';

export type DisplayOption =
    'policyStatusBadge' | 'externalBadge' | 'edgeLabel' | 'selectionIndicator' | 'objectTypeLabel';

type DisplayOptionsSelectProps = {
    selectedOptions: DisplayOption[];
    setSelectedOptions: (options: DisplayOption[]) => void;
    isDisabled: boolean;
};

function DisplayOptionsSelect({
    selectedOptions,
    setSelectedOptions,
    isDisabled,
}: DisplayOptionsSelectProps) {
    function handleChange(selections: string[]) {
        setSelectedOptions(selections as DisplayOption[]);
    }

    return (
        <CheckboxSelect
            id="display-options-dropdown"
            selections={selectedOptions}
            onChange={handleChange}
            ariaLabel="Select display options"
            placeholderText="Display options"
            isDisabled={isDisabled}
            // Keeps the dropdown menu in the DOM tree to prevent it from closing on checkbox click
            popperProps={{ appendTo: 'inline' }}
        >
            <SelectGroup label="Deployment visuals" key="deployment">
                <SelectOption key={0} value="policyStatusBadge">
                    <Flex direction={{ default: 'row' }} spaceItems={{ default: 'spaceItemsXs' }}>
                        <FlexItem>Network policy status badge</FlexItem>
                        <NoPolicyRules width="22px" height="22px" />
                    </Flex>
                </SelectOption>
                <SelectOption key={1} value="externalBadge">
                    <Flex direction={{ default: 'row' }} spaceItems={{ default: 'spaceItemsXs' }}>
                        <FlexItem>Active external traffic badge</FlexItem>
                        <PficonNetworkRangeIcon />
                    </Flex>
                </SelectOption>
            </SelectGroup>
            <SelectGroup label="Edge visuals" key="edge">
                <SelectOption key={2} value="edgeLabel">
                    <Flex direction={{ default: 'row' }} spaceItems={{ default: 'spaceItemsSm' }}>
                        <FlexItem>Port and protocol label</FlexItem>
                        <PortLabel width="22px" height="22px" />
                    </Flex>
                </SelectOption>
            </SelectGroup>
            <SelectGroup label="Selection indicators" key="selection-indicator">
                <SelectOption key={3} value="selectionIndicator">
                    <Flex direction={{ default: 'row' }} spaceItems={{ default: 'spaceItemsXs' }}>
                        <FlexItem>Filtered and related entities</FlexItem>
                        <FilteredEntity width="24px" height="24px" />
                        <RelatedEntity width="18px" height="18px" />
                    </Flex>
                </SelectOption>
            </SelectGroup>
            <SelectGroup label="Object type labels" key="object-type-labels">
                <SelectOption key={4} value="objectTypeLabel">
                    <Flex direction={{ default: 'row' }} spaceItems={{ default: 'spaceItemsSm' }}>
                        <FlexItem>Labels</FlexItem>
                        <NamespaceIcon screenReaderText="namespace" />
                        <DeploymentIcon screenReaderText="deployment" />
                        <CidrBlockIcon screenReaderText="cidr block" />
                    </Flex>
                </SelectOption>
            </SelectGroup>
        </CheckboxSelect>
    );
}

export default DisplayOptionsSelect;
