import api, {resetDatabaseTooNew} from "./api";

// Only local SQLite databases are supported.
export type DatabaseMode = 'sqlite-local';

export interface DatabaseSettings {
    mode: DatabaseMode;
    databaseUrl: string;
}

export async function saveDatabaseSettings(settings: DatabaseSettings): Promise<void> {
    await api.post('/settings/database', settings);
    // The server now has the chosen database open.
    resetDatabaseTooNew();
}

export async function getDatabaseSettings(): Promise<DatabaseSettings> {
    const res = await api.get<DatabaseSettings>('/settings/database');
    return res.data;
}

/** App preference with the club name printed at the top of report PDFs. */
const PRINT_CLUB_NAME_KEY = 'printClubName';

/** Maximum length of the club name for printouts (checked by the server too). */
export const PRINT_CLUB_NAME_MAX_LENGTH = 120;

/** The club name for printouts of this device, or '' if none is set. */
export async function getPrintClubName(): Promise<string> {
    const res = await api.get<Record<string, unknown>>('/preferences/app');
    const value = res.data?.[PRINT_CLUB_NAME_KEY];
    return typeof value === 'string' ? value : '';
}

/** Saves the club name for printouts and returns it as stored (trimmed). */
export async function savePrintClubName(name: string): Promise<string> {
    const res = await api.put<Record<string, unknown>>(`/preferences/app/${PRINT_CLUB_NAME_KEY}`, { value: name });
    const value = res.data?.[PRINT_CLUB_NAME_KEY];
    return typeof value === 'string' ? value : name.trim();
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