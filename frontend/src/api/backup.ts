import api, { resetDatabaseTooNew } from './api';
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
 * Uploads a ZIP backup file to the server and restores the database from it.
 */
export async function restoreBackup(file: File): Promise<RestoreResult> {
    const formData = new FormData();
    formData.append('backup', file);

    const response = await api.post<RestoreResult>(`${SYSTEM_URL}/restore`, formData, {
        headers: { 'Content-Type': 'multipart/form-data' },
    });
    // The restored database is open now.
    resetDatabaseTooNew();
    return response.data ?? {};
}
