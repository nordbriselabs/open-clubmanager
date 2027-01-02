import { useCallback, useEffect, useRef, useState } from 'react';
import {
    Alert,
    Autocomplete,
    Box,
    Button,
    Checkbox,
    Chip,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    FormControlLabel,
    IconButton,
    Tab,
    Tabs,
    TextField,
    Tooltip,
    Typography,
} from '@mui/material';
import { Add, Delete, Edit, WorkspacePremiumOutlined } from '@mui/icons-material';
import { DataGrid, GridColDef } from '@mui/x-data-grid';
import { useTranslation } from 'react-i18next';
import CheckedTextField from '../../components/common/CheckedTextField';
import LoadError from '../../components/common/LoadError';
import PageHeader from '../../components/common/PageHeader';
import { useNotification } from '../../context/NotificationContext';
import { useMembers } from '../../hooks/useMembers';
import { isoDate } from '../../api/honors';
import { Group, Member } from '../../api/types';
import { fetchGroups } from '../../api/groups';
import {
    createQualification,
    createQualificationRule,
    createQualificationType,
    deleteQualification,
    deleteQualificationRule,
    deleteQualificationType,
    fetchQualificationRules,
    fetchQualifications,
    fetchQualificationTypes,
    isNotesConflict,
    Qualification,
    QualificationRule,
    QualificationRuleStatus,
    QualificationStatus,
    QualificationType,
    QualificationTypeInput,
    updateQualificationType,
} from '../../api/qualifications';
import { changedFields } from '../../lib/changedFields';
import { entriesReadable } from '../../lib/entriesReadable';
import StoredNotesDialog from './StoredNotesDialog';

const STATUS_COLOR: Record<QualificationStatus, 'success' | 'warning' | 'error'> = {
    valid: 'success', expiring: 'warning', expired: 'error',
};

const RULE_COLOR: Record<QualificationRuleStatus, 'success' | 'error'> = {
    met: 'success', expired: 'error', missing: 'error',
};

export default function Qualifications() {
    const { t, i18n } = useTranslation();
    const { addNotification } = useNotification();
    const [tab, setTab] = useState(0);
    const [list, setList] = useState<Qualification[]>([]);
    const [types, setTypes] = useState<QualificationType[]>([]);
    const [forbidden, setForbidden] = useState(false);
    const [addOpen, setAddOpen] = useState(false);
    const [editType, setEditType] = useState<Partial<QualificationType> | null>(null);
    const [rules, setRules] = useState<QualificationRule[]>([]);
    const [ruleOpen, setRuleOpen] = useState(false);
    // The type whose notes are shown; changes wait for the decision about them.
    const [notesOf, setNotesOf] = useState<{ type: QualificationType; changes?: Partial<QualificationTypeInput> } | null>(null);

    /** Returns the types, or nothing if loading failed. */
    const reload = useCallback(async (): Promise<QualificationType[] | undefined> => {
        try {
            const [q, ty, ru] = await Promise.all([fetchQualifications(), fetchQualificationTypes(), fetchQualificationRules()]);
            setList(q);
            setTypes(ty);
            setRules(ru);
            setForbidden(false);
            return ty;
        } catch (e) {
            if ((e as { response?: { status?: number } }).response?.status === 403) setForbidden(true);
            else addNotification(t('qualifications.loadFailed'));
        }
    }, [addNotification, t]);

    useEffect(() => { void reload(); }, [reload]);

    const run = async (fn: () => Promise<unknown>) => {
        try {
            await fn();
            await reload();
        } catch {
            addNotification(t('qualifications.saveFailed'));
        }
    };

    const fmt = (iso?: string) => (iso ? new Date(`${iso}T00:00:00`).toLocaleDateString(i18n.language) : '–');

    const cols: GridColDef<Qualification>[] = [
        {
            field: 'status', headerName: t('qualifications.columns.status'), width: 150,
            renderCell: ({ row }) => <Chip size="small" color={STATUS_COLOR[row.status]} label={t(`qualifications.status.${row.status}`)} />,
        },
        { field: 'member', headerName: t('qualifications.columns.member'), flex: 1, minWidth: 180, valueGetter: (_v, r) => `${r.member.firstName} ${r.member.lastName} (${r.member.number})` },
        { field: 'type', headerName: t('qualifications.columns.type'), flex: 1, minWidth: 160, valueGetter: (_v, r) => r.type.name },
        {
            field: 'issuedDate', headerName: t('qualifications.columns.issued'), width: 140,
            valueGetter: (_v, r) => fmt(r.issuedDate),
        },
        { field: 'expiryDate', headerName: t('qualifications.columns.expiry'), width: 130, valueGetter: (_v, r) => fmt(r.expiryDate) },
        { field: 'note', headerName: t('qualifications.columns.note'), flex: 1, minWidth: 140 },
        {
            field: 'actions', headerName: '', width: 70, sortable: false, filterable: false,
            renderCell: ({ row }) => (
                <IconButton aria-label={t('qualifications.delete')} onClick={() => {
                    if (window.confirm(t('qualifications.confirmDelete'))) void run(() => deleteQualification(row.id));
                }}><Delete /></IconButton>
            ),
        },
    ];

    const typeCols: GridColDef<QualificationType>[] = [
        { field: 'name', headerName: t('qualifications.columns.type'), flex: 1, minWidth: 200 },
        {
            field: 'validityMonths', headerName: t('qualifications.validity'), width: 170,
            valueGetter: (_v, r) => {
                if (r.validityInvalid) return t('qualifications.invalidValidity');
                return r.validityMonths ? t('qualifications.months', { count: r.validityMonths }) : t('qualifications.unlimited');
            },
        },
        {
            field: 'inspectionOnly', headerName: t('qualifications.inspectionOnly'), width: 200,
            valueGetter: (_v, r) => (r.inspectionOnly ? t('qualifications.yes') : ''),
        },
        {
            field: 'actions', headerName: '', width: 110, sortable: false, filterable: false,
            renderCell: ({ row }) => (
                <>
                    <IconButton aria-label={t('qualifications.editType')} onClick={() => setEditType(row)}><Edit /></IconButton>
                    <IconButton aria-label={t('qualifications.deleteType')} onClick={() => {
                        if (window.confirm(t('qualifications.confirmDeleteType'))) void run(() => deleteQualificationType(row.id));
                    }}><Delete /></IconButton>
                </>
            ),
        },
    ];

    const ruleCols: GridColDef<QualificationRule>[] = [
        {
            field: 'status', headerName: t('qualifications.columns.status'), width: 150,
            renderCell: ({ row }) => <Chip size="small" color={RULE_COLOR[row.status]} label={t(`qualifications.rules.status.${row.status}`)} />,
        },
        { field: 'group', headerName: t('qualifications.rules.group'), flex: 1, minWidth: 160, valueGetter: (_v, r) => r.group.name },
        { field: 'type', headerName: t('qualifications.columns.type'), flex: 1, minWidth: 160, valueGetter: (_v, r) => r.type.name },
        { field: 'holders', headerName: t('qualifications.rules.holders'), width: 260, type: 'number' },
        {
            field: 'actions', headerName: '', width: 70, sortable: false, filterable: false,
            renderCell: ({ row }) => (
                <IconButton aria-label={t('qualifications.rules.delete')} onClick={() => {
                    if (window.confirm(t('qualifications.rules.confirmDelete'))) void run(() => deleteQualificationRule(row.id));
                }}><Delete /></IconButton>
            ),
        },
    ];

    const unmet = rules.filter((r) => r.status !== 'met');
    const typesWithNotes = types.filter((ty) => ty.storedNotes);

    const saveType = async (type: QualificationType, form: QualificationTypeInput) => {
        const changes = changedFields<Partial<QualificationTypeInput>>(type, form);
        try {
            await updateQualificationType(type.id, changes);
        } catch (e) {
            if (isNotesConflict(e)) {
                setNotesOf({ type, changes }); // the type dialog stays open below
                return;
            }
            addNotification(t('qualifications.saveFailed'));
        }
        setEditType(null);
        await reload();
    };

    /** Reloads and returns whether the type is still there and inspection-only, as far as known. */
    const stillInspectionOnly = async (id: string) => {
        const now = await reload();
        return !now || now.some((ty) => ty.id === id && ty.inspectionOnly);
    };

    const saveRule = async (groupId: string, typeId: string) => {
        setRuleOpen(false);
        try {
            await createQualificationRule(groupId, typeId);
            await reload();
        } catch (e) {
            if ((e as { response?: { status?: number } }).response?.status === 409) addNotification(t('qualifications.rules.exists'));
            else addNotification(t('qualifications.saveFailed'));
        }
    };

    return (
        <Box p={3}>
            <PageHeader
                title={t('qualifications.title')}
                subtitle={t('qualifications.subtitle')}
                icon={<WorkspacePremiumOutlined fontSize="small" />}
                actions={
                    !forbidden && (
                        <>
                            <Button variant="outlined" onClick={() => setEditType({ inspectionOnly: false })}>{t('qualifications.addType')}</Button>
                            <Button variant="contained" startIcon={<Add />} onClick={() => setAddOpen(true)} disabled={types.length === 0}>
                                {t('qualifications.add')}
                            </Button>
                        </>
                    )
                }
            />
            {forbidden ? (
                <Typography>{t('qualifications.forbidden')}</Typography>
            ) : (
                <>
                    {unmet.length > 0 && (
                        <Alert severity="warning" sx={{ mb: 2 }}>
                            {t('qualifications.rules.warning', { count: unmet.length })}
                            <Box component="ul" sx={{ m: 0, pl: 2.5 }}>
                                {unmet.map((r) => (
                                    <li key={r.id}>{t(`qualifications.rules.unmet.${r.status}`, { group: r.group.name, type: r.type.name })}</li>
                                ))}
                            </Box>
                        </Alert>
                    )}
                    <Tabs value={tab} onChange={(_e, v) => setTab(v)} sx={{ mb: 2 }}>
                        <Tab label={`${t('qualifications.tabs.overview')} (${list.length})`} />
                        <Tab label={`${t('qualifications.tabs.types')} (${types.length})`} />
                        <Tab label={`${t('qualifications.rules.tab')} (${rules.length})`} />
                    </Tabs>
                    {tab === 0 && (
                        <DataGrid rows={list} columns={cols} autoHeight disableRowSelectionOnClick
                                  localeText={{ noRowsLabel: t('qualifications.empty') }} />
                    )}
                    {tab === 1 && (
                        <>
                            {typesWithNotes.map((ty) => (
                                <Alert key={ty.id} severity="info" sx={{ mb: 2 }} action={
                                    <Button color="inherit" size="small" sx={{ whiteSpace: 'nowrap' }} onClick={() => setNotesOf({ type: ty })}>
                                        {t('qualifications.notes.show')}
                                    </Button>
                                }>
                                    {t('qualifications.notes.stored', { count: ty.storedNotes, type: ty.name })}
                                </Alert>
                            ))}
                            <DataGrid rows={types} columns={typeCols} autoHeight disableRowSelectionOnClick
                                      localeText={{ noRowsLabel: t('qualifications.emptyTypes') }} />
                        </>
                    )}
                    {tab === 2 && (
                        <>
                            <Box display="flex" alignItems="center" gap={2} mb={2} flexWrap="wrap">
                                <Typography variant="body2" color="text.secondary" sx={{ flex: 1, minWidth: 240 }}>
                                    {t('qualifications.rules.hint')}
                                </Typography>
                                <Button variant="outlined" startIcon={<Add />} onClick={() => setRuleOpen(true)} disabled={types.length === 0}>
                                    {t('qualifications.rules.add')}
                                </Button>
                            </Box>
                            <DataGrid rows={rules} columns={ruleCols} autoHeight disableRowSelectionOnClick
                                      localeText={{ noRowsLabel: t('qualifications.rules.empty') }} />
                        </>
                    )}
                </>
            )}
            {addOpen && (
                <AddDialog types={types} onClose={() => setAddOpen(false)} onSave={async (memberId, data) => {
                    await createQualification(memberId, data);
                    setAddOpen(false);
                    void reload(); // reports its own failure
                }} />
            )}
            {editType && (
                <TypeDialog type={editType} onClose={() => setEditType(null)} onSave={async (form) => {
                    if (editType.id) {
                        await saveType(editType as QualificationType, form);
                        return;
                    }
                    setEditType(null);
                    await run(() => createQualificationType(form));
                }} />
            )}
            {notesOf && (
                <StoredNotesDialog {...notesOf} onClose={() => setNotesOf(null)} onConflict={() => stillInspectionOnly(notesOf.type.id)}
                                   onSaved={() => {
                                       setNotesOf(null);
                                       setEditType(null);
                                       void reload();
                                   }} />
            )}
            {ruleOpen && <RuleDialog types={types} onClose={() => setRuleOpen(false)} onSave={saveRule} />}
        </Box>
    );
}

function RuleDialog({ types, onClose, onSave }: {
    types: QualificationType[];
    onClose: () => void;
    onSave: (groupId: string, typeId: string) => Promise<void>;
}) {
    const { t } = useTranslation();
    const [groups, setGroups] = useState<Group[] | null>(null);
    const [group, setGroup] = useState<Group | null>(null);
    const [type, setType] = useState<QualificationType | null>(null);

    useEffect(() => { fetchGroups().then(setGroups).catch(() => setGroups([])); }, []);

    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="sm">
            <DialogTitle>{t('qualifications.rules.add')}</DialogTitle>
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    {groups?.length === 0 && <Alert severity="info">{t('qualifications.rules.noGroups')}</Alert>}
                    <Autocomplete options={groups ?? []} value={group} onChange={(_e, v) => setGroup(v)} getOptionLabel={(g) => g.name}
                                  renderInput={(p) => <TextField {...p} label={t('qualifications.rules.group')} autoFocus />} />
                    <Autocomplete options={types} value={type} onChange={(_e, v) => setType(v)} getOptionLabel={(ty) => ty.name}
                                  renderInput={(p) => <TextField {...p} label={t('qualifications.columns.type')} />} />
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={!group || !type}
                        onClick={() => group && type && onSave(group.id, type.id)}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}

function AddDialog({ types, onClose, onSave }: {
    types: QualificationType[];
    onClose: () => void;
    /** Closes the dialog once saved; rejects if saving failed. */
    onSave: (memberId: string, data: { typeId: string; issuedDate: string; expiryDate?: string; note?: string }) => Promise<void>;
}) {
    const { t } = useTranslation();
    const { members, loaded } = useMembers();
    const [member, setMember] = useState<Member | null>(null);
    const [type, setType] = useState<QualificationType | null>(null);
    const [issued, setIssued] = useState(isoDate(new Date()));
    const [expiry, setExpiry] = useState('');
    const [note, setNote] = useState('');
    const [expiryKey, setExpiryKey] = useState(0);
    const [saving, setSaving] = useState(false);
    const [failed, setFailed] = useState(false);
    const issuedLabel = type?.inspectionOnly ? t('qualifications.inspectedOn') : t('qualifications.columns.issued');
    // The server cannot calculate the date from an invalid validity.
    const expiryRequired = !!type?.validityInvalid;
    // Both are YYYY-MM-DD. The same day is allowed, as in the server.
    const expiryTooEarly = !!issued && !!expiry && expiry < issued;
    let expiryHint: string | undefined;
    if (expiryTooEarly) expiryHint = t('qualifications.expiryTooEarly', { field: issuedLabel });
    else if (expiryRequired) expiryHint = t('qualifications.expiryRequired');
    else if (type?.validityMonths) expiryHint = t('qualifications.expiryHint', { count: type.validityMonths });

    const changeType = (next: QualificationType | null) => {
        // The date was only needed for the invalid validity. Kept, it would
        // replace the one the server calculates for the next type.
        if (type?.validityInvalid) {
            setExpiry('');
            // A new field: a half-typed date has the value '' already and would stay visible.
            setExpiryKey((key) => key + 1);
        }
        setType(next);
    };

    const save = async () => {
        if (!member || !type) return;
        setSaving(true);
        setFailed(false);
        try {
            await onSave(member.id, {
                typeId: type.id, issuedDate: issued, expiryDate: expiry || undefined,
                note: type.inspectionOnly ? undefined : note.trim() || undefined,
            });
        } catch {
            setFailed(true);
            setSaving(false);
        }
    };

    return (
        <Dialog open onClose={saving ? undefined : onClose} fullWidth maxWidth="sm">
            <DialogTitle>{t('qualifications.add')}</DialogTitle>
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <LoadError loaded={loaded} message={t('memberPicker.loadFailed')} />
                    <Autocomplete options={members} value={member} onChange={(_e, v) => setMember(v)}
                                  getOptionLabel={(m) => `${m.firstName} ${m.lastName} (${m.number})`}
                                  renderInput={(p) => <TextField {...p} label={t('qualifications.columns.member')} autoFocus />} />
                    <Autocomplete options={types} value={type} onChange={(_e, v) => changeType(v)} getOptionLabel={(ty) => ty.name}
                                  renderInput={(p) => <TextField {...p} label={t('qualifications.columns.type')} />} />
                    <TextField type="date" value={issued} onChange={(e) => setIssued(e.target.value)} slotProps={{ inputLabel: { shrink: true } }}
                               label={issuedLabel} />
                    <TextField key={expiryKey} type="date" value={expiry} onChange={(e) => setExpiry(e.target.value)} slotProps={{ inputLabel: { shrink: true } }}
                               label={t('qualifications.columns.expiry')} required={expiryRequired} error={expiryTooEarly} helperText={expiryHint} />
                    {type?.inspectionOnly ? (
                        <Typography variant="body2" color="text.secondary">{t('qualifications.inspectionHint')}</Typography>
                    ) : (
                        <TextField multiline minRows={2} label={t('qualifications.columns.note')} value={note} onChange={(e) => setNote(e.target.value)} />
                    )}
                    {failed && <Alert severity="error">{t('qualifications.saveFailed')}</Alert>}
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose} disabled={saving}>{t('buttons.abort')}</Button>
                <Button variant="contained" onClick={() => void save()}
                        disabled={saving || !member || !type || !issued || (expiryRequired && !expiry) || expiryTooEarly}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}

function TypeDialog({ type, onClose, onSave }: {
    type: Partial<QualificationType>;
    onClose: () => void;
    /** Gets the whole form. */
    onSave: (form: QualificationTypeInput) => Promise<void>;
}) {
    const { t } = useTranslation();
    const [name, setName] = useState(type.name ?? '');
    // Empty for an invalid validity too. Left empty it counts as unchanged, so
    // the stored value stays and does not block saving the other fields.
    const [months, setMonths] = useState(String(type.validityMonths ?? ''));
    const [inspectionOnly, setInspectionOnly] = useState(!!type.inspectionOnly);
    const contentRef = useRef<HTMLDivElement>(null);
    // null makes the type unlimited; undefined would be left out of the request and keep the validity.
    const m = months === '' ? null : parseInt(months, 10);

    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="xs">
            <DialogTitle>{type.id ? t('qualifications.editType') : t('qualifications.addType')}</DialogTitle>
            <DialogContent ref={contentRef}>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <TextField autoFocus required label={t('qualifications.columns.type')} value={name} onChange={(e) => setName(e.target.value)} />
                    {type.validityInvalid && <Alert severity="warning">{t('qualifications.invalidValidityHint')}</Alert>}
                    <CheckedTextField type="number" label={t('qualifications.validity')}
                               helperText={type.validityInvalid ? undefined : t('qualifications.validityHint')}
                               value={months} onChange={(e) => setMonths(e.target.value)} slotProps={{ htmlInput: { min: 1, max: 1200 } }} />
                    <Tooltip title={t('qualifications.inspectionHint')}>
                        <FormControlLabel label={t('qualifications.inspectionOnly')}
                                          control={<Checkbox checked={inspectionOnly} onChange={(e) => setInspectionOnly(e.target.checked)} />} />
                    </Tooltip>
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={!name.trim() || (m !== null && !(m >= 1 && m <= 1200))}
                        onClick={() => {
                            // An unreadable number would be saved as "valid without limit".
                            if (entriesReadable(contentRef.current)) void onSave({ name, validityMonths: m, inspectionOnly });
                        }}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
