import React from 'react';
import { Alert, Button, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { AccessListFork } from '../../api/collaboration';
import { useIsAdminAccount } from '../../hooks/useCollaborationAccess';

/**
 * Warns while competing versions of the access list stop the data exchange
 * (docs/sync-protocol.md §8.3). `onResolve` opens the recovery dialog; other
 * accounts than administrators read who can do that instead.
 * `withoutClub`: this device is not in the club yet, so it has no changes to
 * keep for it; its local data may even be replaced.
 */
export default function AclForkAlert({ fork, onResolve, withoutClub }: {
    fork: AccessListFork; onResolve?: () => void; withoutClub?: boolean;
}) {
    const { t } = useTranslation();
    const adminAccount = useIsAdminAccount();
    return (
        <Alert severity="error">
            <Typography sx={{ fontWeight: 600 }}>{t('collaboration.fork.title')}</Typography>
            <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.fork.what')}</Typography>
            {!withoutClub && <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.fork.kept')}</Typography>}
            <Typography variant="body2" sx={{ mt: 0.5 }}>{t(fork.rootConflict ? 'collaboration.fork.kitAgain' : 'collaboration.fork.kitOnly')}</Typography>
            {onResolve && (adminAccount ? (
                <Button color="inherit" variant="outlined" size="small" sx={{ mt: 1 }} onClick={onResolve}>
                    {t('collaboration.fork.resolve')}
                </Button>
            ) : (
                <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.adminNeeded.kit')}</Typography>
            ))}
        </Alert>
    );
}

/** Explains that the recovery kit chose another version than this device had followed. */
export function AclBranchLeftAlert({ at, onDevices }: { at: string; onDevices?: () => void }) {
    const { t } = useTranslation();
    return (
        <Alert severity="warning">
            <Typography variant="body2">{t('collaboration.fork.left', { time: new Date(at).toLocaleString() })}</Typography>
            {onDevices && (
                <Button color="inherit" size="small" sx={{ mt: 0.5, ml: -0.5 }} onClick={onDevices}>
                    {t('collaboration.fork.toDevices')}
                </Button>
            )}
        </Alert>
    );
}
