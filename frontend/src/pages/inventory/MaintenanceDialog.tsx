import { useCallback, useEffect, useRef, useState } from 'react';
import {
    Box,
    Button,
    Checkbox,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    Divider,
    FormControlLabel,
    Grid,
    IconButton,
    List,
    ListItem,
    ListItemText,
    MenuItem,
    TextField,
    Typography,
} from '@mui/material';
import { Add, Delete, Edit } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import { useNotification } from '../../context/NotificationContext';
import { useAuth } from '../../context/AuthContext';
import { usePermission } from '../../context/CollaborationContext';
import { canEditData, InventoryItem } from '../../api/types';
import { fetchInventoryItemTasks, saveTask, Task, TaskInput } from '../../api/tasks';
import CheckedTextField from '../../components/common/CheckedTextField';
import TaskDialog from '../tasks/TaskDialog';
import {
    CONDITIONS,
    deleteMaintenance,
    fetchItemMaintenance,
    ItemCondition,
    ItemStatus,
    ItemStatusInput,
    Maintenance,
    MaintenanceState,
    recordMaintenance,
    setItemStatus,
} from '../../api/maintenance';
import { changedFields } from '../../lib/changedFields';
import { entriesReadable } from '../../lib/entriesReadable';

type Props = {
    item: InventoryItem;
    state?: MaintenanceState;
    canEdit: boolean;
    /** May book the cost as an expense (treasurer with cash book access). */
    canBook: boolean;
    onClose: () => void;
    onChanged: () => void;
};

const today = () => new Date().toISOString().slice(0, 10);

export default function MaintenanceDialog({ item, state, canEdit, canBook, onClose, onChanged }: Props) {
    const { t, i18n } = useTranslation();
    const { addNotification } = useNotification();
    // The status the form was filled with; only fields that differ from it are saved.
    const [loaded, setLoaded] = useState<ItemStatus>(state ?? { condition: 'ready' });
    const [condition, setCondition] = useState<ItemCondition>(loaded.condition);
    const [interval, setIntervalMonths] = useState(loaded.intervalMonths?.toString() ?? '');
    const [nextDue, setNextDue] = useState(loaded.nextDue ?? '');
    const showStatus = useCallback((status: ItemStatus) => {
        setLoaded(status);
        setCondition(status.condition);
        setIntervalMonths(status.intervalMonths?.toString() ?? '');
        setNextDue(status.nextDue ?? '');
    }, []);
    // Status and new entry are saved on their own, so each checks only its own fields.
    const statusRef = useRef<HTMLFieldSetElement>(null);
    const recordRef = useRef<HTMLDivElement>(null);
    const [history, setHistory] = useState<Maintenance[]>([]);

    const [date, setDate] = useState(today());
    const [performedBy, setPerformedBy] = useState('');
    const [note, setNote] = useState('');
    const [cost, setCost] = useState('');
    const [after, setAfter] = useState<ItemCondition | ''>(state && state.condition !== 'ready' ? 'ready' : '');
    const [book, setBook] = useState(false);

    const reload = useCallback(() => {
        fetchItemMaintenance(item.id).then(setHistory).catch(() => addNotification(t('inventory.maintenance.loadFailed')));
    }, [item.id, addNotification, t]);
    useEffect(reload, [reload]);

    // Tasks belong to the members data: reading them needs `members.core`,
    // creating or linking one needs write access to it (the default role
    // "equipment manager" only reads it).
    const { appRole } = useAuth();
    const membersCore = usePermission('membersCore');
    const canReadTasks = membersCore !== 'none';
    const canWriteTasks = canEditData(appRole) && membersCore === 'write';
    const [tasks, setTasks] = useState<Task[]>([]);
    const [editingTask, setEditingTask] = useState<Partial<Task> | null>(null);
    const reloadTasks = useCallback(() => {
        if (!canReadTasks) return;
        fetchInventoryItemTasks(item.id).then(setTasks).catch(() => addNotification(t('inventory.tasks.loadFailed')));
    }, [item.id, canReadTasks, addNotification, t]);
    useEffect(reloadTasks, [reloadTasks]);
    const saveEditedTask = async (task: Partial<Task>, input: TaskInput) => {
        setEditingTask(null);
        try {
            await saveTask(task, input);
        } catch {
            addNotification(t('tasks.saveFailed'));
        }
        reloadTasks();
    };

    const fail = () => addNotification(t('inventory.maintenance.saveFailed'));
    const intervalValid = interval === '' || (Number.isInteger(Number(interval)) && Number(interval) > 0);
    const costValue = cost === '' ? undefined : Number(cost);
    const costValid = costValue === undefined || (Number.isFinite(costValue) && costValue >= 0);
    const formatDate = (d?: string) => d ? new Date(`${d}T00:00:00`).toLocaleDateString(i18n.language) : '–';

    const saveStatus = () => {
        if (!entriesReadable(statusRef.current)) return;
        // null clears a field; undefined would be left out of the request and keep it.
        const form: ItemStatusInput = { condition, intervalMonths: interval ? Number(interval) : null, nextDue: nextDue || null };
        setItemStatus(item.id, changedFields<Partial<ItemStatusInput>>(loaded, form)).then((saved) => {
            showStatus(saved);
            onChanged();
        }).catch(fail);
    };

    const record = () => {
        if (!entriesReadable(recordRef.current)) return;
        recordMaintenance(item.id, {
            date, performedBy: performedBy || undefined, note: note || undefined, cost: costValue,
            condition: after || undefined,
            bookExpense: book && costValue ? {
                description: t('inventory.maintenance.expenseDescription', { name: item.name }),
                category: t('inventory.maintenance.expenseCategory'),
            } : undefined,
        }).then(() => {
            setPerformedBy('');
            setNote('');
            setCost('');
            setBook(false);
            if (book && costValue) addNotification(t('inventory.maintenance.expenseBooked'));
            reload();
            onChanged();
        }).catch(fail);
    };

    // Recording a maintenance moves the due date and may change the condition;
    // keep the status form in sync with the saved state.
    useEffect(() => {
        if (state) showStatus(state);
    }, [state, showStatus]);

    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="md">
            <DialogTitle>{t('inventory.maintenance.title', { name: item.name })}</DialogTitle>
            <DialogContent>
                <Typography variant="subtitle2" sx={{ mt: 1, mb: 1 }}>{t('inventory.maintenance.status')}</Typography>
                <Box ref={statusRef} component="fieldset" disabled={!canEdit} sx={{ border: 0, p: 0, m: 0, minWidth: 0 }}>
                    <Grid container spacing={2} alignItems="center">
                        <Grid size={{ xs: 12, sm: 4 }}>
                            <TextField select fullWidth size="small" label={t('inventory.maintenance.condition')} value={condition}
                                       disabled={!canEdit} onChange={(e) => setCondition(e.target.value as ItemCondition)}>
                                {CONDITIONS.map((c) => <MenuItem key={c} value={c}>{t(`inventory.condition.${c}`)}</MenuItem>)}
                            </TextField>
                        </Grid>
                        <Grid size={{ xs: 6, sm: 3 }}>
                            <CheckedTextField fullWidth size="small" type="number" label={t('inventory.maintenance.interval')}
                                              value={interval} error={!intervalValid} onChange={(e) => setIntervalMonths(e.target.value)}
                                              slotProps={{ htmlInput: { min: 1 } }} />
                        </Grid>
                        <Grid size={{ xs: 6, sm: 3 }}>
                            <CheckedTextField fullWidth size="small" type="date" label={t('inventory.maintenance.nextDue')} value={nextDue}
                                              onChange={(e) => setNextDue(e.target.value)} slotProps={{ inputLabel: { shrink: true } }} />
                        </Grid>
                        <Grid size={{ xs: 12, sm: 2 }}>
                            {canEdit && <Button fullWidth variant="outlined" disabled={!intervalValid} onClick={saveStatus}>{t('buttons.save')}</Button>}
                        </Grid>
                    </Grid>
                </Box>
                {condition !== 'ready' && (
                    <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>{t('inventory.maintenance.notLendable')}</Typography>
                )}

                {canEdit && <>
                    <Divider sx={{ my: 3 }} />
                    <Typography variant="subtitle2" sx={{ mb: 1 }}>{t('inventory.maintenance.record')}</Typography>
                    <Grid ref={recordRef} container spacing={2}>
                        <Grid size={{ xs: 12, sm: 4 }}>
                            <CheckedTextField fullWidth size="small" type="date" required label={t('inventory.maintenance.date')} value={date}
                                              onChange={(e) => setDate(e.target.value)} slotProps={{ inputLabel: { shrink: true } }} />
                        </Grid>
                        <Grid size={{ xs: 12, sm: 4 }}>
                            <TextField fullWidth size="small" label={t('inventory.maintenance.performedBy')} value={performedBy}
                                       onChange={(e) => setPerformedBy(e.target.value)} />
                        </Grid>
                        <Grid size={{ xs: 12, sm: 4 }}>
                            <CheckedTextField fullWidth size="small" type="number" label={t('inventory.maintenance.cost')} value={cost}
                                              error={!costValid} onChange={(e) => setCost(e.target.value)} slotProps={{ htmlInput: { min: 0, step: '0.01' } }} />
                        </Grid>
                        <Grid size={{ xs: 12, sm: 8 }}>
                            <TextField fullWidth size="small" label={t('inventory.maintenance.note')} value={note}
                                       onChange={(e) => setNote(e.target.value)} />
                        </Grid>
                        <Grid size={{ xs: 12, sm: 4 }}>
                            <TextField select fullWidth size="small" label={t('inventory.maintenance.conditionAfter')} value={after}
                                       onChange={(e) => setAfter(e.target.value as ItemCondition | '')}>
                                <MenuItem value="">{t('inventory.maintenance.unchanged')}</MenuItem>
                                {CONDITIONS.map((c) => <MenuItem key={c} value={c}>{t(`inventory.condition.${c}`)}</MenuItem>)}
                            </TextField>
                        </Grid>
                        <Grid size={{ xs: 12, sm: 8 }}>
                            {canBook && (
                                <FormControlLabel control={<Checkbox checked={book} disabled={!costValue} onChange={(e) => setBook(e.target.checked)} />}
                                                  label={t('inventory.maintenance.bookExpense')} />
                            )}
                        </Grid>
                        <Grid size={{ xs: 12, sm: 4 }} display="flex" justifyContent="flex-end" alignItems="center">
                            <Button variant="contained" disabled={!date || !costValid} onClick={record}>{t('inventory.maintenance.add')}</Button>
                        </Grid>
                    </Grid>
                    {state?.intervalMonths && (
                        <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>
                            {t('inventory.maintenance.movesDue', { count: state.intervalMonths })}
                        </Typography>
                    )}
                </>}

                {canReadTasks && <>
                    <Divider sx={{ my: 3 }} />
                    <Box display="flex" alignItems="center" gap={1}>
                        <Typography variant="subtitle2" sx={{ flexGrow: 1 }}>{t('inventory.tasks.title')}</Typography>
                        <Button size="small" startIcon={<Add />} disabled={!canWriteTasks}
                                onClick={() => setEditingTask({
                                    status: 'open', recurrence: 'none',
                                    linkedInventoryItem: { id: item.id, name: item.name, removed: false },
                                })}>
                            {t('tasks.add')}
                        </Button>
                    </Box>
                    {!canWriteTasks && (
                        <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>{t('inventory.tasks.noPermission')}</Typography>
                    )}
                    {tasks.length === 0 && (
                        <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>{t('inventory.tasks.empty')}</Typography>
                    )}
                    <List dense>
                        {tasks.map((task) => (
                            <ListItem key={task.id} disableGutters secondaryAction={canWriteTasks && (
                                <IconButton edge="end" aria-label={t('tasks.edit')} onClick={() => setEditingTask(task)}>
                                    <Edit fontSize="small" />
                                </IconButton>
                            )}>
                                <ListItemText
                                    primary={task.title}
                                    slotProps={{ primary: { sx: { textDecoration: task.status === 'done' ? 'line-through' : 'none' } } }}
                                    secondary={[
                                        t(`tasks.status.${task.status}`),
                                        task.dueDate && `${t('tasks.columns.due')}: ${formatDate(task.dueDate)}`,
                                        task.overdue && t('tasks.overdue'),
                                    ].filter(Boolean).join(' · ')} />
                            </ListItem>
                        ))}
                    </List>
                </>}

                <Divider sx={{ my: 3 }} />
                <Typography variant="subtitle2">{t('inventory.maintenance.history')}</Typography>
                {history.length === 0 && (
                    <Typography variant="body2" color="text.secondary" sx={{ mt: 1 }}>{t('inventory.maintenance.noHistory')}</Typography>
                )}
                <List dense>
                    {history.map((m) => (
                        <ListItem key={m.id} disableGutters secondaryAction={canEdit && (
                            <IconButton edge="end" aria-label={t('tooltips.delete')} onClick={() => {
                                if (window.confirm(t('inventory.maintenance.confirmDelete'))) {
                                    deleteMaintenance(m.id).then(() => { reload(); onChanged(); }).catch(fail);
                                }
                            }}><Delete fontSize="small" /></IconButton>
                        )}>
                            <ListItemText
                                primary={[formatDate(m.date), m.performedBy, m.note].filter(Boolean).join(' · ')}
                                secondary={m.cost !== undefined
                                    ? `${m.cost.toLocaleString(i18n.language, { style: 'currency', currency: 'EUR' })}${m.transactionId ? ` · ${t('inventory.maintenance.booked')}` : ''}`
                                    : undefined} />
                        </ListItem>
                    ))}
                </List>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.close')}</Button>
            </DialogActions>
            {editingTask && <TaskDialog task={editingTask} onClose={() => setEditingTask(null)} onSave={(input) => saveEditedTask(editingTask, input)} />}
        </Dialog>
    );
}
