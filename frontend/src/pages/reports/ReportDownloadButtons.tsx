import { Box, Button } from '@mui/material';
import { Download } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import { ReportFormat } from '../../api/reports';

interface Props {
    disabled?: boolean;
    onDownload: (format: ReportFormat) => void;
}

/** The download buttons every report offers: PDF to print, CSV and Excel (XLSX) for a spreadsheet. */
export default function ReportDownloadButtons({ disabled = false, onDownload }: Props) {
    const { t } = useTranslation();
    return (
        <Box display="flex" gap={1} flexWrap="wrap">
            <Button variant="outlined" startIcon={<Download />} disabled={disabled} onClick={() => onDownload('pdf')}>PDF</Button>
            <Button variant="outlined" startIcon={<Download />} disabled={disabled} onClick={() => onDownload('csv')}>CSV</Button>
            <Button variant="outlined" startIcon={<Download />} disabled={disabled} onClick={() => onDownload('xlsx')}>
                {t('reports.excel')}
            </Button>
        </Box>
    );
}
