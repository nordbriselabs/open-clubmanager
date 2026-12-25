import { BACKEND_ORIGIN } from './baseUrl';

/**
 * Makes sure that the app's own server answers at the port, and not another
 * program, before a password or a token goes there. The desktop shell runs the
 * check (server/cmd/server/identity.go), because the page cannot tell itself.
 *
 * - `own`: the server knows the secret in the config directory of this app.
 *   That is also true for the server of a second running instance.
 * - `foreign`: another program answers.
 * - `unknown`: nobody can tell, e.g. because nothing answers.
 *
 * The check is a connection of its own. The webview may send a request over a
 * connection that is still open from before, and the page cannot force a new
 * one. So the check does not reach a program that took such a connection
 * earlier, nor one that takes the port afterwards. See ADR 0013.
 */
export type ServerCheck = 'own' | 'foreign' | 'unknown';

// Exit codes of the check, see identity.go.
const EXIT_OWN = 0;
const EXIT_FOREIGN = 3;

/** The only address the shell checks (UI_PORT in src-tauri/src/lib.rs) and the CSP allows. */
const CHECKED_ORIGIN = 'http://localhost:3001';

interface TauriInternals {
    invoke<T>(command: string): Promise<T>;
}

export const BACKEND_PORT = Number(new URL(BACKEND_ORIGIN).port);

/** Thrown instead of sending a request that would reach an unproven server. */
export class NotOwnServerError extends Error {
    constructor() {
        super('The local server could not be verified');
        this.name = 'NotOwnServerError';
    }
}

type CheckListener = (check: ServerCheck) => void;
const listeners = new Set<CheckListener>();

let verified = false;
let checking: Promise<ServerCheck> | null = null;

async function runCheck(): Promise<ServerCheck> {
    // The Vite dev server also works in a plain browser and with a backend
    // that has another config. Release builds never take this way.
    if (import.meta.env.DEV) return 'own';
    // Tauri puts this into its own window only. It is what @tauri-apps/api uses.
    const tauri = (window as { __TAURI_INTERNALS__?: TauriInternals }).__TAURI_INTERNALS__;
    if (!tauri || BACKEND_ORIGIN !== CHECKED_ORIGIN) return 'unknown';
    try {
        const code = await tauri.invoke<number | null>('check_server');
        if (code === EXIT_OWN) return 'own';
        return code === EXIT_FOREIGN ? 'foreign' : 'unknown';
    } catch {
        return 'unknown';
    }
}

/** Checks the server now. Callers at the same time share one check. */
export function checkOwnServer(): Promise<ServerCheck> {
    checking ??= runCheck()
        .then((check) => {
            verified = check === 'own';
            listeners.forEach((listener) => listener(check));
            return check;
        })
        .finally(() => {
            checking = null;
        });
    return checking;
}

/** Tells the listener the result of every check. */
export function onServerCheck(listener: CheckListener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** Rejects unless the own server answered the last check. */
export async function ensureOwnServer(): Promise<void> {
    if (!verified && (await checkOwnServer()) !== 'own') throw new NotOwnServerError();
}

/**
 * Makes the next request check again before it is sent. Called after a request
 * without an answer, because the server may have ended and another program may
 * have taken the port.
 */
export function forgetOwnServer(): void {
    verified = false;
}

/**
 * fetch for the own server only. With `fresh` it checks right before the
 * request; every request with a password, the emergency key or the refresh
 * token needs that. Those sent with axios set `freshServerCheck` (api.ts).
 * All others, which carry the access token, rely on the last check.
 */
export async function serverFetch(url: string, init?: RequestInit, { fresh = false } = {}): Promise<Response> {
    if (fresh) forgetOwnServer();
    await ensureOwnServer();
    try {
        return await fetch(url, init);
    } catch (e) {
        forgetOwnServer();
        throw e;
    }
}
