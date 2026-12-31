import { useCallback, useEffect, useState } from 'react';

type LoadState<T> =
    | { status: 'loading' }
    | { status: 'failed' }
    | { status: 'ready'; data: T };

export type Loaded<T> = LoadState<T> & { retry: () => void };

const LOADING = { status: 'loading' } as const;

/**
 * Loads data for a dialog and tells loading, failed and loaded apart, so that
 * a failed load is never mistaken for empty data. `retry` loads again.
 *
 * Loads whenever `load` changes, so it must be stable (module function or
 * useCallback). A result counts only for the `load` and the attempt that asked
 * for it: late answers are dropped, and data of a previous `load` is never
 * returned, not even for one render.
 */
export function useLoad<T>(load: () => Promise<T>): Loaded<T> {
    const [attempt, setAttempt] = useState(0);
    const [result, setResult] = useState<{
        load: () => Promise<T>;
        attempt: number;
        state: LoadState<T>;
    } | null>(null);

    useEffect(() => {
        let current = true;
        const finish = (state: LoadState<T>) => {
            if (current) setResult({ load, attempt, state });
        };
        load().then(
            (data) => finish({ status: 'ready', data }),
            () => finish({ status: 'failed' }),
        );
        return () => {
            current = false;
        };
    }, [load, attempt]);

    const retry = useCallback(() => setAttempt((n) => n + 1), []);

    const state = result?.load === load && result.attempt === attempt ? result.state : LOADING;
    return { ...state, retry };
}
