import { BACKEND_V2_URL } from './baseUrl';
import { serverFetch } from './ownServer';
import {
    DATABASE_EMPTY_WITH_JOURNAL,
    DATABASE_SWITCH_SYNC_UNSAFE,
    DATABASE_TOO_NEW,
    resetDatabaseTooNew,
} from './api';

const SETUP_URL = `${BACKEND_V2_URL}/setup`;

// Only local SQLite databases are supported.
export type SetupDatabaseMode = 'sqlite-local';

export interface SetupStatusResponse {
    setupRequired: boolean;
    userCount: number;
    databaseConfigured: boolean;
    databaseMode: SetupDatabaseMode;
}

export async function getSetupStatus(): Promise<SetupStatusResponse> {
    const res = await serverFetch(`${SETUP_URL}/status`);
    if (!res.ok) throw new Error("Failed to fetch setup status");
    return res.json();
}

export async function configureDatabase(databaseUrl?: string): Promise<void> {
    const mode: SetupDatabaseMode = 'sqlite-local';
    const res = await serverFetch(`${SETUP_URL}/configure-database`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mode, databaseUrl }),
    });

    if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        if (data.code === DATABASE_TOO_NEW) throw new DatabaseTooNewError();
        if (data.code === DATABASE_SWITCH_SYNC_UNSAFE) throw new DatabaseSwitchUnsafeError();
        if (data.code === DATABASE_EMPTY_WITH_JOURNAL) throw new DatabaseEmptyWithJournalError();
        throw new Error(data.error || 'Database configuration failed');
    }
    resetDatabaseTooNew();
}

/** The chosen database was migrated by a newer app version (DATABASE_TOO_NEW). */
export class DatabaseTooNewError extends Error {
    constructor() {
        super(DATABASE_TOO_NEW);
        this.name = 'DatabaseTooNewError';
    }
}

/** The sync state of the chosen database does not fit (DATABASE_SWITCH_SYNC_UNSAFE). */
export class DatabaseSwitchUnsafeError extends Error {
    constructor() {
        super(DATABASE_SWITCH_SYNC_UNSAFE);
        this.name = 'DatabaseSwitchUnsafeError';
    }
}

/** A journal file lies at the chosen path without a database (DATABASE_EMPTY_WITH_JOURNAL). */
export class DatabaseEmptyWithJournalError extends Error {
    constructor() {
        super(DATABASE_EMPTY_WITH_JOURNAL);
        this.name = 'DatabaseEmptyWithJournalError';
    }
}

export async function initializeAdmin(email: string, password: string): Promise<void> {
    const res = await serverFetch(`${SETUP_URL}/initialize`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, password }),
    }, { fresh: true });

    if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || "Setup failed");
    }
}
