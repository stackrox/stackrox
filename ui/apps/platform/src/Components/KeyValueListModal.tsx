import { useState } from 'react';
import {
    Bullseye,
    Button,
    Flex,
    FlexItem,
    List,
    ListItem,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
    SearchInput,
    pluralize,
} from '@patternfly/react-core';

import useModal from 'hooks/useModal';

const ariaLabelledBy = 'KeyValueListModal';

type KeyValue = {
    key: string;
    value: string;
};

export type KeyValueListModalProps = {
    type: string;
    keyValues: KeyValue[];
};

function filterKeyValuesBySearchValue(keyValues: KeyValue[], searchValue: string) {
    // early return of key value if the search value is empty
    const filteredKeyValues = !searchValue.trim()
        ? keyValues
        : keyValues.filter((keyValue) => {
              // enabling case-insensitive search
              return (
                  keyValue.key.toLowerCase().includes(searchValue.toLowerCase()) ||
                  keyValue.value.toLowerCase().includes(searchValue.toLowerCase())
              );
          });
    return filteredKeyValues;
}

function KeyValueListModal({ type, keyValues }: KeyValueListModalProps) {
    const { isModalOpen, openModal, closeModal } = useModal();
    const [searchValue, setSearchValue] = useState('');

    const onChange = (value: string) => {
        setSearchValue(value);
    };

    const text = pluralize(keyValues.length, type);

    const filteredKeyValues = filterKeyValuesBySearchValue(keyValues, searchValue);

    return (
        <>
            <Button variant="link" isInline onClick={openModal} isDisabled={keyValues.length === 0}>
                {text}
            </Button>
            <Modal
                variant="medium"
                isOpen={isModalOpen}
                onClose={closeModal}
                aria-labelledby={ariaLabelledBy}
            >
                <ModalHeader title={text} labelId={ariaLabelledBy} />
                <ModalBody>
                    <Flex
                        direction={{ default: 'column' }}
                        spaceItems={{ default: 'spaceItemsSm' }}
                    >
                        <FlexItem>
                            <SearchInput
                                aria-label="Key value list search input"
                                placeholder={`Search by ${type}`}
                                value={searchValue}
                                onChange={(_event, value) => onChange(value)}
                                onClear={() => onChange('')}
                            />
                        </FlexItem>
                        <FlexItem flex={{ default: 'flex_1' }}>
                            {filteredKeyValues.length === 0 && <Bullseye>No results</Bullseye>}
                            {filteredKeyValues.length !== 0 && (
                                <List component="ol" className="pf-m-scrollable">
                                    {filteredKeyValues.map(({ key, value }) => {
                                        const labelText = `${key}: ${value}`;
                                        return <ListItem key={labelText}>{labelText}</ListItem>;
                                    })}
                                </List>
                            )}
                        </FlexItem>
                    </Flex>
                </ModalBody>
                <ModalFooter>
                    <Button key="cancel" variant="primary" onClick={closeModal}>
                        Close
                    </Button>
                </ModalFooter>
            </Modal>
        </>
    );
}

export default KeyValueListModal;
