import React, { useState } from 'react';
import { Alert, Box, Button, Stack, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { CollaborationError, undoCreateClub } from '../../api/collaboration';
import { useCollaboration } from '../../context/CollaborationContext';
import { useErrorText } from './common';

/**
 * A new club was not confirmed, whether its emergency key was shown or not:
 * explains it, names the folder that stays and undoes it, so that the person can
 * start again. The data of the club stays on the device. If the folder cannot be
 * checked, the person is asked once more.
 */
export default function CreationPending({ onUndone }: { onUndone?: () => void }) {
    const { t } = useTranslation();
    const errorText = useErrorText();
    const { status, refresh } = useCollaboration();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');

    const [unchecked, setUnchecked] = useState(false);

    const undo = async (acceptUncheckedFolder: boolean) => {
        setBusy(true);
        setError('');
        setUnchecked(false);
        try {
            await undoCreateClub(acceptUncheckedFolder);
            await refresh();
            onUndone?.();
        } catch (e) {
            if (e instanceof CollaborationError && e.code === 'UNFINISHED_FOLDER_UNCHECKED') setUnchecked(true);
            else setError(errorText(e));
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
                    <Typography variant="body2">{t('collaboration.creating.oldKey')}</Typography>
                    <Typography variant="body2" sx={{ wordBreak: 'break-word' }}>
                        {status?.storagePath
                            ? t('collaboration.creating.folder', { path: status.storagePath })
                            : t('collaboration.creating.folderUnknown', { name: status?.clubName })}
                    </Typography>
                </Stack>
            </Alert>
            {error && <Alert severity="error">{error}</Alert>}
            {unchecked && <Alert severity="warning">{t('collaboration.creating.unchecked')}</Alert>}
            <Box sx={{ display: 'flex', justifyContent: 'flex-end', gap: 1, flexWrap: 'wrap' }}>
                {unchecked && (
                    <Button id="collab-undo-create-anyway" color="warning" onClick={() => undo(true)} disabled={busy}>
                        {t('collaboration.creating.undoAnyway')}
                    </Button>
                )}
                <Button id="collab-undo-create" variant="contained" onClick={() => undo(false)} disabled={busy}>
                    {unchecked ? t('collaboration.creating.checkAgain') : t('collaboration.creating.undo')}
                </Button>
            </Box>
        </Stack>
    );
}
