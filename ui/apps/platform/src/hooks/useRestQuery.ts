import { useCallback, useEffect, useState } from 'react';
import noop from 'lodash/noop';
import { isCancellableRequest } from 'services/cancellationUtils';
import type { CancellableRequest } from 'services/cancellationUtils';

export type UseRequestQueryOptions = {
    /** Whether to fetch automatically when the request changes. */
    enabled?: boolean;
    clearErrorBeforeRequest?: boolean;
};

export type UseRestQueryReturn<ReturnType> = {
    data: ReturnType | undefined;
    isLoading: boolean;
    error?: Error;
    refetch: () => void;
};

export default function useRestQuery<ReturnType>(
    requestFn: () => CancellableRequest<ReturnType> | Promise<ReturnType>,
    options: UseRequestQueryOptions = {}
): UseRestQueryReturn<ReturnType> {
    const {
        enabled = true,
        clearErrorBeforeRequest = true, // Default behavior: clear error before request
    } = options;
    const [data, setData] = useState<ReturnType>();
    const [isLoading, setIsLoading] = useState(enabled);
    const [error, setError] = useState<Error | undefined>();

    const execFetch = useCallback(() => {
        let isMounted = true;
        const requestResult = requestFn();
        const request = isCancellableRequest(requestResult) ? requestResult.request : requestResult;
        const cancel = isCancellableRequest(requestResult) ? requestResult.cancel : noop;

        if (clearErrorBeforeRequest) {
            setError(undefined);
        }
        setIsLoading(true);

        request
            .then((result) => {
                if (isMounted) {
                    setData(result);
                    setIsLoading(false);
                    setError(undefined);
                }
            })
            .catch((err) => {
                if (isMounted) {
                    setIsLoading(false);
                    setError(err);
                }
            });

        return () => {
            isMounted = false;
            cancel();
        };
    }, [clearErrorBeforeRequest, requestFn]);

    useEffect(() => {
        if (enabled) {
            return execFetch();
        }
        setIsLoading(false);
        return undefined;
    }, [enabled, execFetch]);

    return { data, isLoading, error, refetch: execFetch };
}
