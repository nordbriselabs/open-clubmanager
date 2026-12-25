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
 */
export type ServerCheck = 'own' | 'foreign' | 'unknown';

// Exit codes of the check, see identity.go.
const EXIT_OWN = 0;
const EXIT_FOREIGN = 3;

interface TauriInternals {
    invoke<T>(command: string, args?: Record<string, unknown>): Promise<T>;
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
    if (!tauri) return 'unknown';
    try {
        const code = await tauri.invoke<number | null>('check_server', { port: BACKEND_PORT });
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
 * After a request without an answer the server may have ended, and another
 * program may have taken the port. The next request checks again.
 */
export function forgetOwnServer(): void {
    verified = false;
}

/**
 * fetch for the own server only. `fresh` checks right before the request, for
 * those that carry a password or the long-lived refresh token.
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
