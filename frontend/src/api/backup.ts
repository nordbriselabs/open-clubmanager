import api, { resetDatabaseFileMissing, resetDatabaseTooNew } from './api';
import { BACKEND_URL } from './baseUrl';

const SYSTEM_URL = `${BACKEND_URL}/system`;

/**
 * Triggers a backup download of the current SQLite database.
 * The server returns a ZIP file which is saved to the user's downloads folder.
 */
export async function createBackup(): Promise<void> {
    const response = await api.post(`${SYSTEM_URL}/backup`, {}, {
        responseType: 'blob',
    });

    const blob = new Blob([response.data], { type: 'application/zip' });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    const date = new Date().toISOString().split('T')[0];

    anchor.href = url;
    anchor.download = `clubmanager-backup-${date}.zip`;
    document.body.appendChild(anchor);
    anchor.click();
    document.body.removeChild(anchor);
    URL.revokeObjectURL(url);
}

/** The copy of the previous database that a restore keeps next to it. */
export interface PreRestoreCopy {
    /** Absolute path of the copy on this computer. */
    path: string;
    /** From this time on, the copy is deleted on the next start (ISO 8601). */
    deleteAfter: string;
}

export interface RestoreResult {
    /** Absent if there was no previous database to keep. */
    preRestoreCopy?: PreRestoreCopy;
}

/**
 * Journal files of the database that a start has kept under a name with a time
 * stamp, with the database file from that moment, or could not keep yet. They
 * can hold changes the database lacks. The kept ones are deleted after 30 days.
 */
export interface KeptJournalNotice {
    /**
     * Names the notice without a folder: the file name of the copy of the
     * database file, with its time stamp. `notKept` has no copy and no stamp.
     */
    id: string;
    /**
     * `aside`: the database went on without the journal files, changes that are
     * only in them are missing. `takenOver`: a journal next to a link was taken
     * over into the database; the copy is the database from before. `notKept`:
     * the database went on without the journal files, and they could not be kept
     * with a copy of it yet; every start tries again.
     */
    kind: 'aside' | 'takenOver' | 'notKept';
    /**
     * Absolute paths on this computer: the copy of the database file first.
     * `notKept`: only the journal files.
     */
    files: string[];
    /**
     * From this time on, the files are deleted on the next start (ISO 8601).
     * Absent with `notKept`: those files are not deleted.
     */
    deleteAfter?: string;
}

/** What the server kept; only administrators may ask. */
export async function fetchKeptJournals(): Promise<KeptJournalNotice[]> {
    const response = await api.get<{ notices?: KeptJournalNotice[] }>(`${SYSTEM_URL}/kept-journals`);
    return response.data?.notices ?? [];
}

/**
 * Uploads a ZIP backup file to the server and restores the database from it.
 * If the file at the saved database path is missing, the server restores there
 * only with `confirmMissing`, which the user has to give; without it the
 * request fails with DATABASE_FILE_MISSING before anything is written. If a
 * journal file lies there without a database, it always fails with
 * DATABASE_EMPTY_WITH_JOURNAL.
 */
export async function restoreBackup(
    file: File,
    options: { confirmMissing?: boolean } = {},
): Promise<RestoreResult> {
    const formData = new FormData();
    formData.append('backup', file);

    const response = await api.post<RestoreResult>(`${SYSTEM_URL}/restore`, formData, {
        headers: { 'Content-Type': 'multipart/form-data' },
        params: options.confirmMissing ? { confirmMissing: true } : undefined,
    });
    // The restored database is open now.
    resetDatabaseTooNew();
    resetDatabaseFileMissing();
    return response.data ?? {};
}
