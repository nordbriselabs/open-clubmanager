import api, {resetDatabaseFileMissing, resetDatabaseTooNew} from "./api";

// Only local SQLite databases are supported.
export type DatabaseMode = 'sqlite-local';

export interface DatabaseSettings {
    mode: DatabaseMode;
    databaseUrl: string;
}

/**
 * Saves the database path. If the file at the saved path is missing, the
 * server creates a database there only with `confirmMissing`, which the user
 * has to give; without it the request fails with DATABASE_FILE_MISSING. If a
 * journal file lies at the path without a database, it always fails with
 * DATABASE_EMPTY_WITH_JOURNAL.
 */
export async function saveDatabaseSettings(
    settings: DatabaseSettings,
    options: { confirmMissing?: boolean } = {},
): Promise<void> {
    await api.post('/settings/database', options.confirmMissing ? {...settings, confirmMissing: true} : settings);
    // The server now has the chosen database open.
    resetDatabaseTooNew();
    resetDatabaseFileMissing();
}

export async function getDatabaseSettings(): Promise<DatabaseSettings> {
    const res = await api.get<DatabaseSettings>('/settings/database');
    return res.data;
}

export async function saveDbPath(dbPath: string) {
    return saveDatabaseSettings({
        mode: 'sqlite-local',
        databaseUrl: dbPath.startsWith('file:') ? dbPath : `file:${dbPath}`,
    });
}

export async function getDbPath(): Promise<string> {
    const data = await getDatabaseSettings();
    return stripFilePrefix(data.databaseUrl);
}

function stripFilePrefix(path: string): string {
    if (path.startsWith("file:")) {
        return path.replace("file:", "").replace(/^\/\//, ""); // Remove "file:" and leading slashes
    }
    return path;
}