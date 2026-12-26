import React, { useState } from 'react';
import { Alert, Box, Button, IconButton, Popover, Stack, Tooltip, Typography } from '@mui/material';
import CloudDoneOutlinedIcon from '@mui/icons-material/CloudDoneOutlined';
import CloudOffOutlinedIcon from '@mui/icons-material/CloudOffOutlined';
import CloudSyncOutlinedIcon from '@mui/icons-material/CloudSyncOutlined';
import ReportProblemOutlinedIcon from '@mui/icons-material/ReportProblemOutlined';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { CollaborationStatus, purgeWarnings } from '../../api/collaboration';
import { useCollaboration } from '../../context/CollaborationContext';
import { useIsAdminAccount, useLockedText, useManagesClub } from '../../hooks/useCollaborationAccess';
import AclForkAlert, { AclBranchLeftAlert } from '../collaboration/AclForkAlert';
import KeyWarningAlert from '../collaboration/KeyWarningAlert';
import { useScopeNames } from '../collaboration/common';

type State = 'ok' | 'syncing' | 'offline' | 'attention';

/** Number of devices with a security warning about change files that do not count (admin devices only). */
function voidWarningDevices(st: CollaborationStatus): number {
    return new Set((st.voidRuns ?? []).filter((r) => r.warning).map((r) => r.deviceId)).size;
}

export function syncState(st: CollaborationStatus): State {
    if (st.syncing) return 'syncing';
    if (st.locked || st.aclFork || st.mode === 'revoked' || st.mode === 'recovering' || st.mode === 'creating' || st.conflicts > 0 || st.pendingRequests > 0 || st.lostChanges > 0 || st.badKeys > 0 || st.quarantinedStreams > 0
        || (st.missingOwnKeys ?? []).length > 0 || voidWarningDevices(st) > 0 || purgeWarnings(st.purges, st.isAdmin) > 0) {
        return 'attention';
    }
    if (st.storageError || st.lastError) return 'offline';
    // After the outage: this warning can stay for long and must not hide one.
    if (st.keyWarning) return 'attention';
    return 'ok';
}

const icons: Record<State, React.ReactElement> = {
    ok: <CloudDoneOutlinedIcon fontSize="small" />,
    syncing: <CloudSyncOutlinedIcon fontSize="small" />,
    offline: <CloudOffOutlinedIcon fontSize="small" />,
    attention: <ReportProblemOutlinedIcon fontSize="small" />,
};

/** Header icon with the sync state and a popover with details and "Sync now" (UX F7). Hidden in local mode and while a club is being set up. */
export default function SyncStatusButton() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { status, sync, settingUp } = useCollaboration();
    const adminAccount = useIsAdminAccount();
    const managesClub = useManagesClub();
    const lockedText = useLockedText();
    const scopeNames = useScopeNames();
    const [anchor, setAnchor] = useState<HTMLElement | null>(null);

    if (!status || status.mode === 'local' || (status.mode === 'creating' && settingUp)) return null;

    const state = syncState(status);
    const voidCount = voidWarningDevices(status);
    const missingKeys = status.missingOwnKeys ?? [];
    const purgeCount = status.purges?.length ?? 0;
    const purgeWarningCount = purgeWarnings(status.purges, status.isAdmin);
    const time = status.lastSync ? new Date(status.lastSync).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : '';
    const tooltip =
        state === 'syncing' ? t('collaboration.status.syncing')
        : state === 'attention' ? t('collaboration.status.attention')
        : state === 'offline' ? t('collaboration.status.offline', { count: status.pendingChanges })
        : status.lastSync ? t('collaboration.status.upToDate', { time }) : t('collaboration.status.neverSynced');

    const go = (path: string) => {
        setAnchor(null);
        navigate(path);
    };
    // For what only an administrator can go on with; the text tells the others.
    const adminButton = (path: string) => adminAccount
        ? <Button size="small" color="inherit" onClick={() => go(path)}>{t('collaboration.popover.view')}</Button>
        : undefined;

    return (
        <>
            <Tooltip title={tooltip}>
                <IconButton
                    color={state === 'attention' ? 'warning' : 'inherit'}
                    size="small"
                    aria-label={tooltip}
                    onClick={(e) => setAnchor(e.currentTarget)}
                    sx={state === 'syncing' ? {
                        '@keyframes ocmspin': { to: { transform: 'rotate(360deg)' } },
                        '& svg': { animation: 'ocmspin 1.2s linear infinite' },
                        '@media (prefers-reduced-motion: reduce)': { '& svg': { animation: 'none' } },
                    } : undefined}
                >
                    {icons[state]}
                </IconButton>
            </Tooltip>
            <Popover
                open={!!anchor}
                anchorEl={anchor}
                onClose={() => setAnchor(null)}
                anchorOrigin={{ vertical: 'bottom', horizontal: 'right' }}
                transformOrigin={{ vertical: 'top', horizontal: 'right' }}
            >
                <Stack spacing={1.25} sx={{ p: 2, width: 340, maxWidth: '100vw' }}>
                    <Typography variant="subtitle1" sx={{ fontWeight: 700 }}>{t('collaboration.title')}</Typography>
                    {status.aclFork && <AclForkAlert fork={status.aclFork} onResolve={() => go('/collaboration/recover')} />}
                    {status.locked && <Alert severity="warning">{lockedText}</Alert>}
                    {status.mode === 'revoked' && <Alert severity="error">{t('collaboration.status.revoked')}</Alert>}
                    {status.mode === 'recovering' && !status.locked && (
                        <Alert severity="warning" action={adminButton('/collaboration/recover')}>
                            {t(adminAccount ? 'collaboration.status.recovering' : 'collaboration.adminNeeded.recovering')}
                        </Alert>
                    )}
                    {status.mode === 'creating' && (
                        <Alert severity="warning" action={adminButton('/collaboration')}>
                            {t(adminAccount ? 'collaboration.status.creating' : 'collaboration.adminNeeded.creating')}
                        </Alert>
                    )}
                    {status.mode === 'joining' && !status.locked && (
                        <Alert severity="info" action={adminButton('/collaboration/join')}>
                            {t(adminAccount ? 'collaboration.status.joining' : 'collaboration.adminNeeded.joining')}
                        </Alert>
                    )}
                    {!status.locked && status.mode !== 'recovering' && status.mode !== 'creating' && (
                        <>
                            <Typography variant="body2">
                                {status.syncing ? t('collaboration.status.syncing')
                                    : t('collaboration.popover.lastSync', { time: status.lastSync ? new Date(status.lastSync).toLocaleString() : t('collaboration.settings.never') })}
                            </Typography>
                            {status.storagePath && (
                                <Typography variant="body2" color="text.secondary" sx={{ wordBreak: 'break-all' }}>
                                    {t('collaboration.popover.storage', { path: status.storagePath })}
                                </Typography>
                            )}
                            <Typography variant="body2" color="text.secondary">
                                {t('collaboration.popover.pending', { count: status.pendingChanges })}
                            </Typography>
                        </>
                    )}
                    {/* During a fork the last error only repeats it, as a technical text. */}
                    {(status.storageError || (status.lastError && !status.aclFork)) && (
                        <Alert severity="warning">
                            {status.storageError ? t('collaboration.errors.STORAGE_MISSING') : t('collaboration.popover.error', { error: status.lastError })}
                        </Alert>
                    )}
                    {status.keyWarning && <KeyWarningAlert warning={status.keyWarning} fork={!!status.aclFork} onDevices={() => go('/collaboration?tab=people')} />}
                    {status.pendingRequests > 0 && !managesClub && <Alert severity="info">{t('collaboration.adminNeeded.requests')}</Alert>}
                    {status.pendingRequests > 0 && managesClub && (
                        <Alert severity="info" action={<Button size="small" onClick={() => go('/collaboration?tab=people')}>{t('collaboration.popover.view')}</Button>}>
                            {t('collaboration.popover.requests', { count: status.pendingRequests })}
                        </Alert>
                    )}
                    {status.conflicts > 0 && (
                        <Alert severity="warning" action={<Button size="small" onClick={() => go('/collaboration/conflicts')}>{t('collaboration.popover.view')}</Button>}>
                            {t('collaboration.popover.conflicts', { count: status.conflicts })}
                        </Alert>
                    )}
                    {status.aclBranchLeftAt && <AclBranchLeftAlert at={status.aclBranchLeftAt} onDevices={() => go('/collaboration?tab=people')} />}
                    {status.lostChanges > 0 && <Alert severity="warning">{t('collaboration.popover.lostChanges')}</Alert>}
                    {status.badKeys > 0 && <Alert severity="error">{t('collaboration.popover.badKeys')}</Alert>}
                    {missingKeys.length > 0 && (
                        <Alert severity="warning" sx={{ wordBreak: 'break-word' }}>
                            {t('collaboration.popover.missingOwnKeys', {
                                areas: scopeNames([...new Set(missingKeys.map((k) => k.scope))]),
                                folders: missingKeys.map((k) => k.folder).join(', '),
                            })}
                        </Alert>
                    )}
                    {status.quarantinedStreams > 0 && <Alert severity="error">{t('collaboration.popover.quarantined', { count: status.quarantinedStreams })}</Alert>}
                    {voidCount > 0 && <Alert severity="error">{t('collaboration.popover.voidWarnings', { count: voidCount })}</Alert>}
                    {status.clockWarnings > 0 && <Alert severity="warning">{t('collaboration.popover.clockWarnings', { count: status.clockWarnings })}</Alert>}
                    {purgeWarningCount > 0 ? (
                        <Alert severity="error" action={<Button size="small" color="inherit" onClick={() => go('/collaboration/purges')}>{t('collaboration.popover.view')}</Button>}>
                            {t('collaboration.popover.purgeWarnings', { count: purgeWarningCount })}
                        </Alert>
                    ) : purgeCount > 0 && (
                        <Box sx={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 1 }}>
                            <Typography variant="body2" color="text.secondary">{t('collaboration.popover.purges', { count: purgeCount })}</Typography>
                            <Button size="small" onClick={() => go('/collaboration/purges')}>{t('collaboration.popover.view')}</Button>
                        </Box>
                    )}
                    <Box sx={{ display: 'flex', gap: 1, justifyContent: 'space-between', alignItems: 'center' }}>
                        <Button size="small" onClick={() => go('/collaboration')}>{t('collaboration.popover.settings')}</Button>
                        <Button variant="contained" size="small" onClick={sync} disabled={status.syncing || status.locked || status.mode === 'recovering' || status.mode === 'creating'}>
                            {t('collaboration.popover.syncNow')}
                        </Button>
                    </Box>
                    <Typography variant="caption" color="text.secondary">{t('collaboration.popover.folderHint')}</Typography>
                </Stack>
            </Popover>
        </>
    );
}
