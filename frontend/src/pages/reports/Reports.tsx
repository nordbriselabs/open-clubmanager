import { useEffect, useMemo, useState } from 'react';
import {
    Alert,
    Box,
    Button,
    Checkbox,
    FormControlLabel,
    FormGroup,
    FormLabel,
    ListSubheader,
    MenuItem,
    Paper,
    TextField,
    Typography,
} from '@mui/material';
import { Download, SummarizeOutlined } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import PageHeader from '../../components/common/PageHeader';
import { useAuth } from '../../context/AuthContext';
import { usePermission } from '../../context/CollaborationContext';
import { useNotification } from '../../context/NotificationContext';
import { fetchGroups } from '../../api/groups';
import { fetchSections } from '../../api/sections';
import { NamedRef } from '../../api/events';
import CensusReportCard from './CensusReportCard';
import InventoryReportCard from './InventoryReportCard';
import {
    downloadCashReport,
    downloadMemberList,
    downloadOutstandingFees,
    MEMBER_COLUMNS,
    MEMBER_STATUSES,
    MemberColumn,
    MemberStatus,
    ReportFormat,
} from '../../api/reports';

const DEFAULT_COLUMNS: MemberColumn[] = ['number', 'name', 'entryDate', 'groups'];

// Same limit as the server (maxReportRangeDays).
const MAX_RANGE_DAYS = 3660;
const DAY_MS = 24 * 60 * 60 * 1000;

function rangeDays(from: string, to: string): number {
    return (Date.parse(to) - Date.parse(from)) / DAY_MS;
}

// reportErrorKey maps the server's answer to a message; the server checks the
// role and the data areas again, so a 403 can happen despite the UI.
function reportErrorKey(e: unknown): string {
    const status = isAxiosError(e) ? e.response?.status : undefined;
    switch (status) {
        case 403: return 'reports.forbidden';
        case 400: return 'reports.badRequest';
        default: return 'reports.exportFailed';
    }
}

export default function Reports() {
    const { t } = useTranslation();
    const { appRole } = useAuth();
    const financeArea = usePermission('finance');
    // The server checks the same: the device must be allowed to see the inventory.
    const canViewInventory = usePermission('inventory') !== 'none';
    const canViewFinance = (appRole === 'ADMIN' || appRole === 'TREASURER') && financeArea !== 'none';
    const year = new Date().getFullYear();
    const [from, setFrom] = useState(`${year}-01-01`);
    const [to, setTo] = useState(`${year}-12-31`);
    const ordered = from !== '' && to !== '' && from <= to;
    const tooLong = ordered && rangeDays(from, to) > MAX_RANGE_DAYS;
    const valid = ordered && !tooLong;
    const periodError = tooLong ? t('reports.periodTooLong', { days: MAX_RANGE_DAYS }) : t('reports.invalidPeriod');

    return (
        <Box p={3}>
            <PageHeader title={t('reports.title')} subtitle={t('reports.subtitle')} icon={<SummarizeOutlined fontSize="small" />} />
            <Box display="flex" gap={2} flexWrap="wrap" mb={2}>
                <TextField size="small" type="date" label={t('reports.from')} value={from} onChange={(e) => setFrom(e.target.value)}
                           error={!valid} helperText={valid ? undefined : periodError} slotProps={{ inputLabel: { shrink: true } }} />
                <TextField size="small" type="date" label={t('reports.to')} value={to} onChange={(e) => setTo(e.target.value)}
                           error={!valid} slotProps={{ inputLabel: { shrink: true } }} />
            </Box>
            <Box display="flex" flexDirection="column" gap={2}>
                <MemberListCard from={from} to={to} valid={valid} />
                {canViewFinance && <CashReportCard from={from} to={to} valid={valid} />}
                {canViewFinance && <OutstandingFeesCard from={from} to={to} valid={valid} />}
            </Box>
            <Box mt={2}>
                <CensusReportCard />
            </Box>
            {canViewInventory && (
                <Box mt={2}>
                    <InventoryReportCard />
                </Box>
            )}
        </Box>
    );
}

function DownloadButtons({ disabled, onDownload }: { disabled: boolean; onDownload: (format: ReportFormat) => void }) {
    return (
        <Box display="flex" gap={1}>
            <Button variant="outlined" startIcon={<Download />} disabled={disabled} onClick={() => onDownload('pdf')}>PDF</Button>
            <Button variant="outlined" startIcon={<Download />} disabled={disabled} onClick={() => onDownload('csv')}>CSV</Button>
        </Box>
    );
}

interface PeriodProps {
    from: string;
    to: string;
    valid: boolean;
}

function MemberListCard({ from, to, valid }: PeriodProps) {
    const { t, i18n } = useTranslation();
    const { appRole } = useAuth();
    const { addNotification } = useNotification();
    const contactArea = usePermission('membersContact');
    const bankArea = usePermission('membersBank');
    const [status, setStatus] = useState<MemberStatus>('active');
    const [audience, setAudience] = useState('');
    const [columns, setColumns] = useState<MemberColumn[]>(DEFAULT_COLUMNS);
    const [groups, setGroups] = useState<NamedRef[]>([]);
    const [sections, setSections] = useState<NamedRef[]>([]);

    useEffect(() => {
        fetchGroups().then(setGroups).catch(() => undefined);
        fetchSections().then(setSections).catch(() => undefined);
    }, []);

    // Bank data only for finance roles, like on the server.
    const available = useMemo(() => MEMBER_COLUMNS.filter((c) =>
        c.area === 'membersCore'
        || (c.area === 'membersContact' && contactArea !== 'none')
        || (c.area === 'membersBank' && bankArea !== 'none' && (appRole === 'ADMIN' || appRole === 'TREASURER'))), [contactArea, bankArea, appRole]);
    const chosen = columns.filter((c) => available.some((a) => a.key === c));

    const toggle = (key: MemberColumn) =>
        setColumns((prev) => (prev.includes(key) ? prev.filter((c) => c !== key)
            : MEMBER_COLUMNS.map((c) => c.key).filter((c) => c === key || prev.includes(c))));

    const download = (format: ReportFormat) => {
        const [kind, id] = audience.split(':');
        downloadMemberList({
            from, to, status, columns: chosen,
            groupId: kind === 'group' ? id : undefined,
            sectionId: kind === 'section' ? id : undefined,
        }, format, i18n.language).catch((e: unknown) => addNotification(t(reportErrorKey(e))));
    };

    return (
        <Paper variant="outlined" sx={{ p: 2 }}>
            <Typography variant="h6">{t('reports.members.title')}</Typography>
            <Typography variant="body2" color="text.secondary" mb={2}>{t('reports.members.description')}</Typography>
            <Box display="flex" gap={2} flexWrap="wrap" mb={2}>
                <TextField select size="small" label={t('reports.members.status')} value={status}
                           onChange={(e) => setStatus(e.target.value as MemberStatus)} sx={{ minWidth: 240 }}>
                    {MEMBER_STATUSES.map((s) => <MenuItem key={s} value={s}>{t(`reports.members.statuses.${s}`)}</MenuItem>)}
                </TextField>
                <TextField select size="small" label={t('reports.members.filter')} value={audience}
                           onChange={(e) => setAudience(e.target.value)} sx={{ minWidth: 240 }}>
                    <MenuItem value="">{t('reports.members.allMembers')}</MenuItem>
                    {groups.length > 0 && <ListSubheader>{t('reports.members.groups')}</ListSubheader>}
                    {groups.map((g) => <MenuItem key={g.id} value={`group:${g.id}`}>{g.name}</MenuItem>)}
                    {sections.length > 0 && <ListSubheader>{t('reports.members.sections')}</ListSubheader>}
                    {sections.map((s) => <MenuItem key={s.id} value={`section:${s.id}`}>{s.name}</MenuItem>)}
                </TextField>
            </Box>
            <FormLabel component="legend">{t('reports.members.columnsLabel')}</FormLabel>
            <FormGroup row sx={{ mb: 1 }}>
                {available.map((c) => (
                    <FormControlLabel key={c.key} label={t(`reports.members.columns.${c.key}`)}
                                      control={<Checkbox size="small" checked={chosen.includes(c.key)} onChange={() => toggle(c.key)} />} />
                ))}
            </FormGroup>
            {available.length < MEMBER_COLUMNS.length && (
                <Typography variant="body2" color="text.secondary" mb={1}>{t('reports.members.hiddenColumns')}</Typography>
            )}
            {chosen.length === 0 && <Alert severity="info" sx={{ mb: 1 }}>{t('reports.noColumns')}</Alert>}
            <DownloadButtons disabled={!valid || chosen.length === 0} onDownload={download} />
        </Paper>
    );
}

function CashReportCard({ from, to, valid }: PeriodProps) {
    const { t, i18n } = useTranslation();
    const { addNotification } = useNotification();
    const download = (format: ReportFormat) =>
        downloadCashReport(from, to, format, i18n.language).catch((e: unknown) => addNotification(t(reportErrorKey(e))));
    return (
        <Paper variant="outlined" sx={{ p: 2 }}>
            <Typography variant="h6">{t('reports.cash.title')}</Typography>
            <Typography variant="body2" color="text.secondary" mb={2}>{t('reports.cash.description')}</Typography>
            <DownloadButtons disabled={!valid} onDownload={download} />
        </Paper>
    );
}

function OutstandingFeesCard({ from, to, valid }: PeriodProps) {
    const { t, i18n } = useTranslation();
    const { addNotification } = useNotification();
    const download = (format: ReportFormat) =>
        downloadOutstandingFees(from, to, format, i18n.language).catch((e: unknown) => addNotification(t(reportErrorKey(e))));
    return (
        <Paper variant="outlined" sx={{ p: 2 }}>
            <Typography variant="h6">{t('reports.outstanding.title')}</Typography>
            <Typography variant="body2" color="text.secondary" mb={2}>{t('reports.outstanding.description')}</Typography>
            <DownloadButtons disabled={!valid} onDownload={download} />
        </Paper>
    );
}
