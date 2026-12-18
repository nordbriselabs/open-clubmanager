import { useState } from 'react';
import { Box, Button, Paper, TextField, Typography } from '@mui/material';
import { Download } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import { useNotification } from '../../context/NotificationContext';
import { downloadCensusReport, ReportFormat } from '../../api/reports';

// Same limits as the server (minCensusYear, maxCensusYear).
const MIN_YEAR = 1900;
const MAX_YEAR = 2999;

function errorKey(e: unknown): string {
    const status = isAxiosError(e) ? e.response?.status : undefined;
    switch (status) {
        case 403: return 'reports.forbidden';
        case 400: return 'reports.badRequest';
        default: return 'reports.exportFailed';
    }
}

/** The membership census: members on 1 January of a year, independent of the period above. */
export default function CensusReportCard() {
    const { t, i18n } = useTranslation();
    const { addNotification } = useNotification();
    const [year, setYear] = useState(String(new Date().getFullYear()));
    const parsed = /^\d{4}$/.test(year) ? Number(year) : NaN;
    const valid = parsed >= MIN_YEAR && parsed <= MAX_YEAR;
    const referenceDate = valid
        ? new Intl.DateTimeFormat(i18n.language, { dateStyle: 'medium', timeZone: 'UTC' }).format(Date.UTC(parsed, 0, 1))
        : '';
    const download = (format: ReportFormat) =>
        downloadCensusReport(parsed, format, i18n.language).catch((e: unknown) => addNotification(t(errorKey(e))));
    return (
        <Paper variant="outlined" sx={{ p: 2 }}>
            <Typography variant="h6">{t('reports.census.title')}</Typography>
            <Typography variant="body2" color="text.secondary" mb={2}>{t('reports.census.description')}</Typography>
            <TextField size="small" type="number" label={t('reports.census.year')} value={year}
                       onChange={(e) => setYear(e.target.value)} error={!valid}
                       helperText={valid ? t('reports.census.referenceDate', { date: referenceDate }) : t('reports.census.invalidYear')}
                       slotProps={{ htmlInput: { min: MIN_YEAR, max: MAX_YEAR } }} sx={{ mb: 2, width: 200 }} />
            <Box display="flex" gap={1}>
                <Button variant="outlined" startIcon={<Download />} disabled={!valid} onClick={() => download('pdf')}>PDF</Button>
                <Button variant="outlined" startIcon={<Download />} disabled={!valid} onClick={() => download('csv')}>CSV</Button>
            </Box>
        </Paper>
    );
}
