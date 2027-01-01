import { useEffect, useState } from 'react';
import {
    Autocomplete,
    Box,
    Button,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    FormControlLabel,
    Grid,
    MenuItem,
    Switch,
    TextField,
} from '@mui/material';
import { useTranslation } from 'react-i18next';
import { canEditAssemblies } from '../../api/assemblies';
import { useAuth } from '../../context/AuthContext';
import { fetchGroups } from '../../api/groups';
import { fetchRoles } from '../../api/roles';
import { fetchSections } from '../../api/sections';
import {
    addDays,
    ClubEvent,
    createEvent,
    EVENT_CATEGORIES,
    EVENT_RECURRENCES,
    EventCategory,
    eventDay,
    EventInput,
    EventRecurrence,
    knownCategory,
    localTimeZone,
    NamedRef,
    updateEvent,
    ymd,
} from '../../api/events';
import { changedFields } from '../../lib/changedFields';

type Props = {
    /** The series to edit, or undefined for a new event. */
    event?: ClubEvent;
    /** Start day for a new event. */
    initialDate?: Date;
    onClose: () => void;
    /** Gets the request that creates the event or changes its edited fields. */
    onSave: (request: () => Promise<ClubEvent>) => Promise<void>;
};

const ids = (list: NamedRef[]) => list.map((ref) => ref.id);
const sameIds = (a: NamedRef[], b: NamedRef[]) => ids(a).sort().join() === ids(b).sort().join();

const pad = (n: number) => String(n).padStart(2, '0');
const localDateTime = (d: Date) => `${ymd(d)}T${pad(d.getHours())}:${pad(d.getMinutes())}`;

export default function EventDialog({ event, initialDate, onClose, onSave }: Props) {
    const { t, i18n } = useTranslation();
    const { appRole } = useAuth();
    // Only administrators and secretaries may create general meetings.
    const categories = EVENT_CATEGORIES.filter((c) => c !== 'assembly' || canEditAssemblies(appRole) || event?.category === 'assembly');
    const [groups, setGroups] = useState<NamedRef[]>([]);
    const [sections, setSections] = useState<NamedRef[]>([]);
    const [roles, setRoles] = useState<NamedRef[]>([]);

    const defaultStart = (() => {
        const d = initialDate ? new Date(initialDate) : new Date();
        d.setHours(18, 0, 0, 0);
        return d;
    })();
    const startDate = event ? new Date(event.start) : defaultStart;
    const endDate = event ? new Date(event.end) : new Date(defaultStart.getTime() + 90 * 60000);

    const [title, setTitle] = useState(event?.title ?? '');
    const [category, setCategory] = useState<EventCategory>(event ? knownCategory(event.category) : 'training');
    const [allDay, setAllDay] = useState(event?.allDay ?? false);
    const [start, setStart] = useState(localDateTime(startDate));
    const [end, setEnd] = useState(localDateTime(endDate));
    // All-day events: the UI shows the last day, the API wants the day after.
    const [startDay, setStartDay] = useState(ymd(startDate));
    const [endDay, setEndDay] = useState(ymd(event?.allDay ? addDays(endDate, -1) : startDate));
    const [location, setLocation] = useState(event?.location ?? '');
    const [description, setDescription] = useState(event?.description ?? '');
    const [recurrence, setRecurrence] = useState<EventRecurrence>(event?.recurrence ?? 'none');
    const [until, setUntil] = useState(event?.recurrenceUntil ?? '');
    const [groupSel, setGroupSel] = useState<NamedRef[]>(event?.groups ?? []);
    const [sectionSel, setSectionSel] = useState<NamedRef[]>(event?.sections ?? []);
    const [roleSel, setRoleSel] = useState<NamedRef[]>(event?.roles ?? []);
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        fetchGroups().then(setGroups).catch(() => undefined);
        fetchSections().then(setSections).catch(() => undefined);
        fetchRoles().then(setRoles).catch(() => undefined);
    }, []);

    // Compared with what the dialog showed before anybody edited it: the inputs
    // leave out seconds, so a stored time that has them is not a change.
    const sameStart = allDay === event?.allDay && (allDay ? startDay === ymd(startDate) : start === localDateTime(startDate));
    const sameEnd = allDay === event?.allDay && (allDay ? endDay === ymd(addDays(endDate, -1)) : end === localDateTime(endDate));
    const timesChanged = !sameStart || !sameEnd;
    const startValue = sameStart ? startDate : allDay ? new Date(`${startDay}T00:00`) : new Date(start);
    const endValue = sameEnd ? endDate : allDay ? addDays(new Date(`${endDay}T00:00`), 1) : new Date(end);

    // A general meeting never recurs. Two devices can still make it a series:
    // then the stored recurrence can only be kept as it is or removed.
    const assembly = category === 'assembly';
    const recurringAssembly = assembly && event?.category === 'assembly' && event.recurrence !== 'none';
    const effectiveRecurrence: EventRecurrence = !assembly ? recurrence
        : recurringAssembly && recurrence !== 'none' ? event.recurrence : 'none';
    const enteredUntil = recurringAssembly ? event.recurrenceUntil ?? '' : until;
    const effectiveUntil = effectiveRecurrence === 'none' ? '' : enteredUntil;
    const shownUntil = event?.recurrence === 'none' ? '' : event?.recurrenceUntil ?? '';
    const seriesChanged = effectiveRecurrence !== event?.recurrence || effectiveUntil !== shownUntil;

    // The times are entered in the time zone of this computer; UTC is what an
    // event has whose time zone nobody chose. It is saved only with the times.
    const timeZone = event?.timeZone && event.timeZone !== 'UTC' ? event.timeZone : localTimeZone();
    const savedTimeZone = event && !timesChanged ? event.timeZone : timeZone;
    const firstDay = eventDay(startValue, savedTimeZone);

    // Stored values of another device that would be refused here do not block
    // changing the other fields.
    const timesValid = !timesChanged || (!Number.isNaN(startValue.getTime()) && !Number.isNaN(endValue.getTime()) && endValue >= startValue);
    const untilValid = !(timesChanged || seriesChanged) || !effectiveUntil || effectiveUntil >= firstDay;
    // The day can differ from the one entered when the event has another time zone.
    const untilError = () => t(firstDay === ymd(startValue) ? 'events.untilBeforeStart' : 'events.untilBeforeStartInZone', {
        date: new Date(`${firstDay}T00:00`).toLocaleDateString(i18n.language), zone: savedTimeZone,
    });
    const titleValid = title.trim() !== '' || title.trim() === event?.title.trim();
    const valid = titleValid && timesValid && untilValid;

    const save = async () => {
        const texts = { title: title.trim(), category, location: location.trim() || null, description: description.trim() || null };
        const times = () => ({ start: startValue.toISOString(), end: endValue.toISOString(), allDay, timeZone });
        const series = { recurrence: effectiveRecurrence, recurrenceUntil: effectiveUntil || null };
        const request = () => {
            if (!event) {
                return createEvent({ ...texts, ...times(), ...series, groupIds: ids(groupSel), sectionIds: ids(sectionSel), roleIds: ids(roleSel) });
            }
            // An unknown category is shown as `other`; the form trims the
            // texts. Neither is a change.
            const shown = {
                title: event.title.trim(), category: knownCategory(event.category),
                location: event.location?.trim() ?? null, description: event.description?.trim() ?? null,
            };
            const changed: Partial<EventInput> = {
                ...changedFields<Partial<EventInput>>(shown, texts),
                // Each group belongs together, so that the values of two
                // versions are not mixed.
                ...(timesChanged ? times() : {}),
                ...(seriesChanged ? series : {}),
            };
            if (!sameIds(groupSel, event.groups)) changed.groupIds = ids(groupSel);
            if (!sameIds(sectionSel, event.sections)) changed.sectionIds = ids(sectionSel);
            if (!sameIds(roleSel, event.roles)) changed.roleIds = ids(roleSel);
            return updateEvent(event.id, changed);
        };
        setSaving(true);
        try {
            await onSave(request);
        } finally {
            setSaving(false);
        }
    };

    const audience = (label: string, options: NamedRef[], value: NamedRef[], set: (v: NamedRef[]) => void) => (
        <Autocomplete multiple size="small" options={options} value={value} getOptionLabel={(o) => o.name}
                      isOptionEqualToValue={(a, b) => a.id === b.id} onChange={(_e, v) => set(v)}
                      renderInput={(p) => <TextField {...p} label={label} />} />
    );

    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="sm">
            <DialogTitle>{event ? t('events.edit') : t('events.add')}</DialogTitle>
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <TextField autoFocus required label={t('events.fields.title')} value={title} onChange={(e) => setTitle(e.target.value)} />
                    <Grid container spacing={2} alignItems="center">
                        <Grid size={{ xs: 12, sm: 6 }}>
                            <TextField select fullWidth label={t('events.fields.category')} value={category}
                                       onChange={(e) => setCategory(e.target.value as EventCategory)}>
                                {categories.map((c) => <MenuItem key={c} value={c}>{t(`events.category.${c}`)}</MenuItem>)}
                            </TextField>
                        </Grid>
                        <Grid size={{ xs: 12, sm: 6 }}>
                            <FormControlLabel control={<Switch checked={allDay} onChange={(e) => setAllDay(e.target.checked)} />}
                                              label={t('events.fields.allDay')} />
                        </Grid>
                        {allDay ? <>
                            <Grid size={{ xs: 12, sm: 6 }}>
                                <TextField fullWidth type="date" label={t('events.fields.startDay')} value={startDay}
                                           onChange={(e) => {
                                               setStartDay(e.target.value);
                                               if (endDay < e.target.value) setEndDay(e.target.value);
                                           }} slotProps={{ inputLabel: { shrink: true } }} />
                            </Grid>
                            <Grid size={{ xs: 12, sm: 6 }}>
                                <TextField fullWidth type="date" label={t('events.fields.endDay')} value={endDay} error={!timesValid}
                                           onChange={(e) => setEndDay(e.target.value)} slotProps={{ inputLabel: { shrink: true } }} />
                            </Grid>
                        </> : <>
                            <Grid size={{ xs: 12, sm: 6 }}>
                                <TextField fullWidth type="datetime-local" label={t('events.fields.start')} value={start}
                                           onChange={(e) => {
                                               // Keep the duration when the start moves.
                                               const duration = new Date(end).getTime() - new Date(start).getTime();
                                               setStart(e.target.value);
                                               const s = new Date(e.target.value);
                                               if (!Number.isNaN(s.getTime()) && duration >= 0) setEnd(localDateTime(new Date(s.getTime() + duration)));
                                           }} slotProps={{ inputLabel: { shrink: true } }} />
                            </Grid>
                            <Grid size={{ xs: 12, sm: 6 }}>
                                <TextField fullWidth type="datetime-local" label={t('events.fields.end')} value={end} error={!timesValid}
                                           helperText={!timesValid ? t('events.endBeforeStart') : undefined}
                                           onChange={(e) => setEnd(e.target.value)} slotProps={{ inputLabel: { shrink: true } }} />
                            </Grid>
                        </>}
                        <Grid size={{ xs: 12, sm: 6 }}>
                            <TextField select fullWidth label={t('events.fields.recurrence')} value={effectiveRecurrence}
                                       disabled={assembly && !recurringAssembly}
                                       helperText={!assembly ? undefined
                                           : t(effectiveRecurrence === 'none' ? 'events.assemblyNoRecurrence' : 'events.assemblyRecurs')}
                                       onChange={(e) => setRecurrence(e.target.value as EventRecurrence)}>
                                {/* A recurrence of a newer version has no text here. */}
                                {(recurringAssembly ? ['none', event.recurrence] : EVENT_RECURRENCES).map((r) => (
                                    <MenuItem key={r} value={r}>{t(`events.recurrence.${r}`, { defaultValue: r })}</MenuItem>
                                ))}
                            </TextField>
                        </Grid>
                        <Grid size={{ xs: 12, sm: 6 }}>
                            {effectiveRecurrence !== 'none' && (!recurringAssembly || effectiveUntil) && (
                                <TextField fullWidth type="date" label={t('events.fields.until')} value={effectiveUntil} error={!untilValid}
                                           disabled={recurringAssembly} onChange={(e) => setUntil(e.target.value)}
                                           helperText={!untilValid ? untilError() : recurringAssembly ? undefined : t('events.untilHelp')}
                                           slotProps={{ inputLabel: { shrink: true } }} />
                            )}
                        </Grid>
                    </Grid>
                    <TextField label={t('events.fields.location')} value={location} onChange={(e) => setLocation(e.target.value)} />
                    <TextField multiline minRows={2} label={t('events.fields.description')} value={description}
                               onChange={(e) => setDescription(e.target.value)} />
                    {audience(t('events.fields.groups'), groups, groupSel, setGroupSel)}
                    {audience(t('events.fields.sections'), sections, sectionSel, setSectionSel)}
                    {audience(t('events.fields.roles'), roles, roleSel, setRoleSel)}
                    <Box sx={{ color: 'text.secondary', fontSize: '0.85rem' }}>{t('events.audienceHelp')}</Box>
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={!valid || saving} onClick={() => void save()}>{t('buttons.save')}</Button>
            </DialogActions>
        </Dialog>
    );
}
