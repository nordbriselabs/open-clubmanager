import { Button, Paper, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';

/**
 * Settings card for printouts. The club name and the rest of the look of
 * the PDFs are set on the page "Druckvorlage" (print template, ADR 0007);
 * this card links there.
 */
export function PrintSettingsCard() {
    const { t } = useTranslation();
    const navigate = useNavigate();

    return (
        <>
            <Typography variant="h6" sx={{ mt: 4, mb: 1 }}>
                {t('settings.print.title')}
            </Typography>
            <Paper sx={{ p: 3, display: 'flex', alignItems: 'center', gap: 2, flexWrap: 'wrap' }}>
                <Typography variant="body2" color="text.secondary" sx={{ flex: 1, minWidth: 220 }}>
                    {t('settings.print.description')}
                </Typography>
                <Button variant="outlined" onClick={() => navigate('/settings/print-template')}>
                    {t('settings.print.open')}
                </Button>
            </Paper>
        </>
    );
}
