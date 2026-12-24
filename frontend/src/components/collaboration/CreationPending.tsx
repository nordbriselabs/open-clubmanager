import React, { useState } from 'react';
import { Alert, Box, Button, Stack, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { undoCreateClub } from '../../api/collaboration';
import { useCollaboration } from '../../context/CollaborationContext';
import { useErrorText } from './common';

/**
 * Creating a club was interrupted before its emergency key was shown: explains
 * it, names the folder that stays and undoes it, so that the person can start
 * again. The data of the club stays on the device.
 */
export default function CreationPending({ onUndone }: { onUndone?: () => void }) {
    const { t } = useTranslation();
    const errorText = useErrorText();
    const { status, refresh } = useCollaboration();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');

    const undo = async () => {
        setBusy(true);
        setError('');
        try {
            await undoCreateClub();
            await refresh();
            onUndone?.();
        } catch (e) {
            setError(errorText(e));
            await refresh();
        } finally {
            setBusy(false);
        }
    };

    return (
        <Stack spacing={2}>
            <Alert severity="warning">
                <Stack spacing={1}>
                    <Typography variant="body2">{t('collaboration.creating.text')}</Typography>
                    <Typography variant="body2" sx={{ wordBreak: 'break-word' }}>
                        {status?.storagePath
                            ? t('collaboration.creating.folder', { path: status.storagePath })
                            : t('collaboration.creating.folderUnknown', { name: status?.clubName })}
                    </Typography>
                </Stack>
            </Alert>
            {error && <Alert severity="error">{error}</Alert>}
            <Box sx={{ display: 'flex', justifyContent: 'flex-end' }}>
                <Button id="collab-undo-create" variant="contained" onClick={undo} disabled={busy}>{t('collaboration.creating.undo')}</Button>
            </Box>
        </Stack>
    );
}
