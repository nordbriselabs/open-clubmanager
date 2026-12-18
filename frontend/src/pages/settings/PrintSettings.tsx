import { useEffect, useState } from 'react';
import { Button, Paper, TextField, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import { getPrintClubName, PRINT_CLUB_NAME_MAX_LENGTH, savePrintClubName } from '../../api/settings';
import { useAuth } from '../../context/AuthContext';
import { useNotification } from '../../context/NotificationContext';

/**
 * Settings card for printouts: the club name that report PDFs print at the
 * top of each page. It is stored on this device only and not synchronised.
 * It applies to everyone who prints on this device, so only administrators
 * may change it (the server checks this too); other roles see it read-only.
 */
export function PrintSettingsCard() {
    const { t } = useTranslation();
    const { addNotification } = useNotification();
    const { appRole } = useAuth();
    const editable = appRole === 'ADMIN';
    const [clubName, setClubName] = useState('');
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        getPrintClubName()
            .then(setClubName)
            .catch(() => addNotification(t('settings.print.loadFailed')));
    }, [addNotification, t]);

    const save = async () => {
        setSaving(true);
        try {
            setClubName(await savePrintClubName(clubName));
            addNotification(t('settings.print.saved'));
        } catch (e) {
            const msg = isAxiosError(e) ? e.response?.data?.error : undefined;
            addNotification(t('settings.print.saveFailed', { reason: msg ?? '' }));
        } finally {
            setSaving(false);
        }
    };

    return (
        <>
            <Typography variant="h6" sx={{ mt: 4, mb: 1 }}>
                {t('settings.print.title')}
            </Typography>
            <Paper sx={{ p: 3 }}>
                <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                    {t('settings.print.description')}
                </Typography>
                <TextField
                    fullWidth
                    label={t('settings.print.clubName')}
                    value={clubName}
                    onChange={(e) => setClubName(e.target.value)}
                    disabled={!editable}
                    helperText={editable ? t('settings.print.clubNameHelp') : t('settings.print.adminOnly')}
                    slotProps={{ htmlInput: { maxLength: PRINT_CLUB_NAME_MAX_LENGTH } }}
                />
                {editable && (
                    <Button variant="contained" sx={{ mt: 2 }} onClick={save} disabled={saving}>
                        {t('buttons.save')}
                    </Button>
                )}
            </Paper>
        </>
    );
}
