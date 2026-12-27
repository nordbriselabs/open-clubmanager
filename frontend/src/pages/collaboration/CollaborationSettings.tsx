import React, { useCallback, useEffect, useState } from 'react';
import {
    Alert, Box, Button, Checkbox, Chip, CircularProgress, Dialog, DialogActions, DialogContent, DialogTitle, Divider,
    FormControlLabel, IconButton, Menu, MenuItem, Paper, Snackbar, Stack, Tab, Table, TableBody, TableCell, TableContainer, TableHead,
    TableRow, Tabs, Typography,
} from '@mui/material';
import MoreVertIcon from '@mui/icons-material/MoreVert';
import GroupsIcon from '@mui/icons-material/Groups';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router-dom';
import {
    AREAS, cancelJoin, changeDeviceRole, ClubDevice, ClubInvite, ClubJoinRequest, ClubRole, CollaborationError, listDevices, listInvites,
    listRequests, listRoles, revokeDevice, syncNow, withdrawInvite,
} from '../../api/collaboration';
import PageHeader from '../../components/common/PageHeader';
import AclForkAlert, { AclBranchLeftAlert } from '../../components/collaboration/AclForkAlert';
import ApproveRequestDialog from '../../components/collaboration/ApproveRequestDialog';
import CreationPending, { UndoCopyAlert } from '../../components/collaboration/CreationPending';
import InviteWizard from '../../components/collaboration/InviteWizard';
import KeyWarningAlert from '../../components/collaboration/KeyWarningAlert';
import RevokeLossWarning, { coveringRoles } from '../../components/collaboration/RevokeLossWarning';
import RevokeUnknownWarning from '../../components/collaboration/RevokeUnknownWarning';
import { ChoiceCard, PermissionRow, RoleTable, useErrorText, useRoleName, useScopeNames } from '../../components/collaboration/common';
import { useCollaboration } from '../../context/CollaborationContext';
import { useIsAdminAccount, useLockedText, useManagesClub } from '../../hooks/useCollaborationAccess';
import { apppreference } from '../../lib/preferences';

/**
 * A device that got a role back only to be removed right after. A plain id comes from an app version whose role
 * started no new epoch: what the device prepared for the role can become valid (ADR 0011). The list is read from
 * storage, so only newEpoch === true counts as the current app.
 */
type RestoredDevice = string | { id: string; newEpoch?: unknown };
const restoredId = (r: RestoredDevice) => (typeof r === 'string' ? r : r.id);
const restoredByOlderApp = (r: RestoredDevice) => typeof r === 'string' || r.newEpoch !== true;

/** Kept on this computer, so that the reminder outlives the page and a restart: until then the device has the larger rights. */
const RESTORED_KEY = 'collaborationRestoredDevices';
const storedRestored = (): RestoredDevice[] => {
    const list = apppreference.get(RESTORED_KEY);
    return Array.isArray(list) ? list.filter((r) => typeof r === 'string' || typeof r?.id === 'string') : [];
};

type TabId = 'overview' | 'people' | 'invites' | 'roles' | 'emergency';

function LocalMode() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { status } = useCollaboration();
    const adminAccount = useIsAdminAccount();
    return (
        <Paper sx={{ p: 3, display: 'flex', flexDirection: 'column', gap: 2 }}>
            {status?.joinRejected && <Alert severity="error">{t('collaboration.join.notAdmitted')}</Alert>}
            <Typography variant="h6">{t('collaboration.settings.localTitle')}</Typography>
            <Typography>{t(adminAccount ? 'collaboration.settings.localText' : 'collaboration.adminNeeded.local')}</Typography>
            {adminAccount && (
                <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap' }}>
                    <Button variant="contained" onClick={() => navigate('/collaboration/create')}>{t('collaboration.settings.enable')}</Button>
                    <Button variant="outlined" onClick={() => navigate('/collaboration/join')}>{t('collaboration.settings.join')}</Button>
                    <Button onClick={() => navigate('/collaboration/recover')}>{t('collaboration.setup.recover')}</Button>
                </Box>
            )}
        </Paper>
    );
}

/** A join request is pending: view it or withdraw it (issue #194), as an administrator. */
function JoiningMode() {
    const { t } = useTranslation();
    const adminAccount = useIsAdminAccount();
    const navigate = useNavigate();
    const errorText = useErrorText();
    const { refresh } = useCollaboration();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const cancel = async () => {
        setBusy(true);
        setError('');
        try {
            await cancelJoin();
        } catch (e) {
            setError(errorText(e));
        } finally {
            await refresh();
            setBusy(false);
        }
    };
    if (!adminAccount) return <Alert severity="info">{t('collaboration.adminNeeded.joining')}</Alert>;
    return (
        <Stack spacing={2}>
            <Alert severity="info" action={
                <Box sx={{ display: 'flex', gap: 1 }}>
                    <Button onClick={() => navigate('/collaboration/join')}>{t('collaboration.popover.view')}</Button>
                    <Button id="collab-cancel-join" color="inherit" onClick={cancel} disabled={busy}>{t('collaboration.join.cancel')}</Button>
                </Box>
            }>
                {t('collaboration.status.joining')}
            </Alert>
            {error && <Alert severity="error">{error}</Alert>}
        </Stack>
    );
}

function Overview({ roles }: { roles: ClubRole[] }) {
    const { t } = useTranslation();
    const roleName = useRoleName();
    const { status, sync } = useCollaboration();
    if (!status) return null;
    const myRole = roles.find((r) => r.id === status.role);
    const rows: [string, React.ReactNode][] = [
        [t('collaboration.settings.club'), status.clubName],
        [t('collaboration.settings.storage'), <Box component="span" sx={{ wordBreak: 'break-all' }}>{status.storagePath}</Box>],
        [t('collaboration.settings.yourRole'), roleName(status.role)],
        [t('collaboration.settings.device'), [status.person, status.deviceName].filter(Boolean).join(' – ')],
        [t('collaboration.settings.lastSync'), status.lastSync ? new Date(status.lastSync).toLocaleString() : t('collaboration.settings.never')],
    ];
    return (
        <Paper sx={{ p: 3, display: 'flex', flexDirection: 'column', gap: 2 }}>
            {status.syncBlocked && <Alert severity="error">{t('collaboration.status.syncBlocked')}</Alert>}
            <Typography variant="h6">{t('collaboration.settings.overviewTitle')}</Typography>
            <Table size="small">
                <TableBody>
                    {rows.map(([k, v]) => (
                        <TableRow key={k}>
                            <TableCell component="th" sx={{ color: 'text.secondary', width: '35%' }}>{k}</TableCell>
                            <TableCell>{v}</TableCell>
                        </TableRow>
                    ))}
                </TableBody>
            </Table>
            {myRole && (
                <Box>
                    <Typography variant="subtitle2" sx={{ mb: 0.5 }}>{t('collaboration.settings.whatYouCan')}</Typography>
                    <PermissionRow permissions={myRole.permissions} />
                </Box>
            )}
            <Box>
                <Button variant="outlined" onClick={sync} disabled={status.syncing}>
                    {status.syncing ? t('collaboration.status.syncing') : t('collaboration.popover.syncNow')}
                </Button>
            </Box>
        </Paper>
    );
}

function People({ roles, onChanged, onInvite }: { roles: ClubRole[]; onChanged: () => void; onInvite: () => void }) {
    const { t } = useTranslation();
    const roleName = useRoleName();
    const errorText = useErrorText();
    const scopeNames = useScopeNames();
    const { status, refresh } = useCollaboration();
    const isAdmin = useManagesClub();
    const [devices, setDevices] = useState<ClubDevice[] | null>(null);
    const [requests, setRequests] = useState<ClubJoinRequest[]>([]);
    const [menu, setMenu] = useState<{ anchor: HTMLElement; device: ClubDevice } | null>(null);
    const [removing, setRemoving] = useState<ClubDevice | null>(null);
    const [reason, setReason] = useState<'lost' | 'left' | 'unused'>('lost');
    const [roleFor, setRoleFor] = useState<ClubDevice | null>(null);
    const [newRole, setNewRole] = useState('');
    // The device in `removing` goes only to be invited again with this role.
    const [replaceRole, setReplaceRole] = useState('');
    const [inviteAgain, setInviteAgain] = useState<{ name: string; role: string } | null>(null);
    // The areas in which the person agreed to lose changes of the device in `removing`; one that is added later is not
    // covered. refused: the server asked for it.
    const [acceptedLost, setAcceptedLost] = useState<string[]>([]);
    const [acceptedUnknown, setAcceptedUnknown] = useState<string[]>([]);
    const [refused, setRefused] = useState(false);
    const [syncing, setSyncing] = useState(false);
    // Shown only in the dialog of the device it was started for.
    const [syncResult, setSyncResult] = useState<{ deviceId: string; text: string } | null>(null);
    // roleFor gets a role back only to be removed right after; restored: the devices that have it now.
    const [restoring, setRestoring] = useState(false);
    const [restored, setRestored] = useState(storedRestored);
    const [approving, setApproving] = useState<ClubJoinRequest | null>(null);
    const [error, setError] = useState('');
    const [toast, setToast] = useState('');

    const load = useCallback(() => {
        listDevices().then(setDevices, (e) => setError(errorText(e)));
        if (isAdmin) listRequests().then(setRequests, () => {});
    }, [isAdmin]);

    useEffect(load, [load, status?.pendingRequests]);

    const deviceLabel = (d: ClubDevice) => d.deviceName || t('collaboration.people.unnamedDevice');
    const persons = (devices ?? []).reduce<Record<string, ClubDevice[]>>((acc, d) => {
        (acc[d.person] ??= []).push(d);
        return acc;
    }, {});

    /** Loads the devices again, also for the open dialog. Returns the device, or undefined if it could not be loaded. */
    const reloadDevice = async (deviceId: string): Promise<ClubDevice | undefined> => {
        const now = await listDevices().catch(() => null);
        if (!now) return undefined;
        setDevices(now);
        const device = now.find((d) => d.deviceId === deviceId);
        if (device) setRemoving((shown) => (shown?.deviceId === deviceId ? device : shown));
        return device;
    };
    const openRemove = (d: ClubDevice, replaceWith = '') => {
        setRemoving(d);
        setReplaceRole(replaceWith);
        setReason('lost');
        setAcceptedLost([]);
        setAcceptedUnknown([]);
        setRefused(false);
        setSyncResult(null);
        // What this computer knows changes with every sync.
        void reloadDevice(d.deviceId);
    };
    const openRole = (d: ClubDevice, role: string, restore = false) => {
        setRoleFor(d);
        setNewRole(role);
        setRestoring(restore);
    };

    const restoredBy = (deviceId: string): 'current' | 'older' | undefined => {
        const entries = restored.filter((r) => restoredId(r) === deviceId);
        if (entries.length === 0) return undefined;
        return entries.some(restoredByOlderApp) ? 'older' : 'current';
    };
    const remindToRemove = (deviceId: string, remind: boolean) => {
        const stored = storedRestored();
        const list = stored.filter((r) => restoredId(r) !== deviceId);
        // Another role given now does not undo what an older app made valid.
        const older = stored.some((r) => restoredId(r) === deviceId && restoredByOlderApp(r));
        if (remind) list.push(older ? deviceId : { id: deviceId, newEpoch: true });
        setRestored(list);
        try {
            apppreference.set(RESTORED_KEY, list);
        } catch {
            // Without storage the reminder lasts as long as the page.
        }
    };

    const lostScopes = removing?.formerWriteScopes ?? [];
    const unknownScopes = removing?.unknownScopes ?? [];
    const lossAccepted = lostScopes.every((s) => acceptedLost.includes(s));
    const unknownAccepted = unknownScopes.every((s) => acceptedUnknown.includes(s));
    const loses = lostScopes.length > 0 || unknownScopes.length > 0;

    // The device can be removed meanwhile, and also if this never succeeds.
    const syncForRemoval = async () => {
        if (!removing) return;
        const { deviceId } = removing;
        setSyncing(true);
        setSyncResult(null);
        let error: string | undefined;
        try {
            // A failed sync is answered with a status that says why.
            const st = await syncNow();
            if (st.syncBlocked) error = t('collaboration.errors.SYNC_BLOCKED');
            else if (st.storageError) error = t('collaboration.errors.STORAGE_MISSING');
            else if (st.aclFork) error = t('collaboration.errors.ACL_FORK');
            else error = st.lastError;
        } catch (e) {
            error = errorText(e);
        }
        const device = await reloadDevice(deviceId);
        let text = t(device ? 'collaboration.unknown.still' : 'collaboration.unknown.notReloaded');
        if (error) text = t('collaboration.unknown.syncFailed', { error });
        setSyncResult({ deviceId, text });
        setSyncing(false);
        refresh();
    };

    const doRemove = async () => {
        if (!removing) return;
        try {
            await revokeDevice(removing.deviceId, { acceptedLostScopes: acceptedLost, acceptedUnknownScopes: acceptedUnknown });
            setToast(t('collaboration.people.removed'));
            remindToRemove(removing.deviceId, false);
            if (replaceRole) setInviteAgain({ name: removing.person, role: replaceRole });
            setRemoving(null);
            load();
            refresh();
            onChanged();
        } catch (e) {
            if (e instanceof CollaborationError && e.code === 'REVOKE_LOSES_CHANGES' && (e.loss?.lostScopes?.length || e.loss?.unknownScopes?.length)) {
                // Something changed since the list was loaded: the same dialog again, with what applies now.
                const now = await reloadDevice(removing.deviceId);
                onChanged();
                setRemoving({
                    ...(now ?? removing), formerWriteScopes: e.loss.lostScopes ?? [],
                    unknownScopes: e.loss.unknownScopes ?? [], unreadableScopes: e.loss.unreadableScopes ?? [],
                    stoppedScopes: e.loss.stoppedScopes ?? [],
                });
                setAcceptedLost([]);
                setAcceptedUnknown([]);
                setSyncResult(null);
                setRefused(true);
                return;
            }
            setError(errorText(e));
            setRemoving(null);
        }
    };

    const areasLost = (perm: 'read' | 'write') => {
        if (!roleFor || !newRole) return [];
        const from = roles.find((r) => r.id === roleFor.role)?.permissions;
        const to = roles.find((r) => r.id === newRole)?.permissions;
        if (!from || !to) return [];
        return AREAS.filter((a) => (perm === 'write' ? from[a] === 'write' && to[a] !== 'write' : from[a] !== 'none' && to[a] === 'none'))
            .map((a) => t(`collaboration.areas.${a}`));
    };
    const lostAreas = areasLost('read');
    // The backend refuses this (ROLE_LOSES_WRITE): only removing the device ends its write access.
    const lostWriteAreas = areasLost('write');

    const writes = (d: ClubDevice, a: (typeof AREAS)[number]) => roles.find((r) => r.id === d.role)?.permissions[a] === 'write';

    const doChangeRole = async () => {
        if (!roleFor) return;
        try {
            await changeDeviceRole(roleFor.deviceId, newRole);
            setToast(t('collaboration.people.roleChanged'));
            // Another role than the suggested one may not keep all earlier changes: then nothing is promised.
            if (restoring && coveringRoles(roleFor, roleFor.formerWriteScopes ?? [], roles).some((r) => r.id === newRole)) {
                remindToRemove(roleFor.deviceId, true);
            }
            setRoleFor(null);
            load();
        } catch (e) {
            setError(errorText(e));
            setRoleFor(null);
        }
    };

    if (devices === null) return <CircularProgress size={24} />;

    return (
        <Stack spacing={2}>
            {error && <Alert severity="error" onClose={() => setError('')}>{error}</Alert>}
            {/* Not if its role was reduced again: removing it would lose changes, and the dialog warns about that. */}
            {isAdmin && devices.filter((d) => d.active && !d.me && restoredBy(d.deviceId) && !d.formerWriteScopes?.length).map((d) => (
                <Alert key={d.deviceId} severity="warning">
                    {t(restoredBy(d.deviceId) === 'older' ? 'collaboration.loss.restoredOld' : 'collaboration.loss.restored', { device: deviceLabel(d), name: d.person, role: roleName(d.role) })}
                    <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', mt: 1 }}>
                        <Button color="inherit" size="small" variant="outlined" onClick={() => openRemove(d)}>{t('collaboration.people.removeDevice')}</Button>
                        <Button color="inherit" size="small" onClick={() => remindToRemove(d.deviceId, false)}>{t('collaboration.loss.dismiss')}</Button>
                    </Box>
                </Alert>
            ))}
            {inviteAgain && (
                <Alert severity="info" action={<Button color="inherit" size="small" onClick={onInvite}>{t('collaboration.invite.new')}</Button>}>
                    {t('collaboration.people.replaceInvite', { name: inviteAgain.name, role: roleName(inviteAgain.role) })}
                </Alert>
            )}
            {!isAdmin && !!status?.pendingRequests && <Alert severity="info">{t('collaboration.adminNeeded.requests')}</Alert>}
            {isAdmin && requests.length > 0 && (
                <Paper sx={{ p: 2 }}>
                    <Typography variant="subtitle1" sx={{ fontWeight: 600, mb: 1 }}>{t('collaboration.people.pending')}</Typography>
                    {requests.map((r) => (
                        <Box key={r.deviceId} sx={{ display: 'flex', alignItems: 'center', gap: 1, py: 0.5, flexWrap: 'wrap' }}>
                            <Typography sx={{ flex: 1, minWidth: 160 }}>
                                {t('collaboration.request.wants', { name: r.person })}{r.deviceName ? ` – ${r.deviceName}` : ''}
                            </Typography>
                            {r.role && <Chip size="small" label={roleName(r.role)} />}
                            {r.error && <Chip size="small" color="warning" label={t(`collaboration.request.invalid.${r.error}`, { defaultValue: t('collaboration.request.invalid.default') })} />}
                            {!r.error && r.waiting && <Chip size="small" label={t('collaboration.request.waitingChip')} />}
                            <Button size="small" variant="contained" onClick={() => setApproving(r)}>{t('collaboration.popover.view')}</Button>
                        </Box>
                    ))}
                </Paper>
            )}
            <Paper sx={{ p: 2 }}>
                {Object.entries(persons).map(([person, devs], i) => (
                    <Box key={person}>
                        {i > 0 && <Divider sx={{ my: 1 }} />}
                        <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, flexWrap: 'wrap' }}>
                            <Typography sx={{ fontWeight: 600, flex: 1, minWidth: 140 }}>
                                {person} {devs.some((d) => d.me) && <Typography component="span" color="text.secondary">{t('collaboration.people.me')}</Typography>}
                            </Typography>
                            <Chip size="small" label={roleName(devs.find((d) => d.active)?.role ?? devs[0].role)} />
                        </Box>
                        {devs.map((d) => (
                            <Box key={d.deviceId} sx={{ display: 'flex', alignItems: 'center', gap: 1, pl: 2, minHeight: 40 }}>
                                <Typography sx={{ flex: 1, color: d.active ? 'text.primary' : 'text.disabled' }}>{deviceLabel(d)}</Typography>
                                {!d.active && <Typography variant="body2" color="text.disabled">{t('collaboration.people.inactive')}</Typography>}
                                {isAdmin && d.active && !d.me && (
                                    <IconButton size="small" aria-label={`${person} – ${deviceLabel(d)}`} onClick={(e) => setMenu({ anchor: e.currentTarget, device: d })}>
                                        <MoreVertIcon fontSize="small" />
                                    </IconButton>
                                )}
                            </Box>
                        ))}
                    </Box>
                ))}
                {isAdmin && <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>{t('collaboration.people.ownHint')}</Typography>}
            </Paper>

            <Menu open={!!menu} anchorEl={menu?.anchor} onClose={() => setMenu(null)}>
                <MenuItem onClick={() => { openRole(menu!.device, menu!.device.role); setMenu(null); }}>
                    {t('collaboration.people.changeRole')}
                </MenuItem>
                <MenuItem onClick={() => { openRemove(menu!.device); setMenu(null); }}>
                    {t('collaboration.people.removeDevice')}
                </MenuItem>
            </Menu>

            <Dialog open={!!removing} onClose={() => setRemoving(null)} maxWidth="sm" fullWidth>
                {removing && (
                    <>
                        <DialogTitle>{t('collaboration.people.removeTitle', { device: deviceLabel(removing), name: removing.person })}</DialogTitle>
                        <DialogContent>
                            <Stack spacing={1.5}>
                                {refused && loses && <Alert severity="info">{t('collaboration.loss.refused')}</Alert>}
                                {lostScopes.length > 0 && unknownScopes.length > 0 && <Alert severity="info">{t('collaboration.unknown.both')}</Alert>}
                                {unknownScopes.length > 0 && (
                                    <RevokeUnknownWarning
                                        deviceLabel={deviceLabel(removing)} name={removing.person} unknownScopes={unknownScopes}
                                        unreadableScopes={removing.unreadableScopes ?? []} stoppedScopes={removing.stoppedScopes ?? []}
                                        restored={restoredBy(removing.deviceId)} syncing={syncing}
                                        syncResult={syncResult?.deviceId === removing.deviceId ? syncResult.text : ''} onSync={syncForRemoval}
                                    />
                                )}
                                {lostScopes.length > 0 && (
                                    <RevokeLossWarning
                                        device={removing} deviceLabel={deviceLabel(removing)} lostScopes={lostScopes} roles={roles}
                                        onRestoreRole={(role) => { openRole(removing, role.id, true); setRemoving(null); }}
                                    />
                                )}
                                {replaceRole ? (
                                    <Alert severity="warning">{t('collaboration.people.replaceSynced', { device: deviceLabel(removing) })}</Alert>
                                ) : (
                                    <>
                                        <Typography sx={{ fontWeight: 600 }}>{t('collaboration.people.why')}</Typography>
                                        {(['lost', 'left', 'unused'] as const).map((r) => (
                                            <ChoiceCard key={r} selected={reason === r} onSelect={() => setReason(r)} title={t(`collaboration.people.reasons.${r}`)} />
                                        ))}
                                    </>
                                )}
                                <Box component="ul" sx={{ m: 0, pl: 3 }}>
                                    {[1, 2, 3].map((n) => <li key={n}><Typography>{t(`collaboration.people.consequence${n}`)}</Typography></li>)}
                                </Box>
                                {(writes(removing, 'admin') || lostScopes.includes('admin')) && (
                                    <Alert severity="info">{t('collaboration.people.adminRemoved', { name: removing.person })}</Alert>
                                )}
                                {!replaceRole && reason === 'lost' && <Alert severity="warning">{t('collaboration.people.breach')}</Alert>}
                                {unknownScopes.length > 0 && (
                                    <FormControlLabel
                                        control={<Checkbox checked={unknownAccepted} onChange={(e) => setAcceptedUnknown(e.target.checked ? unknownScopes : [])} />}
                                        label={t('collaboration.unknown.accept', { device: deviceLabel(removing), areas: scopeNames(unknownScopes) })}
                                    />
                                )}
                                {lostScopes.length > 0 && (
                                    <FormControlLabel
                                        control={<Checkbox checked={lossAccepted} onChange={(e) => setAcceptedLost(e.target.checked ? lostScopes : [])} />}
                                        label={t('collaboration.loss.accept', { device: deviceLabel(removing), areas: scopeNames(lostScopes) })}
                                    />
                                )}
                            </Stack>
                        </DialogContent>
                        <DialogActions>
                            <Button onClick={() => setRemoving(null)}>{t('buttons.abort')}</Button>
                            <Button color="error" variant="contained" disabled={!lossAccepted || !unknownAccepted} onClick={doRemove}>
                                {t(loses ? 'collaboration.loss.removeAnyway' : 'collaboration.people.removeDevice')}
                            </Button>
                        </DialogActions>
                    </>
                )}
            </Dialog>

            <Dialog open={!!roleFor} onClose={() => setRoleFor(null)} maxWidth="sm" fullWidth>
                {roleFor && (
                    <>
                        <DialogTitle>{t('collaboration.people.roleTitle', { name: roleFor.person })}</DialogTitle>
                        <DialogContent>
                            <Stack spacing={1}>
                                {roles.map((r) => (
                                    <ChoiceCard key={r.id} selected={newRole === r.id} onSelect={() => setNewRole(r.id)}
                                                title={roleName(r.id)} description={t(`collaboration.roleDesc.${r.id}`, { defaultValue: '' })} />
                                ))}
                                {restoring && <Alert severity="warning">{t('collaboration.loss.beforeRole', { name: roleFor.person, device: deviceLabel(roleFor) })}</Alert>}
                                {lostWriteAreas.length > 0 && !!roleFor.formerWriteScopes?.length && (
                                    <Alert severity="warning">
                                        {t('collaboration.people.earlierRole', { device: deviceLabel(roleFor), areas: scopeNames(roleFor.formerWriteScopes) })}
                                    </Alert>
                                )}
                                {lostWriteAreas.length > 0 ? (
                                    <Alert severity="warning">
                                        <Typography variant="body2">
                                            {t('collaboration.people.roleLosesWrite', { name: roleFor.person, areas: lostWriteAreas.join(', ') })}
                                        </Typography>
                                        <Box component="ol" sx={{ m: 0, mt: 1, pl: 3 }}>
                                            {[1, 2, 3].map((n) => (
                                                <li key={n}>
                                                    <Typography variant="body2">
                                                        {t(`collaboration.people.replaceStep${n}`, { name: roleFor.person, device: deviceLabel(roleFor), role: roleName(newRole) })}
                                                    </Typography>
                                                </li>
                                            ))}
                                        </Box>
                                    </Alert>
                                ) : lostAreas.length > 0 && (
                                    <Alert severity="info">{t('collaboration.people.roleLess', { name: roleFor.person, areas: lostAreas.join(', ') })}</Alert>
                                )}
                            </Stack>
                        </DialogContent>
                        <DialogActions>
                            <Button onClick={() => setRoleFor(null)}>{t('buttons.abort')}</Button>
                            {lostWriteAreas.length > 0 ? (
                                <Button variant="contained" onClick={() => {
                                    openRemove(roleFor, newRole);
                                    setRoleFor(null);
                                }}>{t('collaboration.people.replaceNext')}</Button>
                            ) : (
                                <Button variant="contained" disabled={newRole === roleFor.role} onClick={doChangeRole}>{t('buttons.save')}</Button>
                            )}
                        </DialogActions>
                    </>
                )}
            </Dialog>

            <ApproveRequestDialog
                request={approving}
                onClose={(result) => {
                    if (result === 'approved') setToast(t('collaboration.request.approved', { name: approving?.person }));
                    if (result === 'rejected') setToast(t('collaboration.request.rejected'));
                    setApproving(null);
                    if (result) {
                        load();
                        refresh();
                    }
                }}
            />
            <Snackbar open={!!toast} autoHideDuration={3000} onClose={() => setToast('')} message={toast} />
        </Stack>
    );
}

function Invites({ roles, startNew }: { roles: ClubRole[]; startNew: boolean }) {
    const { t } = useTranslation();
    const roleName = useRoleName();
    const errorText = useErrorText();
    const [invites, setInvites] = useState<ClubInvite[] | null>(null);
    const [wizard, setWizard] = useState(startNew);
    const [error, setError] = useState('');
    const [toast, setToast] = useState('');

    const load = useCallback(() => listInvites().then(setInvites, (e) => setError(errorText(e))), []);
    useEffect(() => { load(); }, [load]);

    if (wizard) {
        return (
            <Paper sx={{ p: 3 }}>
                <InviteWizard roles={roles} onDone={() => { setWizard(false); load(); }} />
            </Paper>
        );
    }

    const state = (i: ClubInvite) => i.usedAt ? 'Used' : new Date(i.expiresAt) < new Date() ? 'Expired' : i.outdated ? 'Outdated' : 'Open';
    const anyOutdated = (invites ?? []).some((i) => state(i) === 'Outdated');

    return (
        <Paper sx={{ p: 3, display: 'flex', flexDirection: 'column', gap: 2 }}>
            <Box sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
                <Typography variant="h6" sx={{ flex: 1 }}>{t('collaboration.invite.open')}</Typography>
                <Button variant="contained" onClick={() => setWizard(true)}>{t('collaboration.invite.new')}</Button>
            </Box>
            {error && <Alert severity="error">{error}</Alert>}
            {anyOutdated && <Alert severity="warning">{t('collaboration.invite.outdatedHint')}</Alert>}
            {invites === null ? <CircularProgress size={24} /> : invites.length === 0 ? (
                <Typography color="text.secondary">{t('collaboration.invite.none')}</Typography>
            ) : (
                <TableContainer>
                    <Table size="small">
                        <TableHead>
                            <TableRow>
                                <TableCell>{t('collaboration.invite.name')}</TableCell>
                                <TableCell>{t('collaboration.invite.role')}</TableCell>
                                <TableCell>{t('collaboration.invite.validUntil')}</TableCell>
                                <TableCell>{t('collaboration.invite.status')}</TableCell>
                                <TableCell />
                            </TableRow>
                        </TableHead>
                        <TableBody>
                            {invites.map((i) => (
                                <TableRow key={i.id}>
                                    <TableCell>{i.person}</TableCell>
                                    <TableCell>{roleName(i.role)}</TableCell>
                                    <TableCell sx={{ fontVariantNumeric: 'tabular-nums' }}>{new Date(i.expiresAt).toLocaleDateString()}</TableCell>
                                    <TableCell>{t(`collaboration.invite.status${state(i)}`)}</TableCell>
                                    <TableCell align="right">
                                        {(state(i) === 'Open' || state(i) === 'Outdated') && (
                                            <Button size="small" onClick={async () => {
                                                try {
                                                    await withdrawInvite(i.id);
                                                    setToast(t('collaboration.invite.withdrawn'));
                                                    load();
                                                } catch (e) {
                                                    setError(errorText(e));
                                                }
                                            }}>{t('collaboration.invite.withdraw')}</Button>
                                        )}
                                    </TableCell>
                                </TableRow>
                            ))}
                        </TableBody>
                    </Table>
                </TableContainer>
            )}
            <Snackbar open={!!toast} autoHideDuration={3000} onClose={() => setToast('')} message={toast} />
        </Paper>
    );
}

/** Settings → Zusammenarbeit (UX §3). */
export default function CollaborationSettings() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { status } = useCollaboration();
    const adminAccount = useIsAdminAccount();
    const managesClub = useManagesClub();
    const lockedText = useLockedText();
    const [params, setParams] = useSearchParams();
    const [roles, setRoles] = useState<ClubRole[]>([]);
    // The copy that stays after an undo that may have failed. Shown also once the club is gone.
    const [undoCopy, setUndoCopy] = useState('');

    const tab = (params.get('tab') as TabId) || 'overview';
    const setTab = (v: TabId) => setParams({ tab: v }, { replace: true });

    const loadRoles = useCallback(() => { listRoles().then(setRoles, () => {}); }, []);
    useEffect(loadRoles, [loadRoles, status?.mode]);

    let body: React.ReactNode;
    if (!status) {
        body = <CircularProgress size={24} />;
    } else if (status.mode === 'local') {
        body = <LocalMode />;
    } else if (status.mode === 'creating') {
        body = <CreationPending onCopyKept={setUndoCopy} onUndone={() => navigate('/collaboration/create')} />;
    } else if (status.locked) {
        body = <Alert severity="warning">{lockedText}</Alert>;
    } else if (status.mode === 'joining') {
        body = <JoiningMode />;
    } else if (status.mode === 'recovering') {
        body = adminAccount ? (
            <Alert severity="warning" action={
                <Button color="inherit" onClick={() => navigate('/collaboration/recover')}>{t('collaboration.setup.recover')}</Button>
            }>
                {t('collaboration.status.recovering')}
            </Alert>
        ) : <Alert severity="warning">{t('collaboration.adminNeeded.recovering')}</Alert>;
    } else if (status.mode === 'revoked') {
        body = <Alert severity="error">{t('collaboration.status.revoked')}</Alert>;
    } else {
        const tabs: TabId[] = managesClub ? ['overview', 'people', 'invites', 'roles', 'emergency'] : ['overview', 'people', 'roles', 'emergency'];
        const current = tabs.includes(tab) ? tab : 'overview';
        body = (
            <Stack spacing={2}>
                <Tabs value={current} onChange={(_, v) => setTab(v)} variant="scrollable" allowScrollButtonsMobile>
                    {tabs.map((id) => (
                        <Tab key={id} value={id} label={
                            id === 'people' && managesClub && status.pendingRequests > 0
                                ? <Box sx={{ display: 'flex', gap: 1, alignItems: 'center' }}>{t(`collaboration.settings.tabs.${id}`)}<Chip size="small" color="warning" label={status.pendingRequests} /></Box>
                                : t(`collaboration.settings.tabs.${id}`)
                        } />
                    ))}
                </Tabs>
                {status.aclBranchLeftAt && (current === 'overview' || current === 'people') && (
                    <AclBranchLeftAlert at={status.aclBranchLeftAt} onDevices={current === 'people' ? undefined : () => setTab('people')} />
                )}
                {current === 'overview' && <Overview roles={roles} />}
                {current === 'people' && (
                    <People roles={roles} onChanged={loadRoles} onInvite={() => setParams({ tab: 'invites', new: '1' }, { replace: true })} />
                )}
                {current === 'invites' && <Invites roles={roles} startNew={params.get('new') === '1'} />}
                {current === 'roles' && (
                    <Paper sx={{ p: 3, display: 'flex', flexDirection: 'column', gap: 2 }}>
                        <Typography variant="h6">{t('collaboration.settings.rolesTitle')}</Typography>
                        <RoleTable roles={roles} highlight={status.role} />
                        <Typography variant="body2" color="text.secondary">{t('collaboration.settings.rolesFixed')}</Typography>
                    </Paper>
                )}
                {current === 'emergency' && (
                    <Paper sx={{ p: 3, display: 'flex', flexDirection: 'column', gap: 2 }}>
                        <Typography variant="h6">{t('collaboration.settings.emergencyTitle')}</Typography>
                        <Typography>{t('collaboration.settings.emergencyText')}</Typography>
                        {adminAccount
                            ? <Box><Button variant="outlined" onClick={() => navigate('/collaboration/recover')}>{t('collaboration.setup.recover')}</Button></Box>
                            : <Typography>{t('collaboration.adminNeeded.kit')}</Typography>}
                    </Paper>
                )}
            </Stack>
        );
    }

    return (
        <Box sx={{ p: { xs: 2, sm: 4 } }}>
            <PageHeader title={t('collaboration.title')} icon={<GroupsIcon fontSize="small" />} />
            {status?.aclFork && (
                <Box sx={{ mb: 2 }}><AclForkAlert fork={status.aclFork} onResolve={() => navigate('/collaboration/recover')} /></Box>
            )}
            {status?.keyWarning && <Box sx={{ mb: 2 }}><KeyWarningAlert warning={status.keyWarning} fork={!!status.aclFork} /></Box>}
            {undoCopy && <Box sx={{ mb: 2 }}><UndoCopyAlert copy={undoCopy} /></Box>}
            {body}
        </Box>
    );
}
