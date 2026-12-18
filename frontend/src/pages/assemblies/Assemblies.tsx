import { useCallback, useEffect, useMemo, useState } from 'react';
import {
    Alert,
    Box,
    Button,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    IconButton,
    MenuItem,
    Paper,
    TextField,
    Tooltip,
    Typography,
} from '@mui/material';
import { Add, ArrowDownward, ArrowUpward, Delete, Edit, GavelOutlined, PictureAsPdfOutlined, PlaceOutlined } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router-dom';
import PageHeader from '../../components/common/PageHeader';
import { useAuth } from '../../context/AuthContext';
import { usePermission } from '../../context/CollaborationContext';
import { useNotification } from '../../context/NotificationContext';
import {
    AgendaItem,
    Assembly,
    canEditAssemblies,
    createAgendaItem,
    deleteAgendaItem,
    downloadInvitation,
    fetchAssemblies,
    formatDeadline,
    reorderAgenda,
    updateAgendaItem,
    updateNoticeDays,
} from '../../api/assemblies';

const MAX_NOTICE_DAYS = 365;

/** The status code of a failed API call, if any. */
const statusOf = (e: unknown) => (e as { response?: { status?: number } }).response?.status;

export default function Assemblies() {
    const { t, i18n } = useTranslation();
    const { appRole } = useAuth();
    const area = usePermission('membersCore');
    const canEdit = area === 'write' && canEditAssemblies(appRole);
    const { addNotification } = useNotification();
    const navigate = useNavigate();
    const [params, setParams] = useSearchParams();

    const [list, setList] = useState<Assembly[] | null>(null);
    const [forbidden, setForbidden] = useState(false);
    const [editing, setEditing] = useState<AgendaItem | 'new' | null>(null);
    const [notice, setNotice] = useState('');

    const reload = useCallback(async () => {
        try {
            setList(await fetchAssemblies());
            setForbidden(false);
        } catch (e) {
            if (statusOf(e) === 403) setForbidden(true);
            else addNotification(t('assemblies.loadFailed'));
        }
    }, [addNotification, t]);
    useEffect(() => { void reload(); }, [reload]);

    // The assembly in ?event=, else the next one from today, else the last one.
    const selected = useMemo(() => {
        if (!list || list.length === 0) return null;
        const wanted = params.get('event');
        const byParam = wanted ? list.find((a) => a.eventId === wanted) : undefined;
        if (byParam) return byParam;
        const now = Date.now();
        return list.find((a) => new Date(a.end).getTime() >= now) ?? list[list.length - 1];
    }, [list, params]);

    useEffect(() => { setNotice(selected ? String(selected.noticeDays) : ''); }, [selected]);

    const select = (eventId: string) => setParams({ event: eventId }, { replace: true });

    /** Runs a change; a conflict reloads, any other error is reported. */
    const run = async (fn: () => Promise<unknown>) => {
        try {
            await fn();
        } catch (e) {
            addNotification(t(statusOf(e) === 409 ? 'assemblies.agendaChanged' : 'assemblies.saveFailed'));
        }
        await reload();
    };

    const noticeValue = Number(notice);
    const noticeValid = notice.trim() !== '' && Number.isInteger(noticeValue) && noticeValue >= 0 && noticeValue <= MAX_NOTICE_DAYS;
    const saveNotice = () => {
        if (!selected || !noticeValid || noticeValue === selected.noticeDays) return;
        void run(() => updateNoticeDays(selected.eventId, noticeValue));
    };

    const move = (index: number, dir: -1 | 1) => {
        if (!selected) return;
        const ids = selected.agenda.map((a) => a.id);
        const target = index + dir;
        if (target < 0 || target >= ids.length) return;
        [ids[index], ids[target]] = [ids[target], ids[index]];
        void run(() => reorderAgenda(selected.eventId, ids));
    };

    const [downloading, setDownloading] = useState(false);
    const invitation = async (a: Assembly) => {
        setDownloading(true);
        try {
            await downloadInvitation(a, i18n.language);
        } catch (e) {
            addNotification(t(statusOf(e) === 409 ? 'assemblies.clubNameMissing' : 'assemblies.invitationFailed'));
        } finally {
            setDownloading(false);
        }
    };

    const when = (a: Assembly) => {
        const start = new Date(a.start);
        const date = start.toLocaleDateString(i18n.language, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
        return a.allDay ? date : `${date}, ${start.toLocaleTimeString(i18n.language, { hour: '2-digit', minute: '2-digit' })}`;
    };

    return (
        <Box p={3}>
            <PageHeader title={t('assemblies.title')} subtitle={t('assemblies.subtitle')} icon={<GavelOutlined fontSize="small" />} />

            {forbidden && <Alert severity="info">{t('assemblies.forbidden')}</Alert>}

            {list && list.length === 0 && (
                <Alert severity="info" action={<Button color="inherit" size="small" onClick={() => navigate('/events')}>{t('assemblies.toEvents')}</Button>}>
                    {t('assemblies.empty')}
                </Alert>
            )}

            {selected && list && (
                <Box display="flex" flexDirection="column" gap={2}>
                    <Box display="flex" flexWrap="wrap" gap={2} alignItems="center">
                        <TextField select size="small" label={t('assemblies.select')} value={selected.eventId} sx={{ minWidth: 320 }}
                                   onChange={(e) => select(e.target.value)}>
                            {list.map((a) => (
                                <MenuItem key={a.eventId} value={a.eventId}>
                                    {`${a.title} (${new Date(a.start).toLocaleDateString(i18n.language)})`}
                                </MenuItem>
                            ))}
                        </TextField>
                        <TextField size="small" type="number" label={t('assemblies.noticeDays')} value={notice} disabled={!canEdit}
                                   error={!noticeValid} helperText={noticeValid ? t('assemblies.noticeHelp') : t('assemblies.noticeInvalid')}
                                   onChange={(e) => setNotice(e.target.value)} onBlur={saveNotice}
                                   onKeyDown={(e) => { if (e.key === 'Enter') saveNotice(); }}
                                   slotProps={{ htmlInput: { min: 0, max: MAX_NOTICE_DAYS } }} sx={{ width: 220 }} />
                    </Box>

                    {selected.noticeShort && (
                        <Alert severity="warning">
                            {t('assemblies.noticeShort', { count: selected.noticeDays, deadline: formatDeadline(selected, i18n.language) })}
                        </Alert>
                    )}

                    <Paper variant="outlined" sx={{ p: 2, display: 'flex', flexWrap: 'wrap', gap: 2, alignItems: 'flex-start' }}>
                        <Box flexGrow={1} minWidth={0}>
                            <Typography variant="h6" component="h2">{selected.title}</Typography>
                            <Typography color="text.secondary">{when(selected)}</Typography>
                            {selected.location && (
                                <Typography color="text.secondary" display="flex" alignItems="center" gap={0.5}>
                                    <PlaceOutlined fontSize="small" />{selected.location}
                                </Typography>
                            )}
                            {!selected.noticeShort && new Date(selected.end).getTime() >= Date.now() && (
                                <Typography variant="body2" color="text.secondary" mt={1}>
                                    {t('assemblies.deadline', { deadline: formatDeadline(selected, i18n.language) })}
                                </Typography>
                            )}
                        </Box>
                        <Button variant="outlined" startIcon={<PictureAsPdfOutlined />} disabled={downloading}
                                onClick={() => void invitation(selected)}>
                            {t('assemblies.invitation')}
                        </Button>
                    </Paper>

                    <Box display="flex" alignItems="center" gap={1}>
                        <Typography variant="h6" component="h2" flexGrow={1}>{t('assemblies.agenda')}</Typography>
                        {canEdit && <Button variant="contained" startIcon={<Add />} onClick={() => setEditing('new')}>{t('assemblies.addItem')}</Button>}
                    </Box>
                    {!canEdit && <Typography variant="body2" color="text.secondary">{t('assemblies.readOnly')}</Typography>}

                    <Paper variant="outlined">
                        {selected.agenda.length === 0 && (
                            <Typography color="text.secondary" sx={{ p: 2 }}>{t('assemblies.agendaEmpty')}</Typography>
                        )}
                        {selected.agenda.map((item, i) => (
                            <Box key={item.id} sx={{ display: 'flex', alignItems: 'flex-start', gap: 2, px: 2, py: 1.25,
                                                     '&:not(:last-of-type)': { borderBottom: 1, borderColor: 'divider' } }}>
                                <Typography sx={{ width: 64, flexShrink: 0, fontWeight: 600, color: 'text.secondary' }}>
                                    {t('assemblies.itemNumber', { number: i + 1 })}
                                </Typography>
                                <Box flexGrow={1} minWidth={0}>
                                    <Typography fontWeight={600}>{item.title}</Typography>
                                    {item.description && (
                                        <Typography variant="body2" color="text.secondary" sx={{ whiteSpace: 'pre-wrap' }}>{item.description}</Typography>
                                    )}
                                </Box>
                                {canEdit && (
                                    <Box display="flex" flexShrink={0}>
                                        <Tooltip title={t('assemblies.moveUp')}><span>
                                            <IconButton size="small" aria-label={t('assemblies.moveUp')} disabled={i === 0} onClick={() => move(i, -1)}><ArrowUpward fontSize="small" /></IconButton>
                                        </span></Tooltip>
                                        <Tooltip title={t('assemblies.moveDown')}><span>
                                            <IconButton size="small" aria-label={t('assemblies.moveDown')} disabled={i === selected.agenda.length - 1} onClick={() => move(i, 1)}><ArrowDownward fontSize="small" /></IconButton>
                                        </span></Tooltip>
                                        <Tooltip title={t('assemblies.editItem')}>
                                            <IconButton size="small" aria-label={t('assemblies.editItem')} onClick={() => setEditing(item)}><Edit fontSize="small" /></IconButton>
                                        </Tooltip>
                                        <Tooltip title={t('assemblies.deleteItem')}>
                                            <IconButton size="small" aria-label={t('assemblies.deleteItem')} onClick={() => {
                                                if (window.confirm(t('assemblies.confirmDelete', { title: item.title }))) {
                                                    void run(() => deleteAgendaItem(selected.eventId, item.id));
                                                }
                                            }}><Delete fontSize="small" /></IconButton>
                                        </Tooltip>
                                    </Box>
                                )}
                            </Box>
                        ))}
                    </Paper>
                </Box>
            )}

            {editing && selected && (
                <AgendaItemDialog item={editing === 'new' ? undefined : editing} onClose={() => setEditing(null)}
                                  onSave={async (input) => {
                                      setEditing(null);
                                      await run(() => (editing === 'new'
                                          ? createAgendaItem(selected.eventId, input)
                                          : updateAgendaItem(selected.eventId, editing.id, input)));
                                  }} />
            )}
        </Box>
    );
}

function AgendaItemDialog({ item, onClose, onSave }: {
    item?: AgendaItem;
    onClose: () => void;
    onSave: (input: { title: string; description?: string }) => Promise<void>;
}) {
    const { t } = useTranslation();
    const [title, setTitle] = useState(item?.title ?? '');
    const [description, setDescription] = useState(item?.description ?? '');
    const valid = title.trim() !== '' && title.trim().length <= 200 && description.length <= 5000;
    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="sm">
            <DialogTitle>{item ? t('assemblies.editItem') : t('assemblies.newItem')}</DialogTitle>
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <TextField autoFocus required label={t('assemblies.fields.title')} value={title}
                               onChange={(e) => setTitle(e.target.value)} slotProps={{ htmlInput: { maxLength: 200 } }} />
                    <TextField multiline minRows={3} label={t('assemblies.fields.description')} value={description}
                               onChange={(e) => setDescription(e.target.value)} slotProps={{ htmlInput: { maxLength: 5000 } }} />
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={!valid}
                        onClick={() => void onSave({ title: title.trim(), description: description.trim() || undefined })}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
