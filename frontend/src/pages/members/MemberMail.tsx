import { useEffect, useMemo, useState } from 'react';
import {
    Alert,
    Autocomplete,
    Box,
    Button,
    Checkbox,
    CircularProgress,
    FormControlLabel,
    MenuItem,
    Paper,
    Snackbar,
    Stack,
    TextField,
    Typography,
} from '@mui/material';
import { ContentCopy, Download, ForwardToInbox, MailOutline } from '@mui/icons-material';
import { DataGrid, GridColDef } from '@mui/x-data-grid';
import { useTranslation } from 'react-i18next';
import PageHeader from '../../components/common/PageHeader';
import { copyText } from '../../components/collaboration/common';
import { useAuth } from '../../context/AuthContext';
import { usePermission } from '../../context/CollaborationContext';
import { canEditFinance, MemberContainingNamedArtifact } from '../../api/types';
import { fetchGroups } from '../../api/groups';
import { fetchSections } from '../../api/sections';
import { fetchRoles } from '../../api/roles';
import {
    bccMailto,
    downloadRecipientsCsv,
    fetchMailRecipients,
    MailRecipient,
    MailRecipients,
    MemberStatus,
    RecipientList,
    RecipientQuery,
} from '../../api/mailRecipients';

type Named = MemberContainingNamedArtifact;
type Separator = ',' | ';';

function NamedFilter({ label, options, value, onChange }: {
    label: string;
    options: Named[];
    value: string[];
    onChange: (ids: string[]) => void;
}) {
    const selected = options.filter((o) => value.includes(o.id));
    return (
        <Autocomplete multiple size="small" options={options} value={selected} getOptionLabel={(o) => o.name}
                      isOptionEqualToValue={(a, b) => a.id === b.id} sx={{ minWidth: 220, flex: 1 }}
                      onChange={(_e, v) => onChange(v.map((o) => o.id))}
                      renderInput={(p) => <TextField {...p} label={label} />} />
    );
}

/**
 * Selects members to write to and hands the addresses to the user's own mail
 * program (BCC list, mailto: or CSV). The app itself sends nothing.
 */
export default function MemberMail() {
    const { t } = useTranslation();
    const { appRole } = useAuth();
    const corePermission = usePermission('membersCore');
    const contactPermission = usePermission('membersContact');
    const financePermission = usePermission('finance');
    const mayFilterFees = canEditFinance(appRole) && financePermission !== 'none';
    const mayRead = corePermission !== 'none' && contactPermission !== 'none';

    const [groups, setGroups] = useState<Named[]>([]);
    const [sections, setSections] = useState<Named[]>([]);
    const [roles, setRoles] = useState<Named[]>([]);
    const [query, setQuery] = useState<RecipientQuery>({
        groupIds: [], sectionIds: [], roleIds: [], status: 'active', feeOpen: false,
    });
    const [result, setResult] = useState<MailRecipients | null>(null);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const [separator, setSeparator] = useState<Separator>(',');
    const [toast, setToast] = useState<string | null>(null);

    useEffect(() => {
        if (!mayRead) return;
        Promise.all([fetchGroups(), fetchSections(), fetchRoles()])
            .then(([g, s, r]) => {
                setGroups(g);
                setSections(s);
                setRoles(r);
            })
            .catch(() => setError(t('members.mail.loadError')));
    }, [mayRead, t]);

    useEffect(() => {
        if (!mayRead) return;
        let active = true;
        setLoading(true);
        fetchMailRecipients({ ...query, feeOpen: query.feeOpen && mayFilterFees })
            .then((r) => {
                if (!active) return;
                setResult(r);
                setError(null);
            })
            .catch(() => active && setError(t('members.mail.loadError')))
            .finally(() => active && setLoading(false));
        return () => {
            active = false;
        };
    }, [query, mayRead, mayFilterFees, t]);

    // One address per person, even if family members share it.
    const emails = useMemo(() => {
        const seen = new Set<string>();
        return (result?.withEmail ?? []).map((m) => m.email ?? '').filter((e) => {
            const key = e.toLowerCase();
            if (!e || seen.has(key)) return false;
            seen.add(key);
            return true;
        });
    }, [result]);
    const mailto = bccMailto(emails);

    const columns: GridColDef<MailRecipient>[] = useMemo(() => [
        { field: 'number', headerName: t('members.mail.columns.number'), width: 90 },
        { field: 'lastName', headerName: t('members.mail.columns.lastName'), flex: 1, minWidth: 120 },
        { field: 'firstName', headerName: t('members.mail.columns.firstName'), flex: 1, minWidth: 120 },
    ], [t]);
    const emailColumns: GridColDef<MailRecipient>[] = useMemo(() => [
        ...columns,
        { field: 'email', headerName: t('members.mail.columns.email'), flex: 1.5, minWidth: 180 },
    ], [columns, t]);
    const letterColumns: GridColDef<MailRecipient>[] = useMemo(() => [
        ...columns,
        { field: 'street', headerName: t('members.mail.columns.street'), flex: 1.2, minWidth: 140 },
        { field: 'postalCode', headerName: t('members.mail.columns.postalCode'), width: 90 },
        { field: 'city', headerName: t('members.mail.columns.city'), flex: 1, minWidth: 120 },
    ], [columns, t]);

    const copy = async () => {
        const ok = await copyText(emails.join(separator === ',' ? ', ' : '; '));
        setToast(ok ? t('members.mail.copied', { count: emails.length }) : t('members.mail.copyFailed'));
    };
    const download = async (list: RecipientList) => {
        try {
            await downloadRecipientsCsv({ ...query, feeOpen: query.feeOpen && mayFilterFees }, list);
        } catch {
            setToast(t('members.mail.exportFailed'));
        }
    };

    const header = (
        <PageHeader title={t('members.mail.title')} subtitle={t('members.mail.subtitle')}
                    icon={<MailOutline fontSize="small" />} />
    );
    if (!mayRead) {
        return (
            <Box p={3}>
                {header}
                <Alert severity="info">{t('members.mail.noAccess')}</Alert>
            </Box>
        );
    }

    return (
        <Box p={3}>
            {header}
            <Paper variant="outlined" sx={{ p: 2, mb: 3 }}>
                <Typography variant="subtitle2" gutterBottom>{t('members.mail.filters')}</Typography>
                <Stack direction={{ xs: 'column', md: 'row' }} spacing={2} useFlexGap flexWrap="wrap" alignItems={{ md: 'center' }}>
                    <NamedFilter label={t('members.mail.groups')} options={groups} value={query.groupIds}
                                 onChange={(groupIds) => setQuery((q) => ({ ...q, groupIds }))} />
                    <NamedFilter label={t('members.mail.sections')} options={sections} value={query.sectionIds}
                                 onChange={(sectionIds) => setQuery((q) => ({ ...q, sectionIds }))} />
                    <NamedFilter label={t('members.mail.roles')} options={roles} value={query.roleIds}
                                 onChange={(roleIds) => setQuery((q) => ({ ...q, roleIds }))} />
                    <TextField select size="small" label={t('members.mail.status')} value={query.status} sx={{ minWidth: 180 }}
                               onChange={(e) => setQuery((q) => ({ ...q, status: e.target.value as MemberStatus }))}>
                        <MenuItem value="active">{t('members.mail.statusActive')}</MenuItem>
                        <MenuItem value="former">{t('members.mail.statusFormer')}</MenuItem>
                        <MenuItem value="all">{t('members.mail.statusAll')}</MenuItem>
                    </TextField>
                    {mayFilterFees && (
                        <FormControlLabel label={t('members.mail.feeOpen')} control={
                            <Checkbox checked={query.feeOpen}
                                      onChange={(e) => setQuery((q) => ({ ...q, feeOpen: e.target.checked }))} />
                        } />
                    )}
                </Stack>
                <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>{t('members.mail.filterHelp')}</Typography>
            </Paper>

            {error && <Alert severity="error" sx={{ mb: 2 }}>{error}</Alert>}
            {loading && !result && <CircularProgress />}

            {result && (
                <>
                    <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, flexWrap: 'wrap', mb: 1 }}>
                        <Typography variant="h6" sx={{ flex: 1, minWidth: 200 }}>
                            {t('members.mail.withEmail', { count: result.withEmail.length })}
                        </Typography>
                        <TextField select size="small" label={t('members.mail.separator')} value={separator} sx={{ minWidth: 200 }}
                                   onChange={(e) => setSeparator(e.target.value as Separator)}>
                            <MenuItem value=",">{t('members.mail.separatorComma')}</MenuItem>
                            <MenuItem value=";">{t('members.mail.separatorSemicolon')}</MenuItem>
                        </TextField>
                        <Button variant="contained" startIcon={<ContentCopy />} disabled={emails.length === 0} onClick={copy}>
                            {t('members.mail.copyBcc')}
                        </Button>
                        <Button variant="outlined" startIcon={<ForwardToInbox />} disabled={!mailto}
                                href={mailto ?? undefined}>
                            {t('members.mail.openMailto')}
                        </Button>
                        <Button startIcon={<Download />} disabled={emails.length === 0} onClick={() => download('email')}>
                            {t('members.mail.exportEmail')}
                        </Button>
                    </Box>
                    {emails.length > 0 && !mailto && (
                        <Alert severity="info" sx={{ mb: 1 }}>{t('members.mail.mailtoTooLong')}</Alert>
                    )}
                    <Alert severity="warning" variant="outlined" sx={{ mb: 1 }}>{t('members.mail.bccHint')}</Alert>
                    <Paper variant="outlined" sx={{ mb: 3 }}>
                        <DataGrid rows={result.withEmail} columns={emailColumns} density="compact" autoHeight
                                  loading={loading} disableRowSelectionOnClick pageSizeOptions={[25, 50, 100]}
                                  initialState={{ pagination: { paginationModel: { pageSize: 25 } } }} />
                    </Paper>

                    <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, flexWrap: 'wrap', mb: 1 }}>
                        <Typography variant="h6" sx={{ flex: 1, minWidth: 200 }}>
                            {t('members.mail.withoutEmail', { count: result.withoutEmail.length })}
                        </Typography>
                        <Button startIcon={<Download />} disabled={result.withoutEmail.length === 0} onClick={() => download('letter')}>
                            {t('members.mail.exportLetter')}
                        </Button>
                    </Box>
                    <Typography variant="body2" color="text.secondary" sx={{ mb: 1 }}>{t('members.mail.withoutEmailHelp')}</Typography>
                    <Paper variant="outlined">
                        <DataGrid rows={result.withoutEmail} columns={letterColumns} density="compact" autoHeight
                                  loading={loading} disableRowSelectionOnClick pageSizeOptions={[25, 50, 100]}
                                  initialState={{ pagination: { paginationModel: { pageSize: 25 } } }} />
                    </Paper>
                </>
            )}

            <Snackbar open={toast !== null} autoHideDuration={4000} onClose={() => setToast(null)} message={toast ?? ''} />
        </Box>
    );
}
