import React from 'react';
import { Alert, Button, Stack } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router-dom';
import { useCollaboration } from '../../context/CollaborationContext';
import AclForkAlert from './AclForkAlert';

/** Shows above every page while this device cannot work normally in its club. */
export default function CollaborationBanner() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { pathname } = useLocation();
    const { status } = useCollaboration();
    if (!status || pathname.startsWith('/collaboration')) return null;
    if (status.mode === 'local') {
        if (!status.joinRejected) return null;
        return (
            <Alert severity="error" sx={{ mb: 2 }}
                   action={<Button color="inherit" size="small" onClick={() => navigate('/collaboration/join')}>{t('collaboration.join.retry')}</Button>}>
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
            <Alert severity="warning" sx={{ mb: 2 }}
                   action={<Button color="inherit" size="small" onClick={() => navigate('/collaboration/recover')}>{t('collaboration.setup.recover')}</Button>}>
                {t('collaboration.status.recovering')}
            </Alert>
        );
    }
    if (status.mode === 'creating') {
        return (
            <Alert severity="warning" sx={{ mb: 2 }}
                   action={<Button color="inherit" size="small" onClick={() => navigate('/collaboration')}>{t('collaboration.popover.view')}</Button>}>
                {t('collaboration.status.creating')}
            </Alert>
        );
    }
    if (status.mode === 'joining') {
        return (
            <Alert severity="info" sx={{ mb: 2 }}
                   action={<Button color="inherit" size="small" onClick={() => navigate('/collaboration/join')}>{t('collaboration.popover.view')}</Button>}>
                {t('collaboration.status.joining')}
            </Alert>
        );
    }
    if (status.mode === 'revoked') return <Alert severity="error" sx={{ mb: 2 }}>{t('collaboration.status.revoked')}</Alert>;
    if (status.locked) return <Alert severity="warning" sx={{ mb: 2 }}>{t('collaboration.status.locked')}</Alert>;
    return null;
}
