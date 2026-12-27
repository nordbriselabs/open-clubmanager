import axios, {
    AxiosError,
    AxiosInstance,
    InternalAxiosRequestConfig,
} from "axios";
import { BACKEND_ORIGIN, BACKEND_URL, BACKEND_V2_URL } from './baseUrl';
import { NotOwnServerError, ensureOwnServer, forgetOwnServer } from './ownServer';

export { BACKEND_ORIGIN, BACKEND_URL, BACKEND_V2_URL };

declare module 'axios' {
    interface AxiosRequestConfig {
        /** Check the server right before this request. Needed whenever it carries a password or the emergency key. */
        freshServerCheck?: boolean;
    }
}

interface RetryAxiosRequestConfig extends InternalAxiosRequestConfig {
    _retry?: boolean;
}

const api: AxiosInstance = axios.create({
    baseURL: BACKEND_URL,
    withCredentials: true,
});

let accessToken: string | null = null;

type TokenListener = (token: string | null) => void;
const tokenListeners = new Set<TokenListener>();

/** Sets the access token used for API requests and tells the AuthContext. */
export const setAccessToken = (token: string | null): void => {
    if (token === accessToken) return;
    accessToken = token;
    tokenListeners.forEach((listener) => listener(token));
};

/** Subscribes to access token changes (login, refresh, logout). */
export const onAccessTokenChange = (listener: TokenListener): (() => void) => {
    tokenListeners.add(listener);
    return () => {
        tokenListeners.delete(listener);
    };
};

let sessionExpiredHandler: (() => void) | null = null;

/** Registers what happens when the session cannot be refreshed any more. */
export const onSessionExpired = (handler: (() => void) | null): void => {
    sessionExpiredHandler = handler;
};

let refreshing: Promise<string> | null = null;

/**
 * Gets a new access token with the refresh token. Concurrent callers share
 * one request: the server rotates the refresh token on every refresh, so a
 * second parallel refresh would present an already replaced token.
 */
export const refreshSession = (): Promise<string> => {
    if (!refreshing) {
        refreshing = import('./authentication')
            .then(({ refreshAccessToken }) => refreshAccessToken())
            .then(({ accessToken: token }) => {
                setAccessToken(token);
                return token;
            })
            .finally(() => {
                refreshing = null;
            });
    }
    return refreshing;
};

api.interceptors.request.use(async (config: InternalAxiosRequestConfig) => {
    if (config.freshServerCheck) forgetOwnServer();
    await ensureOwnServer();
    if (accessToken) {
        config.headers = config.headers ?? {};
        config.headers.Authorization = `Bearer ${accessToken}`;
    }
    return config;
});

/**
 * Error code of the server when the database was migrated by a newer app
 * version. The server then neither migrates nor writes it.
 */
export const DATABASE_TOO_NEW = 'DATABASE_TOO_NEW';

/**
 * Error code of the server when the sync state of the chosen database cannot
 * be safely matched with the one in use, so the database was not switched.
 */
export const DATABASE_SWITCH_SYNC_UNSAFE = 'DATABASE_SWITCH_SYNC_UNSAFE';

/** Reports whether an API error carries the code DATABASE_TOO_NEW. */
export const isDatabaseTooNew = (error: unknown): boolean => {
    const data = (error as AxiosError<{ code?: string }> | undefined)?.response?.data;
    return typeof data === 'object' && data !== null && data.code === DATABASE_TOO_NEW;
};

type DatabaseTooNewListener = (tooNew: boolean) => void;
const databaseTooNewListeners = new Set<DatabaseTooNewListener>();
let databaseTooNewSeen = false;

const setDatabaseTooNew = (tooNew: boolean) => {
    if (databaseTooNewSeen === tooNew) return;
    databaseTooNewSeen = tooNew;
    databaseTooNewListeners.forEach((listener) => listener(tooNew));
};

/**
 * Subscribes to whether the server reports that the open database is from a
 * newer app version. The listener is called at once with the current state
 * and again whenever it changes.
 */
export const onDatabaseTooNew = (listener: DatabaseTooNewListener): (() => void) => {
    databaseTooNewListeners.add(listener);
    listener(databaseTooNewSeen);
    return () => {
        databaseTooNewListeners.delete(listener);
    };
};

/**
 * Clears the DATABASE_TOO_NEW state once another database is open: after
 * choosing a database in the settings or restoring a backup.
 */
export const resetDatabaseTooNew = () => setDatabaseTooNew(false);

/**
 * Error code of the server when the setup is done, but there is no database
 * file at the saved path, for example because its drive is not connected. 503
 * on data requests; 409 when the same path is saved again or a backup is
 * restored without `confirmMissing`, and nothing was created then.
 */
export const DATABASE_FILE_MISSING = 'DATABASE_FILE_MISSING';

/**
 * Error code of the server (409) when there is no database at the chosen path,
 * or at the saved one for a restore, but a journal file that may hold club
 * data. Nothing was changed, and `confirmMissing` does not change that.
 */
export const DATABASE_EMPTY_WITH_JOURNAL = 'DATABASE_EMPTY_WITH_JOURNAL';

/** Reports whether an API error carries the code DATABASE_EMPTY_WITH_JOURNAL. */
export const isDatabaseEmptyWithJournal = (error: unknown): boolean => {
    const data = (error as AxiosError<{ code?: string }> | undefined)?.response?.data;
    return typeof data === 'object' && data !== null && data.code === DATABASE_EMPTY_WITH_JOURNAL;
};

/** Reports whether an API error carries the code DATABASE_FILE_MISSING. */
export const isDatabaseFileMissing = (error: unknown): boolean => {
    const data = (error as AxiosError<{ code?: string }> | undefined)?.response?.data;
    return typeof data === 'object' && data !== null && data.code === DATABASE_FILE_MISSING;
};

type DatabaseFileMissingListener = (missing: boolean) => void;
const databaseFileMissingListeners = new Set<DatabaseFileMissingListener>();
let databaseFileMissingSeen = false;

const setDatabaseFileMissing = (missing: boolean) => {
    if (databaseFileMissingSeen === missing) return;
    databaseFileMissingSeen = missing;
    databaseFileMissingListeners.forEach((listener) => listener(missing));
};

/**
 * Subscribes to whether the server reports that the database file is missing
 * at the saved path. The listener is called at once with the current state
 * and again whenever it changes.
 */
export const onDatabaseFileMissing = (listener: DatabaseFileMissingListener): (() => void) => {
    databaseFileMissingListeners.add(listener);
    listener(databaseFileMissingSeen);
    return () => {
        databaseFileMissingListeners.delete(listener);
    };
};

/**
 * Clears the DATABASE_FILE_MISSING state once a database is open: after
 * choosing a database in the settings or restoring a backup.
 */
export const resetDatabaseFileMissing = () => setDatabaseFileMissing(false);

api.interceptors.response.use(
    (response) => response,
    async (error: AxiosError) => {
        if (!error.response) forgetOwnServer();

        // 503: the server could not open its database at all. A 409 only
        // refuses switching to another database and is shown where it occurs.
        if (error.response?.status === 503 && isDatabaseTooNew(error)) {
            setDatabaseTooNew(true);
        }
        // The same for a missing database file: a 409 only refuses creating
        // one unasked and is answered by a question where it occurs.
        if (error.response?.status === 503 && isDatabaseFileMissing(error)) {
            setDatabaseFileMissing(true);
        }

        const originalRequest = error.config as RetryAxiosRequestConfig | undefined;

        // Only a request sent with a token belongs to a session that a
        // refresh can extend; each request is retried at most once.
        if (
            !originalRequest ||
            error.response?.status !== 401 ||
            originalRequest._retry ||
            !originalRequest.headers?.Authorization
        ) {
            return Promise.reject(error);
        }
        originalRequest._retry = true;

        const sentToken = String(originalRequest.headers.Authorization).replace(/^Bearer /, '');
        let token: string;
        try {
            // Another request may have refreshed while this one was in flight.
            token = accessToken && accessToken !== sentToken ? accessToken : await refreshSession();
        } catch (e) {
            // An unproven server got no token, so the session is still valid.
            if (accessToken && !(e instanceof NotOwnServerError)) {
                sessionExpiredHandler?.();
                setAccessToken(null);
            }
            return Promise.reject(error);
        }
        originalRequest.headers.Authorization = `Bearer ${token}`;
        return api(originalRequest);
    }
);

export default api;
