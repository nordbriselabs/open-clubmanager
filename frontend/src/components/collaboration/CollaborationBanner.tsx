import React from 'react';
import { Alert, Button, Stack } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router-dom';
import { useCollaboration } from '../../context/CollaborationContext';
import { useIsAdminAccount, useLockedText } from '../../hooks/useCollaborationAccess';
import AclForkAlert from './AclForkAlert';

/** Shows above every page while this device cannot work normally in its club. Only administrators get buttons to go on. */
export default function CollaborationBanner() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { pathname } = useLocation();
    const { status } = useCollaboration();
    const adminAccount = useIsAdminAccount();
    const lockedText = useLockedText();
    if (!status || pathname.startsWith('/collaboration')) return null;
    const button = (path: string, label: string) => adminAccount
        ? <Button color="inherit" size="small" onClick={() => navigate(path)}>{label}</Button>
        : undefined;
    if (status.mode === 'local') {
        if (!status.joinRejected) return null;
        return (
            <Alert severity="error" sx={{ mb: 2 }} action={button('/collaboration/join', t('collaboration.join.retry'))}>
                {t('collaboration.join.notAdmitted')}
            </Alert>
        );
    }

    if (status.syncBlocked || status.aclFork) {
        return (
            <Stack spacing={1} sx={{ mb: 2 }}>
                {status.mode === 'revoked' && <Alert severity="error">{t('collaboration.status.revoked')}</Alert>}
                {status.syncBlocked && <Alert severity="error">{t('collaboration.status.syncBlocked')}</Alert>}
                {status.aclFork && <AclForkAlert fork={status.aclFork} onResolve={() => navigate('/collaboration/recover')} />}
            </Stack>
        );
    }
    if (status.mode === 'recovering' && !status.locked) {
        return (
            <Alert severity="warning" sx={{ mb: 2 }} action={button('/collaboration/recover', t('collaboration.setup.recover'))}>
                {t(adminAccount ? 'collaboration.status.recovering' : 'collaboration.adminNeeded.recovering')}
            </Alert>
        );
    }
    if (status.mode === 'creating') {
        return (
            <Alert severity="warning" sx={{ mb: 2 }} action={button('/collaboration', t('collaboration.popover.view'))}>
                {t(adminAccount ? 'collaboration.status.creating' : 'collaboration.adminNeeded.creating')}
            </Alert>
        );
    }
    if (status.mode === 'joining' && !status.locked) {
        return (
            <Alert severity="info" sx={{ mb: 2 }} action={button('/collaboration/join', t('collaboration.popover.view'))}>
                {t(adminAccount ? 'collaboration.status.joining' : 'collaboration.adminNeeded.joining')}
            </Alert>
        );
    }
    if (status.mode === 'revoked') return <Alert severity="error" sx={{ mb: 2 }}>{t('collaboration.status.revoked')}</Alert>;
    if (status.locked) return <Alert severity="warning" sx={{ mb: 2 }}>{lockedText}</Alert>;
    return null;
}
