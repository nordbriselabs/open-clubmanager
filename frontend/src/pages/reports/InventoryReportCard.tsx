import { Paper, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import { useNotification } from '../../context/NotificationContext';
import { downloadInventoryReport, ReportFormat } from '../../api/reports';
import ReportDownloadButtons from './ReportDownloadButtons';

function errorKey(e: unknown): string {
    const status = isAxiosError(e) ? e.response?.status : undefined;
    return status === 403 ? 'reports.forbidden' : 'reports.exportFailed';
}

/** The inventory list: today's state, independent of the period above. */
export default function InventoryReportCard() {
    const { t, i18n } = useTranslation();
    const { addNotification } = useNotification();
    const download = (format: ReportFormat) =>
        downloadInventoryReport(format, i18n.language).catch((e: unknown) => addNotification(t(errorKey(e))));
    return (
        <Paper variant="outlined" sx={{ p: 2 }}>
            <Typography variant="h6">{t('reports.inventory.title')}</Typography>
            <Typography variant="body2" color="text.secondary" mb={2}>{t('reports.inventory.description')}</Typography>
            <ReportDownloadButtons onDownload={download} />
        </Paper>
    );
}
