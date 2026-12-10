import { useState } from 'react';
import {
    Button,
    Checkbox,
    Flex,
    FlexItem,
    Form,
    FormGroup,
    Modal,
    ModalBody,
    ModalFooter,
    ModalHeader,
} from '@patternfly/react-core';
import { GlobeIcon } from '@patternfly/react-icons';
import cloneDeep from 'lodash/cloneDeep';
import { FormikProvider, useFormik } from 'formik';

import useAnalytics, { WORKLOAD_CVE_DEFAULT_FILTERS_CHANGED } from 'hooks/useAnalytics';
import type { DefaultFilters, FixableStatus, VulnerabilitySeverityLabel } from '../../types';

function analyticsTrackDefaultFilters(
    analyticsTrack: ReturnType<typeof useAnalytics>['analyticsTrack'],
    filters: DefaultFilters
) {
    analyticsTrack({
        event: WORKLOAD_CVE_DEFAULT_FILTERS_CHANGED,
        properties: {
            SEVERITY_CRITICAL: filters.Severity.includes('Critical') ? 1 : 0,
            SEVERITY_IMPORTANT: filters.Severity.includes('Important') ? 1 : 0,
            SEVERITY_MODERATE: filters.Severity.includes('Moderate') ? 1 : 0,
            SEVERITY_LOW: filters.Severity.includes('Low') ? 1 : 0,
            SEVERITY_UNKNOWN: filters.Severity.includes('Unknown') ? 1 : 0,
            CVE_STATUS_FIXABLE: filters.Fixable.includes('Fixable') ? 1 : 0,
            CVE_STATUS_NOT_FIXABLE: filters.Fixable.includes('Not fixable') ? 1 : 0,
        },
    });
}

const ariaLabelledBy = 'default-filters-title';

type DefaultFilterModalProps = {
    defaultFilters: DefaultFilters;
    setLocalStorage: (values: DefaultFilters) => void;
};

function DefaultFilterModal({ defaultFilters, setLocalStorage }: DefaultFilterModalProps) {
    const { analyticsTrack } = useAnalytics();
    const [isOpen, setIsOpen] = useState(false);
    const totalFilters = defaultFilters.Severity.length + defaultFilters.Fixable.length;

    const formik = useFormik({
        initialValues: cloneDeep(defaultFilters),
        onSubmit: (values: DefaultFilters) => {
            setLocalStorage(values);
            setIsOpen(false);
            analyticsTrackDefaultFilters(analyticsTrack, values);
        },
    });

    const { submitForm, values, setFieldValue, setValues } = formik;
    const severityValues = values.Severity;
    const fixableValues = values.Fixable;

    function handleModalToggle() {
        if (isOpen) {
            setValues(defaultFilters).catch(() => {});
        }
        setIsOpen((prev) => !prev);
    }

    function handleSeverityChange(severity: VulnerabilitySeverityLabel, isChecked: boolean) {
        let newSeverityValues = [...severityValues];
        if (isChecked) {
            newSeverityValues.push(severity);
        } else {
            newSeverityValues = newSeverityValues.filter((val) => val !== severity);
        }
        setFieldValue('Severity', newSeverityValues).catch(() => {});
    }

    function handleFixableChange(fixable: FixableStatus, isChecked: boolean) {
        let newFixableValues = [...fixableValues];
        if (isChecked) {
            newFixableValues.push(fixable);
        } else {
            newFixableValues = newFixableValues.filter((val) => val !== fixable);
        }
        setFieldValue('Fixable', newFixableValues).catch(() => {});
    }

    return (
        <>
            <Button
                variant="secondary"
                icon={<GlobeIcon />}
                iconPosition="start"
                onClick={handleModalToggle}
                countOptions={{
                    isRead: true,
                    count: totalFilters,
                    className: 'custom-badge-unread',
                }}
            >
                Default filters
            </Button>
            <Modal
                isOpen={isOpen}
                onClose={handleModalToggle}
                variant="medium"
                aria-labelledby={ariaLabelledBy}
            >
                <ModalHeader title="Default filters" labelId={ariaLabelledBy} />
                <ModalBody>
                    <Flex
                        direction={{ default: 'column' }}
                        spaceItems={{ default: 'spaceItemsMd' }}
                    >
                        <FlexItem>
                            Select default vulnerability filters to be applied across all views.
                        </FlexItem>
                        <FormikProvider value={formik}>
                            <Form id="default-filter-modal-form">
                                <FormGroup label="CVE severity" isInline>
                                    <Checkbox
                                        label="Critical"
                                        id="critical-severity"
                                        isChecked={severityValues.includes('Critical')}
                                        onChange={(_event, isChecked) => {
                                            handleSeverityChange('Critical', isChecked);
                                        }}
                                    />
                                    <Checkbox
                                        label="Important"
                                        id="important-severity"
                                        isChecked={severityValues.includes('Important')}
                                        onChange={(_event, isChecked) => {
                                            handleSeverityChange('Important', isChecked);
                                        }}
                                    />
                                    <Checkbox
                                        label="Moderate"
                                        id="moderate-severity"
                                        isChecked={severityValues.includes('Moderate')}
                                        onChange={(_event, isChecked) => {
                                            handleSeverityChange('Moderate', isChecked);
                                        }}
                                    />
                                    <Checkbox
                                        label="Low"
                                        id="low-severity"
                                        isChecked={severityValues.includes('Low')}
                                        onChange={(_event, isChecked) => {
                                            handleSeverityChange('Low', isChecked);
                                        }}
                                    />
                                    <Checkbox
                                        label="Unknown"
                                        id="unknown-severity"
                                        isChecked={severityValues.includes('Unknown')}
                                        onChange={(_event, isChecked) => {
                                            handleSeverityChange('Unknown', isChecked);
                                        }}
                                    />
                                </FormGroup>
                                <FormGroup label="CVE status" isInline>
                                    <Checkbox
                                        label="Fixable"
                                        id="fixable-status"
                                        isChecked={fixableValues.includes('Fixable')}
                                        onChange={(_event, isChecked) => {
                                            handleFixableChange('Fixable', isChecked);
                                        }}
                                    />
                                    <Checkbox
                                        label="Not fixable"
                                        id="not-fixable-status"
                                        isChecked={fixableValues.includes('Not fixable')}
                                        onChange={(_event, isChecked) => {
                                            handleFixableChange('Not fixable', isChecked);
                                        }}
                                    />
                                </FormGroup>
                            </Form>
                        </FormikProvider>
                    </Flex>
                </ModalBody>
                <ModalFooter>
                    <Button key="apply" variant="primary" onClick={submitForm}>
                        Apply filters
                    </Button>
                    <Button key="cancel" variant="link" onClick={handleModalToggle}>
                        Cancel
                    </Button>
                </ModalFooter>
            </Modal>
        </>
    );
}

export default DefaultFilterModal;
