import axios from 'axios';
import api from './api';

// Collaboration mode (docs/ux/collaboration-flows.md, /api/v2/collaboration).

export type AreaPermission = 'none' | 'read' | 'write';

export type Area = 'membersCore' | 'membersContact' | 'membersBank' | 'finance' | 'inventory' | 'admin';

export const AREAS: Area[] = ['membersCore', 'membersContact', 'membersBank', 'finance', 'inventory', 'admin'];

export type AreaPermissions = Record<Area, AreaPermission>;

/** Data areas by the names the API uses in lists (docs/sync-protocol.md §4.1). */
export const SCOPE_AREAS: Partial<Record<string, Area>> = {
    'members.core': 'membersCore', 'members.contact': 'membersContact', 'members.bank': 'membersBank',
    finance: 'finance', inventory: 'inventory', admin: 'admin',
};

export interface CollaborationStatus {
    /**
     * `recovering`: a recovery with the emergency key was interrupted on this device and has to be started again.
     * `creating`: creating a club was interrupted before its emergency key was shown and has to be undone.
     */
    mode: 'local' | 'joining' | 'member' | 'revoked' | 'recovering' | 'creating';
    locked: boolean;
    /** While locked, for administrators only: the account whose login unlocks the device keys, if it is known. */
    lockedAccount?: string;
    /** Only in local mode: an admin rejected this device's join request. */
    joinRejected?: boolean;
    /** Only in local mode: the join ended because of a foreign challenge in the folder or a database restore. */
    joinFailed?: 'foreign_challenge' | 'restored';
    clubName?: string;
    clubId?: string;
    storagePath?: string;
    storageError?: boolean;
    /** Sync is blocked after restoring a backup whose sync state could not be checked. */
    syncBlocked?: 'unverified' | 'other_club' | 'other_device' | 'acl_mismatch' | 'stream_mismatch';
    /** Competing versions of the access list: nothing is exchanged until the recovery kit decides. */
    aclFork?: AccessListFork;
    /** When this device last left accepted versions of the access list, because the recovery kit chose another branch. */
    aclBranchLeftAt?: string;
    deviceId?: string;
    person?: string;
    deviceName?: string;
    role?: string;
    isAdmin: boolean;
    permissions: AreaPermissions;
    lastSync?: string;
    /** Why the last sync failed; warnings have fields of their own. */
    lastError?: string;
    /** Security warning on admin devices, also during `aclFork`: devices may have keys their role does not allow. */
    keyWarning?: KeyWarning;
    syncing: boolean;
    pendingChanges: number;
    pendingRequests: number;
    conflicts: number;
    lostChanges: number;
    badKeys: number;
    /** Change streams of other devices waiting for a file, key or app update. */
    waitingStreams: number;
    /** Change streams stopped because a file failed verification. */
    quarantinedStreams: number;
    /** Received changes waiting for a row they reference. */
    waitingChanges: number;
    /**
     * Readable areas that are not complete yet. They have no verified starting snapshot, wait for a
     * rebuild or for changes the invitation names, or lack changes this device sent before its
     * database was restored.
     */
    incompleteAreas: number;
    /** Devices whose changes carried a clock far in the future. */
    clockWarnings: number;
    /** Every purge (final erasure) this device applied, newest first (ADR 0004 §2.1). */
    purges: PurgeListEntry[];
    /** Change files without authority that this device passed over. */
    voidRuns: VoidRun[];
    /** Areas this device may no longer change, with the number of its own changes that wait there. */
    unsentAreas: UnsentArea[];
    /** Keys without which changes this device sent before its database was restored cannot be read back. */
    missingOwnKeys: MissingOwnKey[];
}

/** `folder` is where the files of the key belong, relative to the storage location. */
export interface MissingOwnKey {
    scope: string;
    epoch: number;
    folder: string;
}

/** Changes made on this device that it may not send; they stay on it until it may change the area again. */
export interface UnsentArea {
    scope: string;
    changes: number;
}

/** Both lists are empty for accounts other than administrators, who only learn that there is a warning. */
export interface KeyWarning {
    /** The next change of roles or devices on this computer replaces their keys. */
    holders: KeyHolder[];
    /** Areas the last change could not check in the folder. */
    uncheckedScopes: string[];
}

/** A device that may have the current keys of `scopes`, which its role does not let it read. */
export interface KeyHolder {
    deviceId: string;
    /** Missing if the access list does not name the device. */
    person?: string;
    deviceName?: string;
    scopes: string[];
}

/** Undecided fork of the access list (docs/sync-protocol.md §8.3). */
export interface AccessListFork {
    version: number;
    /** The recovery kit was already used for several of the branches. */
    rootConflict: boolean;
    /** The branch this device follows first, if it follows one. */
    branches: AccessListBranch[];
    /** There are more branches than listed. */
    truncated: boolean;
}

export interface AccessListBranch {
    /** Names the branch in `aclBranch`: the hash of its newest version, so the same id always means the same content. */
    id: string;
    version: number;
    /** This device follows the branch. */
    own: boolean;
    /** Device that signed the competing version, or `root` for the recovery kit. */
    authorDeviceId: string;
    author?: string;
    /** Time of the author's clock, not verified. Missing if it is not a usable date. */
    createdAt?: string;
    /** Device list of the newest version, removed devices included. */
    devices: AccessListDevice[];
}

/** Named as in the last common state of all branches; `renamed`: the names this branch gives the device instead. */
export interface AccessListDevice extends ClubDevice {
    renamed?: Pick<ClubDevice, 'person' | 'deviceName'>;
}

/** Consecutive change files of one device and area that do not count; `warning` is only set on admin devices. */
export interface VoidRun {
    deviceId: string;
    scope: string;
    firstSeq: number;
    lastSeq: number;
    reasons: string[];
    warning: boolean;
}

/** Member a purged row belonged to; `known`: in this device's member list when the entry was made. */
export interface PurgeListMember {
    id: string;
    known: boolean;
}

/**
 * A purge this device applied. It holds ids and clocks only, never an erased value.
 * `warning` is a security warning and only set on admin devices.
 */
export interface PurgeListEntry {
    /** `op`: purge op of another device's change file; `snapshot`: purge mark taken over from a snapshot. */
    source: 'op' | 'snapshot';
    table: string;
    scope: 'members.core' | 'members.contact' | 'members.bank' | 'finance' | 'inventory' | 'admin';
    /** Device that wrote the purge op or the snapshot. */
    authorDeviceId: string;
    hlc: string;
    /** Device in the purge's clock; for a snapshot only claimed by its author, not verified. */
    purgeDeviceId: string;
    /** Missing if the purge's clock is not a usable date. */
    purgedAt?: string;
    rowKnown: boolean;
    members: PurgeListMember[];
    warning: boolean;
    /** A rebuild took over this snapshot purge, and this device had not received it. */
    notReceived: boolean;
    /** Only for a snapshot purge taken over by a rebuild: clock compared with the last verified state. */
    clockVsLastVerified?: 'newer' | 'older' | 'unknown';
}

export interface FolderClub {
    path: string;
    name: string;
    /** This device began to create the club and never took it into use. */
    leftBehind: boolean;
}

export interface FolderInfo {
    path: string;
    writable: boolean;
    kind: 'sync' | 'network' | 'local';
    provider?: string;
    club?: FolderClub;
    clubsInside: FolderClub[];
}

export interface ClubInvite {
    id: string;
    person: string;
    role: string;
    createdAt: string;
    expiresAt: string;
    usedAt?: string;
    code?: string;
    /** Unused invite of an older app version, or withdrawn by a restore. */
    outdated: boolean;
}

export interface ClubJoinRequest {
    deviceId: string;
    person: string;
    deviceName?: string;
    role?: string;
    error?: string;
    /** The new device has not answered the challenge yet; no code can be typed. */
    waiting: boolean;
}

export interface ClubDevice {
    deviceId: string;
    person: string;
    deviceName?: string;
    role: string;
    active: boolean;
    me: boolean;
    /** Only from `listDevices`: areas it could change earlier but not now. Removing it loses all its changes there. */
    formerWriteScopes?: string[];
    /** Only from `listDevices`: areas whose changes by the device this computer has not read completely. Removing it can lose some. */
    unknownScopes?: string[];
    /** Those of `unknownScopes` this computer may not read: syncing here does not help. */
    unreadableScopes?: string[];
    /** Those of `unknownScopes` this computer does not read completely any more, also because of files of another device: syncing here does not help either. */
    stoppedScopes?: string[];
}

/** The areas a removal is refused for (REVOKE_LOSES_CHANGES). */
export type RevokeLoss = Pick<ErrorBody, 'lostScopes' | 'unknownScopes' | 'unreadableScopes' | 'stoppedScopes'>;

interface ErrorBody {
    code?: string;
    error?: string;
    aclFork?: AccessListFork;
    folderEntry?: string;
    keyHolders?: KeyHolder[];
    localDataCopy?: string;
    undoCopy?: string;
    lostScopes?: string[];
    unknownScopes?: string[];
    unreadableScopes?: string[];
    stoppedScopes?: string[];
    tooLargeScope?: string;
}

export interface ClubRole {
    id: string;
    permissions: AreaPermissions;
}

export interface SyncConflict {
    table: string;
    rowId: string;
    column: string;
    value: string;
    keptRowId: string;
    detectedAt: string;
}

/** Error with the stable code the backend sends (e.g. LOCAL_DATA, WRONG_SAFETY_CODE). */
export class CollaborationError extends Error {
    /**
     * `aclFork`: with ACL_FORK, the branches to choose from. `loss`: with REVOKE_LOSES_CHANGES, the areas.
     * `folderEntry`: with KEY_ENTRY_BLOCKED and KEY_ENTRY_DENIED, the entry in the club folder.
     * `keyHolders`: with any code, devices that may have got keys by the failed change.
     * `localDataCopy`: with any code, the file name of the unencrypted copy next to the database, if joining or
     * recovering failed after the local data was cleared, or may have been.
     * `undoCopy`: with any code, the file name of the unencrypted copy that stays next to the database, if it is
     * not known whether an unfinished club was undone.
     * `tooLargeScope`: with SNAPSHOT_TOO_LARGE, the area that holds too much data.
     */
    constructor(
        public code: string, message: string, public aclFork?: AccessListFork, public loss?: RevokeLoss,
        public folderEntry?: string, public keyHolders?: KeyHolder[], public localDataCopy?: string,
        public undoCopy?: string, public tooLargeScope?: string,
    ) {
        super(message);
    }
}

/** The copy that holds the local data cleared before the failure `e`, or '' if nothing was cleared. */
export const localDataCopyOf = (e: unknown): string => (e instanceof CollaborationError ? e.localDataCopy ?? '' : '');

/** The copy that stays after the failure `e` left it open whether an unfinished club was undone, or ''. */
export const undoCopyOf = (e: unknown): string => (e instanceof CollaborationError ? e.undoCopy ?? '' : '');

async function call<T>(fn: () => Promise<{ data: T }>): Promise<T> {
    try {
        return (await fn()).data;
    } catch (e) {
        if (axios.isAxiosError(e)) {
            const data = e.response?.data as ErrorBody | undefined;
            throw new CollaborationError(data?.code ?? 'NETWORK', data?.error ?? e.message, data?.aclFork, data, data?.folderEntry, data?.keyHolders, data?.localDataCopy, data?.undoCopy, data?.tooLargeScope);
        }
        throw e;
    }
}

export const getStatus = () => call(() => api.get<CollaborationStatus>('/collaboration/status'));
export const syncNow = () => call(() => api.post<CollaborationStatus>('/collaboration/sync'));
export const listFolders = () => call(() => api.get<FolderInfo[]>('/collaboration/folders'));
export const checkFolder = (path: string) => call(() => api.post<FolderInfo>('/collaboration/folders/check', { path }));
export const getLocalData = () => call(() => api.get<{ hasLocalData: boolean }>('/collaboration/local-data'));

export const createClub = (req: { folder: string; clubName: string; person: string; deviceName: string; password: string }) =>
    call(() => api.post<{ path: string; clubId: string; recoveryKit: string }>('/collaboration/club', req, { freshServerCheck: true }));

/** Takes a new club into use once the person keeps its emergency key. The key is not sent. Can be repeated. */
export const confirmClub = (clubId: string) => call(() => api.post<void>('/collaboration/club/confirm', { clubId }));

/**
 * Gives up a club that was not confirmed (mode `creating`). The data stays on the device, the files in the folder too.
 * `acceptUncheckedFolder`: the person agreed although the folder cannot be checked (UNFINISHED_FOLDER_UNCHECKED).
 */
export const undoCreateClub = (acceptUncheckedFolder: boolean) =>
    call(() => api.post<void>('/collaboration/club/undo', { acceptUncheckedFolder }));

/**
 * State of this device's pending join (ADR 0006). The safety code appears
 * only after the admin device's challenge has arrived.
 */
export interface JoinState {
    /** Six digits to read out; empty unless state is ready. */
    safetyCode: string;
    /** waiting: no challenge yet; ready: code shown; outdated: request of an older app version or discarded by a restore. */
    state: 'waiting' | 'ready' | 'outdated';
    /** The admin device issued its one challenge: a new attempt needs a new invitation. */
    challengeFixed: boolean;
    /** A challenge or reveal with other bytes than the fixed ones was found in the folder. */
    warning: boolean;
}

export const joinClub = (req: {
    folder: string; code: string; person: string; deviceName: string; password: string; replaceLocalData?: boolean;
}) => call(() => api.post<JoinState>('/collaboration/join', req, { freshServerCheck: true }));

/** Withdraws the pending join request; the device is then no longer in a club. */
export const cancelJoin = () => call(() => api.post<void>('/collaboration/join/cancel'));

/**
 * Protects the open device keys with the password of the administrator logged in, who has to log in first after every
 * start of the app from then on. Needed before the account that opened them so far is deleted.
 */
export const takeOverKeys = (password: string) =>
    call(() => api.post<void>('/collaboration/keys/take-over', { password }, { freshServerCheck: true }));

export const getJoinState =() => call(() => api.get<JoinState>('/collaboration/join/safety-code'));

export const recoverClub = (req: {
    folder?: string; recoveryKit: string; person: string; deviceName: string; password: string; replaceLocalData?: boolean;
    /** During a fork of the access list: id of the branch the person chose. */
    aclBranch?: string;
}) => call(() => api.post<CollaborationStatus>('/collaboration/recover', req, { freshServerCheck: true }));

export const listInvites = () => call(() => api.get<ClubInvite[]>('/collaboration/invites'));
export const createInvite = (person: string, role: string) =>
    call(() => api.post<ClubInvite>('/collaboration/invites', { person, role }));
export const withdrawInvite = (id: string) =>
    call(() => api.delete<void>(`/collaboration/invites/${encodeURIComponent(id)}`));

export const listRequests = () => call(() => api.get<ClubJoinRequest[]>('/collaboration/requests'));
export const approveRequest = (deviceId: string, safetyCode: string) =>
    call(() => api.post<void>(`/collaboration/requests/${deviceId}/approve`, { safetyCode }));
export const rejectRequest = (deviceId: string) =>
    call(() => api.post<void>(`/collaboration/requests/${deviceId}/reject`));

export const listDevices = () => call(() => api.get<ClubDevice[]>('/collaboration/devices'));
export const changeDeviceRole = (deviceId: string, role: string) =>
    call(() => api.put<void>(`/collaboration/devices/${deviceId}/role`, { role }));
/**
 * `acceptedLostScopes`: the areas the person was shown and accepted to lose the device's earlier changes in.
 * `acceptedUnknownScopes`: those in which the person accepted to lose changes this computer does not know.
 */
export const revokeDevice = (deviceId: string, accepted: { acceptedLostScopes: string[]; acceptedUnknownScopes: string[] }) =>
    call(() => api.post<void>(`/collaboration/devices/${deviceId}/revoke`, accepted));

export const listRoles = () => call(() => api.get<ClubRole[]>('/collaboration/roles'));
export const listConflicts = () => call(() => api.get<SyncConflict[]>('/collaboration/conflicts'));

/** Number of purge list entries shown as a security warning: on admin devices only (ADR 0004 §2.1). */
export function purgeWarnings(entries: PurgeListEntry[] | undefined, isAdmin: boolean): number {
    if (!isAdmin || !entries) return 0;
    return entries.filter((e) => e.warning).length;
}

/** Formats a 6-digit safety code for reading aloud: "482 913". */
export function formatSafetyCode(code: string): string {
    return code.length === 6 ? `${code.slice(0, 3)} ${code.slice(3)}` : code;
}
