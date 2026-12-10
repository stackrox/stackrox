import { useContext } from 'react';
import { WorkloadCveViewContext } from '../WorkloadCveViewContext';

export default function useWorkloadCveViewContext() {
    const value = useContext(WorkloadCveViewContext);

    if (!value) {
        throw new Error('A value must be provided to the WorkloadCveViewContext via a provider!');
    }

    // Reports and autocomplete still accept a raw search filter. GraphQL receives
    // the inactive view separately so it can build the image relationship query.
    return {
        ...value,
        rawQueryBaseFilter: value.inactiveImages
            ? { ...value.baseSearchFilter, 'Platform Component': ['-'] }
            : value.baseSearchFilter,
    };
}
