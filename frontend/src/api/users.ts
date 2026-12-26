import { isAxiosError } from 'axios';
import api from './api';
import type { CollaborationStatus } from './collaboration';
import { AppUser, AppRole } from './types';

export async function listAppUsers(): Promise<AppUser[]> {
    const res = await api.get<AppUser[]>('/users');
    return res.data;
}

export async function createAppUser(email: string, password: string, appRole: AppRole): Promise<AppUser> {
    const res = await api.post<AppUser>('/users', { email, password, appRole }, { freshServerCheck: true });
    return res.data;
}

export async function updateAppUser(id: string, email?: string, appRole?: AppRole): Promise<AppUser> {
    const res = await api.put<AppUser>(`/users/${id}`, { email, appRole });
    return res.data;
}

/**
 * Deletes an account. If its password may be the only one that opens the device keys of the collaboration, the server
 * refuses it (deviceKeysAtStake) unless `acceptLockedKeys` says that the person agreed to lose them.
 */
export async function deleteAppUser(id: string, acceptLockedKeys = false): Promise<void> {
    await api.delete(`/users/${id}`, acceptLockedKeys ? { params: { acceptLockedKeys } } : undefined);
}

/** What an administrator has to know before deleting an account that may protect the device keys. */
export interface AccountDeviceKeys {
    /** `false`: it is not known which account opens the keys, so it may be this one. */
    accountKnown: boolean;
    /** The keys cannot be taken over now. */
    locked: boolean;
    mode: Exclude<CollaborationStatus['mode'], 'local'>;
    /** Changes made on this computer that the others do not have yet. */
    unsentChanges: number;
}

/** What `deleteAppUser` was refused for, or `undefined` if it failed for another reason. */
export function deviceKeysAtStake(e: unknown): AccountDeviceKeys | undefined {
    const data = isAxiosError(e) ? e.response?.data as { code?: string; deviceKeys?: AccountDeviceKeys } | undefined : undefined;
    return data?.code === 'ACCOUNT_OPENS_DEVICE_KEYS' ? data.deviceKeys : undefined;
}

/**
 * Changes the signed-in user's own password; the current one is required. `earlierKeysFailed`: it is changed, but the old
 * one may still open the key file of an earlier entry of this computer in the club.
 */
export async function changePassword(newPassword: string, currentPassword: string): Promise<{ earlierKeysFailed?: boolean }> {
    const res = await api.post<{ earlierKeysFailed?: boolean }>('/auth/change-password', { newPassword, currentPassword }, { freshServerCheck: true });
    return res.data;
}
