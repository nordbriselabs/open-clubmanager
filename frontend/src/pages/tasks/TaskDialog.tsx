import { useEffect, useRef, useState } from 'react';
import {
    Autocomplete,
    Box,
    Button,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    MenuItem,
    TextField,
} from '@mui/material';
import { useTranslation } from 'react-i18next';
import { usePermission } from '../../context/CollaborationContext';
import CheckedTextField from '../../components/common/CheckedTextField';
import LoadError from '../../components/common/LoadError';
import { useMembers } from '../../hooks/useMembers';
import { fetchRoles } from '../../api/roles';
import { fetchInventoryItems } from '../../api/inventory';
import { Member, Role } from '../../api/types';
import { addDays, fetchOccurrences, ymd } from '../../api/events';
import {
    eventLinkLabel,
    inventoryLinkLabel,
    Task,
    TaskEventLink,
    TaskInput,
    TaskInventoryLink,
    TaskRecurrence,
    TaskStatus,
} from '../../api/tasks';
import { entriesReadable } from '../../lib/entriesReadable';

export const STATUSES: TaskStatus[] = ['open', 'in_progress', 'done'];
const RECURRENCES: TaskRecurrence[] = ['none', 'weekly', 'monthly', 'yearly'];
// Events offered for a link: from a month ago to a year ahead (the API
// expands at most 400 days).
const EVENT_PAST_DAYS = 30;
const EVENT_FUTURE_DAYS = 365;

/** Events that can be linked, one entry per event (series), by next start. */
async function fetchLinkableEvents(): Promise<TaskEventLink[]> {
    const today = new Date();
    const occurrences = await fetchOccurrences(ymd(addDays(today, -EVENT_PAST_DAYS)), ymd(addDays(today, EVENT_FUTURE_DAYS)));
    const seen = new Map<string, TaskEventLink>();
    for (const o of occurrences) {
        if (!seen.has(o.eventId)) seen.set(o.eventId, { id: o.eventId, title: o.title, startsAt: o.start, allDay: o.allDay, removed: false });
    }
    return [...seen.values()];
}

/** Inventory items that can be linked, by name. */
async function fetchLinkableItems(): Promise<TaskInventoryLink[]> {
    const items = await fetchInventoryItems();
    return items
        .map((i) => ({ id: i.id, name: i.name, removed: false }))
        .sort((a, b) => a.name.localeCompare(b.name));
}

type Props = {
    /** The task to edit, or the preset fields of a new task (no `id`). */
    task: Partial<Task>;
    onClose: () => void;
    /** Gets the whole form; saveTask sends only what differs from task. */
    onSave: (t: TaskInput) => Promise<void>;
};

export default function TaskDialog({ task, onClose, onSave }: Props) {
    const { t, i18n } = useTranslation();
    // Without read access to the inventory the item list cannot be loaded; an
    // existing link can then only be kept or released.
    const canSeeInventory = usePermission('inventory') !== 'none';
    const { members, loaded } = useMembers();
    const contentRef = useRef<HTMLDivElement>(null);
    const [roles, setRoles] = useState<Role[]>([]);
    const [events, setEvents] = useState<TaskEventLink[]>([]);
    const [items, setItems] = useState<TaskInventoryLink[]>([]);
    const [eventId, setEventId] = useState(task.linkedEvent?.id ?? '');
    const [itemId, setItemId] = useState(task.linkedInventoryItem?.id ?? '');
    const [title, setTitle] = useState(task.title ?? '');
    const [description, setDescription] = useState(task.description ?? '');
    const [due, setDue] = useState(task.dueDate ?? '');
    const [status, setStatus] = useState<TaskStatus>(task.status ?? 'open');
    const [recurrence, setRecurrence] = useState<TaskRecurrence>(task.recurrence ?? 'none');
    const [assigneeType, setAssigneeType] = useState<'none' | 'member' | 'role'>(
        task.assigneeMember ? 'member' : task.assigneeRole ? 'role' : 'none');
    const [memberId, setMemberId] = useState(task.assigneeMember?.id ?? '');
    const [roleId, setRoleId] = useState(task.assigneeRole?.id ?? '');
    const [linkedId, setLinkedId] = useState(task.linkedMember?.id ?? '');

    useEffect(() => {
        fetchRoles().then(setRoles).catch(() => undefined);
        fetchLinkableEvents().then(setEvents).catch(() => undefined);
        if (canSeeInventory) fetchLinkableItems().then(setItems).catch(() => undefined);
    }, [canSeeInventory]);

    const memberLabel = (m: Member) => `${m.firstName} ${m.lastName} (${m.number})`;
    const recurrenceNeedsDue = recurrence !== 'none' && !due;
    // The current link stays selectable even when its event was deleted or
    // lies outside the offered range.
    const current = task.linkedEvent;
    const eventOptions = current && !events.some((e) => e.id === current.id) ? [current, ...events] : events;
    const selectedEvent = eventOptions.find((e) => e.id === eventId) ?? null;
    const eventLabel = (e: TaskEventLink) => eventLinkLabel(e, t('tasks.eventRemoved'), i18n.language);
    // Likewise the current item stays selectable when it was deleted or is
    // not on this device.
    const currentItem = task.linkedInventoryItem;
    const itemOptions = currentItem && !items.some((i) => i.id === currentItem.id) ? [currentItem, ...items] : items;
    const selectedItem = itemOptions.find((i) => i.id === itemId) ?? null;
    const itemLabel = (i: TaskInventoryLink) => inventoryLinkLabel(i, t('tasks.inventoryItemRemoved'));
    const itemHelp = selectedItem?.removed
        ? t('tasks.inventoryItemRemovedHelp')
        : (!canSeeInventory ? t('tasks.inventoryNoAccess') : undefined);

    const save = () => {
        if (!entriesReadable(contentRef.current)) return;
        void onSave({
            title: title.trim(), description: description.trim() || null, dueDate: due || null, status, recurrence,
            assigneeMemberId: assigneeType === 'member' ? memberId : null,
            assigneeRoleId: assigneeType === 'role' ? roleId : null,
            linkedMemberId: linkedId || null,
            linkedEventId: eventId || null,
            linkedInventoryItemId: itemId || null,
        });
    };

    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="sm">
            <DialogTitle>{task.id ? t('tasks.edit') : t('tasks.add')}</DialogTitle>
            <DialogContent ref={contentRef}>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <TextField autoFocus required label={t('tasks.columns.title')} value={title} onChange={(e) => setTitle(e.target.value)} />
                    <TextField multiline minRows={2} label={t('tasks.description')} value={description} onChange={(e) => setDescription(e.target.value)} />
                    <Box display="flex" gap={2}>
                        <CheckedTextField type="date" label={t('tasks.columns.due')} value={due} onChange={(e) => setDue(e.target.value)}
                                          slotProps={{ inputLabel: { shrink: true } }} sx={{ flex: 1 }} />
                        <TextField select label={t('tasks.columns.status')} value={status} onChange={(e) => setStatus(e.target.value as TaskStatus)} sx={{ flex: 1 }}>
                            {STATUSES.map((s) => <MenuItem key={s} value={s}>{t(`tasks.status.${s}`)}</MenuItem>)}
                        </TextField>
                    </Box>
                    <TextField select label={t('tasks.columns.recurrence')} value={recurrence} error={recurrenceNeedsDue}
                               helperText={recurrenceNeedsDue ? t('tasks.recurrenceNeedsDue') : undefined}
                               onChange={(e) => setRecurrence(e.target.value as TaskRecurrence)}>
                        {RECURRENCES.map((r) => <MenuItem key={r} value={r}>{r === 'none' ? t('tasks.recurrence.none') : t(`tasks.recurrence.${r}`)}</MenuItem>)}
                    </TextField>
                    <TextField select label={t('tasks.assignTo')} value={assigneeType} onChange={(e) => setAssigneeType(e.target.value as 'none' | 'member' | 'role')}>
                        <MenuItem value="none">{t('tasks.assignNone')}</MenuItem>
                        <MenuItem value="member">{t('tasks.assignMember')}</MenuItem>
                        <MenuItem value="role">{t('tasks.assignRole')}</MenuItem>
                    </TextField>
                    {/* Once for both member fields below. */}
                    <LoadError loaded={loaded} message={t('memberPicker.loadFailed')} />
                    {assigneeType === 'member' && (
                        <Autocomplete options={members} value={members.find((m) => m.id === memberId) ?? null}
                                      onChange={(_e, v) => setMemberId(v?.id ?? '')} getOptionLabel={memberLabel}
                                      renderInput={(p) => <TextField {...p} label={t('tasks.assignMember')} />} />
                    )}
                    {assigneeType === 'role' && (
                        <Autocomplete options={roles} value={roles.find((r) => r.id === roleId) ?? null}
                                      onChange={(_e, v) => setRoleId(v?.id ?? '')} getOptionLabel={(r) => r.name}
                                      renderInput={(p) => <TextField {...p} label={t('tasks.assignRole')} />} />
                    )}
                    <Autocomplete options={members} value={members.find((m) => m.id === linkedId) ?? null}
                                  onChange={(_e, v) => setLinkedId(v?.id ?? '')} getOptionLabel={memberLabel}
                                  renderInput={(p) => <TextField {...p} label={t('tasks.linkedMember')} />} />
                    <Autocomplete options={eventOptions} value={selectedEvent} getOptionLabel={eventLabel}
                                  isOptionEqualToValue={(a, b) => a.id === b.id}
                                  getOptionDisabled={(e) => e.removed}
                                  onChange={(_e, v) => setEventId(v?.id ?? '')}
                                  renderInput={(p) => (
                                      <TextField {...p} label={t('tasks.linkedEvent')}
                                                 error={selectedEvent?.removed}
                                                 helperText={selectedEvent?.removed ? t('tasks.eventRemovedHelp') : undefined} />
                                  )} />
                    <Autocomplete options={itemOptions} value={selectedItem} getOptionLabel={itemLabel}
                                  isOptionEqualToValue={(a, b) => a.id === b.id}
                                  getOptionDisabled={(i) => i.removed}
                                  onChange={(_e, v) => setItemId(v?.id ?? '')}
                                  renderInput={(p) => (
                                      <TextField {...p} label={t('tasks.linkedInventoryItem')}
                                                 error={selectedItem?.removed}
                                                 helperText={itemHelp} />
                                  )} />
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={!title.trim() || recurrenceNeedsDue ||
                    (assigneeType === 'member' && !memberId) || (assigneeType === 'role' && !roleId)}
                        onClick={save}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
