import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
    Alert,
    Box,
    Button,
    Chip,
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
import { Add, ArrowDownward, ArrowUpward, Delete, Edit, GavelOutlined, HowToVoteOutlined, PictureAsPdfOutlined, PlaceOutlined } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import { useNavigate, useSearchParams } from 'react-router-dom';
import PageHeader from '../../components/common/PageHeader';
import { useAuth } from '../../context/AuthContext';
import { usePermission } from '../../context/CollaborationContext';
import { useNotification } from '../../context/NotificationContext';
import {
    AgendaItem,
    AgendaItemInput,
    applyElection,
    Assembly,
    AssemblyQuorum,
    canEditAssemblies,
    changedResolution,
    createAgendaItem,
    createResolution,
    deleteAgendaItem,
    deleteResolution,
    downloadInvitation,
    downloadMinutes,
    fetchAssemblies,
    fetchQuorum,
    fetchResolutions,
    fetchVotingRoll,
    formatDeadline,
    MAX_QUORUM_VALUE,
    meetingDay,
    QUORUM_KINDS,
    QuorumKind,
    reorderAgenda,
    Resolution,
    Resolutions,
    updateAgendaItem,
    updateAssembly,
    updateResolution,
    VotingRoll,
} from '../../api/assemblies';
import { downloadVotingRoll, ReportFormat } from '../../api/reports';
import ReportDownloadButtons from '../reports/ReportDownloadButtons';
import { canEditData } from '../../api/types';
import { changedFields } from '../../lib/changedFields';
import { reportErrorKey } from '../reports/reportErrorKey';
import AttendanceSheetView from '../attendance/AttendanceSheetView';
import { ApplyElectionDialog, ResolutionDialog, ResolutionItems } from './Resolutions';

// Same limits as the server (maxNoticeDays, maxVotingMinAge).
const MAX_NOTICE_DAYS = 365;
const MAX_VOTING_MIN_AGE = 100;

/** Whether text is a whole number from min (default 0) to max. */
const inRange = (text: string, max: number, min = 0) => {
    const n = Number(text);
    return text.trim() !== '' && Number.isInteger(n) && n >= min && n <= max;
};

/** The status code of a failed API call, if any. */
const statusOf = (e: unknown) => (e as { response?: { status?: number } }).response?.status;

export default function Assemblies() {
    const { t, i18n } = useTranslation();
    const { appRole } = useAuth();
    const area = usePermission('membersCore');
    const canEdit = area === 'write' && canEditAssemblies(appRole);
    // Same rule as the attendance page. Trainers record only their own groups,
    // never a club-wide assembly, so they see the quorum without the list.
    const canRecord = area === 'write' && canEditData(appRole);
    const showSheet = appRole !== 'TRAINER';
    const { addNotification } = useNotification();
    const navigate = useNavigate();
    const [params, setParams] = useSearchParams();

    const [list, setList] = useState<Assembly[] | null>(null);
    const [forbidden, setForbidden] = useState(false);
    const [editing, setEditing] = useState<AgendaItem | 'new' | null>(null);
    const [notice, setNotice] = useState('');
    const [minAge, setMinAge] = useState('');
    const [roll, setRoll] = useState<VotingRoll | null>(null);
    const [resolutions, setResolutions] = useState<Resolutions | null>(null);
    // The agenda item whose resolution is being recorded, with the resolution when it is changed.
    const [resolving, setResolving] = useState<{ item: AgendaItem; resolution?: Resolution } | null>(null);
    // The election whose takeover as a club office waits for confirmation.
    const [applying, setApplying] = useState<Resolution | null>(null);
    const [quorumKind, setQuorumKind] = useState<QuorumKind>('none');
    const [quorumValue, setQuorumValue] = useState('');
    const [quorum, setQuorum] = useState<AssemblyQuorum | null>(null);
    // The assembly whose quorum failed to load, so the error stays on screen.
    const [quorumFailedFor, setQuorumFailedFor] = useState<string | null>(null);
    const [sheetOpen, setSheetOpen] = useState(false);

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

    useEffect(() => {
        setNotice(selected ? String(selected.noticeDays) : '');
        setMinAge(selected ? String(selected.votingMinAge) : '');
        setQuorumKind(selected ? selected.quorumKind : 'none');
        setQuorumValue(selected && selected.quorumKind !== 'none' ? String(selected.quorumValue) : '');
    }, [selected]);

    // Only the answer to the latest request is shown, so quick taps on the
    // attendance list cannot leave an older count on screen.
    const quorumRequest = useRef(0);
    const selectedId = selected?.eventId;
    const refreshQuorum = useCallback(() => {
        if (!selectedId) return;
        const request = ++quorumRequest.current;
        fetchQuorum(selectedId)
            .then((q) => { if (request === quorumRequest.current) { setQuorum(q); setQuorumFailedFor(null); } })
            .catch(() => {
                if (request !== quorumRequest.current) return;
                setQuorum(null);
                setQuorumFailedFor(selectedId);
                addNotification(t('assemblies.quorumFailed'));
            });
    }, [selectedId, addNotification, t]);
    // Reloaded with the assembly, so a changed quorum or minimum age shows at once.
    useEffect(() => { refreshQuorum(); }, [selected, refreshQuorum]);

    // The voting roll follows the selected assembly and is reloaded with it,
    // so a changed minimum age shows at once.
    useEffect(() => {
        if (!selected) return;
        let current = true;
        fetchVotingRoll(selected.eventId)
            .then((r) => { if (current) setRoll(r); })
            .catch(() => { if (current) { setRoll(null); addNotification(t('assemblies.votingRollFailed')); } });
        return () => { current = false; };
    }, [selected, addNotification, t]);

    // The resolutions follow the selected assembly and are reloaded with it
    // after every change, and after attendance is recorded, since their
    // warning compares the votes with the voters present.
    const resolutionsRequest = useRef(0);
    const refreshResolutions = useCallback(() => {
        if (!selectedId) return;
        const request = ++resolutionsRequest.current;
        fetchResolutions(selectedId)
            .then((r) => { if (request === resolutionsRequest.current) setResolutions(r); })
            .catch(() => {
                if (request === resolutionsRequest.current) {
                    setResolutions(null);
                    addNotification(t('assemblies.resolutions.loadFailed'));
                }
            });
    }, [selectedId, addNotification, t]);
    useEffect(() => { refreshResolutions(); }, [selected, refreshResolutions]);
    const shownResolutions = selected && resolutions?.eventId === selected.eventId ? resolutions : null;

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

    const noticeValid = inRange(notice, MAX_NOTICE_DAYS);
    const saveNotice = () => {
        if (!selected || !noticeValid || Number(notice) === selected.noticeDays) return;
        void run(() => updateAssembly(selected.eventId, { noticeDays: Number(notice) }));
    };
    const minAgeValid = inRange(minAge, MAX_VOTING_MIN_AGE);
    const saveMinAge = () => {
        if (!selected || !minAgeValid || Number(minAge) === selected.votingMinAge) return;
        void run(() => updateAssembly(selected.eventId, { votingMinAge: Number(minAge) }));
    };
    const maxQuorumValue = MAX_QUORUM_VALUE[quorumKind];
    const quorumValueValid = quorumKind === 'none' || inRange(quorumValue, maxQuorumValue, 1);
    /** Saves kind and value together once they fit; "none" needs no value. */
    const saveQuorum = (kind: QuorumKind, valueText: string) => {
        if (!selected) return;
        if (kind === 'none') {
            if (selected.quorumKind !== 'none') void run(() => updateAssembly(selected.eventId, { quorumKind: 'none' }));
            return;
        }
        if (!inRange(valueText, MAX_QUORUM_VALUE[kind], 1)) return;
        const value = Number(valueText);
        if (kind === selected.quorumKind && value === selected.quorumValue) return;
        void run(() => updateAssembly(selected.eventId, { quorumKind: kind, quorumValue: value }));
    };
    const changeQuorumKind = (kind: QuorumKind) => {
        // Keep the stored value when switching back to the stored kind.
        const value = kind === selected?.quorumKind && kind !== 'none' ? String(selected.quorumValue) : '';
        setQuorumKind(kind);
        setQuorumValue(value);
        saveQuorum(kind, value);
    };

    const download = (format: ReportFormat) => {
        if (!roll) return;
        downloadVotingRoll(roll.eventId, roll.date, format, i18n.language)
            .catch((e: unknown) => addNotification(t(reportErrorKey(e))));
    };
    // The day of the meeting is a plain date; format it without shifting the time zone.
    const rollDate = roll
        ? new Intl.DateTimeFormat(i18n.language, { dateStyle: 'medium', timeZone: 'UTC' }).format(new Date(`${roll.date}T00:00:00Z`))
        : '';
    // The day the attendance is recorded for: the server's answer, else the
    // assembly's own date, so the list opens even when the quorum failed.
    const sheetDate = !selected ? '' : quorum && quorum.eventId === selected.eventId ? quorum.date : meetingDay(selected);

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
    const minutes = async (a: Assembly) => {
        setDownloading(true);
        try {
            await downloadMinutes(a, i18n.language);
        } catch (e) {
            addNotification(t(statusOf(e) === 409 ? 'assemblies.minutesClubNameMissing' : 'assemblies.minutesFailed'));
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
                        <TextField size="small" type="number" label={t('assemblies.votingMinAge')} value={minAge} disabled={!canEdit}
                                   error={!minAgeValid} helperText={minAgeValid ? t('assemblies.votingMinAgeHelp') : t('assemblies.votingMinAgeInvalid')}
                                   onChange={(e) => setMinAge(e.target.value)} onBlur={saveMinAge}
                                   onKeyDown={(e) => { if (e.key === 'Enter') saveMinAge(); }}
                                   slotProps={{ htmlInput: { min: 0, max: MAX_VOTING_MIN_AGE } }} sx={{ width: 220 }} />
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
                        <Box display="flex" flexDirection="column" gap={1}>
                            <Button variant="outlined" startIcon={<PictureAsPdfOutlined />} disabled={downloading}
                                    onClick={() => void invitation(selected)}>
                                {t('assemblies.invitation')}
                            </Button>
                            <Button variant="outlined" startIcon={<PictureAsPdfOutlined />} disabled={downloading}
                                    onClick={() => void minutes(selected)}>
                                {t('assemblies.minutes')}
                            </Button>
                        </Box>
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
                                    {shownResolutions && (
                                        <ResolutionItems resolutions={shownResolutions.resolutions.filter((r) => r.agendaItemId === item.id)}
                                                         presentCount={shownResolutions.presentCount} canEdit={canEdit}
                                                         onEdit={(resolution) => setResolving({ item, resolution })}
                                                         onApply={setApplying}
                                                         onDelete={(resolution) => {
                                                             if (window.confirm(t('assemblies.resolutions.confirmDelete', { text: resolution.text }))) {
                                                                 void run(() => deleteResolution(selected.eventId, resolution.id));
                                                             }
                                                         }} />
                                    )}
                                </Box>
                                {canEdit && (
                                    <Box display="flex" flexShrink={0}>
                                        <Tooltip title={t('assemblies.resolutions.add')}>
                                            <IconButton size="small" aria-label={t('assemblies.resolutions.add')} onClick={() => setResolving({ item })}><HowToVoteOutlined fontSize="small" /></IconButton>
                                        </Tooltip>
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

                    <Box display="flex" alignItems="center" gap={1} flexWrap="wrap">
                        <Typography variant="h6" component="h2" flexGrow={1}>{t('assemblies.votingRoll')}</Typography>
                        <ReportDownloadButtons disabled={roll?.eventId !== selected.eventId} onDownload={download} />
                    </Box>
                    <Typography variant="body2" color="text.secondary">{t('assemblies.votingRollHint')}</Typography>
                    {roll && roll.eventId === selected.eventId && (
                        <Paper variant="outlined" sx={{ p: 2, display: 'flex', flexDirection: 'column', gap: 1.5 }}>
                            <Typography>
                                {t('assemblies.votingRollSummary', { date: rollDate, eligible: roll.eligible.length, underage: roll.underage })}
                            </Typography>
                            {roll.withoutBirthday.length > 0 && (
                                <Alert severity="warning">
                                    <Typography fontWeight={600}>{t('assemblies.withoutBirthday', { count: roll.withoutBirthday.length })}</Typography>
                                    <Typography variant="body2" mb={0.5}>{t('assemblies.withoutBirthdayHint')}</Typography>
                                    <Typography variant="body2">
                                        {roll.withoutBirthday.map((m) => `${m.lastName}, ${m.firstName} (${m.number})`).join(' · ')}
                                    </Typography>
                                </Alert>
                            )}
                        </Paper>
                    )}

                    <Typography variant="h6" component="h2">{t('assemblies.quorum')}</Typography>
                    <Typography variant="body2" color="text.secondary">{t('assemblies.quorumHint')}</Typography>
                    <Box display="flex" flexWrap="wrap" gap={2} alignItems="flex-start">
                        <TextField select size="small" label={t('assemblies.quorumKind')} value={quorumKind} disabled={!canEdit}
                                   onChange={(e) => changeQuorumKind(e.target.value as QuorumKind)} sx={{ width: 280 }}>
                            {QUORUM_KINDS.map((k) => <MenuItem key={k} value={k}>{t(`assemblies.quorumKinds.${k}`)}</MenuItem>)}
                        </TextField>
                        {quorumKind !== 'none' && (
                            <TextField size="small" type="number" value={quorumValue} disabled={!canEdit}
                                       label={t(quorumKind === 'percent' ? 'assemblies.quorumValuePercent' : 'assemblies.quorumValueCount')}
                                       error={!quorumValueValid}
                                       helperText={quorumValueValid ? t('assemblies.quorumValueHelp') : t('assemblies.quorumValueInvalid', { max: maxQuorumValue })}
                                       onChange={(e) => setQuorumValue(e.target.value)} onBlur={() => saveQuorum(quorumKind, quorumValue)}
                                       onKeyDown={(e) => { if (e.key === 'Enter') saveQuorum(quorumKind, quorumValue); }}
                                       slotProps={{ htmlInput: { min: 1, max: maxQuorumValue } }} sx={{ width: 220 }} />
                        )}
                    </Box>
                    {quorum && quorum.eventId === selected.eventId && (
                        <Paper variant="outlined" sx={{ p: 2, display: 'flex', flexDirection: 'column', gap: 1.5 }} aria-live="polite">
                            <Box display="flex" flexWrap="wrap" gap={{ xs: 2, sm: 4 }} alignItems="center">
                                <QuorumFigure label={t('assemblies.presentEligible')} value={quorum.presentEligible} />
                                <QuorumFigure label={t('assemblies.eligibleTotal')} value={quorum.eligible} />
                                <Box>
                                    <Typography variant="body2" color="text.secondary">{t('assemblies.quorate')}</Typography>
                                    <Chip color={quorum.quorate ? 'success' : 'error'} sx={{ mt: 0.5, fontWeight: 600 }}
                                          label={t(quorum.quorate ? 'assemblies.quorateYes' : 'assemblies.quorateNo')} />
                                </Box>
                            </Box>
                            <Typography variant="body2">
                                {quorum.quorumKind === 'none'
                                    ? t('assemblies.quorumNone')
                                    : t(quorum.quorumKind === 'percent' ? 'assemblies.quorumRequiredPercent' : 'assemblies.quorumRequiredCount',
                                        { required: quorum.required, value: quorum.quorumValue, eligible: quorum.eligible })}
                            </Typography>
                            {quorum.presentWithoutBirthday > 0 && (
                                <Alert severity="warning">{t('assemblies.presentWithoutBirthday', { count: quorum.presentWithoutBirthday })}</Alert>
                            )}
                            {quorum.presentWithoutVote > 0 && (
                                <Typography variant="body2" color="text.secondary">
                                    {t('assemblies.presentWithoutVote', { count: quorum.presentWithoutVote })}
                                </Typography>
                            )}
                        </Paper>
                    )}
                    {quorumFailedFor === selected.eventId && (
                        <Alert severity="error" action={<Button color="inherit" size="small" onClick={refreshQuorum}>{t('assemblies.quorumRetry')}</Button>}>
                            {t('assemblies.quorumFailed')}
                        </Alert>
                    )}
                    {/* Stays usable when the quorum fails to load: the day of the
                        meeting then comes from the assembly itself. */}
                    {showSheet && (
                        <Box>
                            <Button variant="outlined" onClick={() => setSheetOpen((o) => !o)}>
                                {t(sheetOpen ? 'assemblies.hideAttendance' : 'assemblies.showAttendance')}
                            </Button>
                            {sheetOpen && (
                                <Box mt={2}>
                                    <AttendanceSheetView key={`${selected.eventId}|${sheetDate}`} eventId={selected.eventId} date={sheetDate}
                                                         canEdit={canRecord}
                                                         onSaved={() => { refreshQuorum(); refreshResolutions(); }} />
                                </Box>
                            )}
                        </Box>
                    )}
                </Box>
            )}

            {editing && selected && (
                <AgendaItemDialog item={editing === 'new' ? undefined : editing} onClose={() => setEditing(null)}
                                  onSave={async (input) => {
                                      setEditing(null);
                                      await run(() => (editing === 'new'
                                          ? createAgendaItem(selected.eventId, input)
                                          : updateAgendaItem(selected.eventId, editing.id, changedFields<AgendaItemInput>(editing, input))));
                                  }} />
            )}

            {resolving && selected && (
                <ResolutionDialog resolution={resolving.resolution} itemTitle={resolving.item.title}
                                  presentCount={shownResolutions?.presentCount ?? null}
                                  onClose={() => setResolving(null)}
                                  onSave={async (input) => {
                                      const { item, resolution } = resolving;
                                      setResolving(null);
                                      await run(() => (resolution
                                          ? updateResolution(selected.eventId, resolution.id, changedResolution(resolution, input))
                                          : createResolution(selected.eventId, item.id, input)));
                                  }} />
            )}

            {applying && selected && (
                <ApplyElectionDialog resolution={applying} onClose={() => setApplying(null)}
                                     onConfirm={async (removePreviousHolders) => {
                                         try {
                                             const result = await applyElection(selected.eventId, applying.id, removePreviousHolders);
                                             const removed = result.removedMemberIds.length;
                                             addNotification(removed > 0
                                                 ? t('assemblies.elections.appliedRemoved', { count: removed })
                                                 : t('assemblies.elections.applied'));
                                         } catch {
                                             addNotification(t('assemblies.elections.applyFailed'));
                                         }
                                         setApplying(null);
                                         refreshResolutions();
                                     }} />
            )}
        </Box>
    );
}

function QuorumFigure({ label, value }: { label: string; value: number }) {
    return (
        <Box>
            <Typography variant="body2" color="text.secondary">{label}</Typography>
            <Typography variant="h4" component="p" fontWeight={600}>{value}</Typography>
        </Box>
    );
}

function AgendaItemDialog({ item, onClose, onSave }: {
    item?: AgendaItem;
    onClose: () => void;
    onSave: (input: AgendaItemInput) => Promise<void>;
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
                        onClick={() => void onSave({ title: title.trim(), description: description.trim() || null })}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
