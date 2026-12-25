import React from 'react';
import { Alert, Box, Button, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { KeyWarning } from '../../api/collaboration';
import { useIsAdminAccount } from '../../hooks/useCollaborationAccess';
import { useKeyHolderNames, useScopeNames } from './common';

/**
 * Warns that devices may have keys their role does not allow (docs/sync-protocol.md §9). The server names them to
 * administrators only; other accounts read who can do something about it.
 * `fork`: the recovery kit has to decide first, before any other change is possible.
 */
export default function KeyWarningAlert({ warning, fork, onDevices }: {
    warning: KeyWarning; fork: boolean; onDevices?: () => void;
}) {
    const { t } = useTranslation();
    const adminAccount = useIsAdminAccount();
    const keyHolderNames = useKeyHolderNames();
    const scopeNames = useScopeNames();
    const { holders, uncheckedScopes } = warning;
    if (!adminAccount) return <Alert severity="warning">{t('collaboration.adminNeeded.keys')}</Alert>;
    return (
        <Alert severity="warning">
            {holders.length > 0 && (
                <>
                    <Typography sx={{ fontWeight: 600 }}>{t('collaboration.keyWarning.title')}</Typography>
                    <Box component="ul" sx={{ m: 0, mt: 0.5, pl: 3 }}>
                        {keyHolderNames(holders).map(({ id, text }) => (
                            <li key={id}><Typography variant="body2" sx={{ wordBreak: 'break-word' }}>{text}</Typography></li>
                        ))}
                    </Box>
                    <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.keyWarning.why')}</Typography>
                </>
            )}
            {uncheckedScopes.length > 0 && (
                <Typography variant="body2" sx={{ mt: holders.length > 0 ? 0.5 : 0 }}>
                    {t('collaboration.keyWarning.unchecked', { areas: scopeNames(uncheckedScopes) })}
                </Typography>
            )}
            <Typography variant="body2" sx={{ mt: 0.5 }}>{t(fork ? 'collaboration.keyWarning.fixFork' : 'collaboration.keyWarning.fix')}</Typography>
            {onDevices && !fork && (
                <Button color="inherit" size="small" sx={{ mt: 0.5, ml: -0.5 }} onClick={onDevices}>
                    {t('collaboration.fork.toDevices')}
                </Button>
            )}
        </Alert>
    );
}
