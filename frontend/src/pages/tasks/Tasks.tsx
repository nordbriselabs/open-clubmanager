import { useCallback, useEffect, useState } from 'react';
import {
    Box,
    Button,
    Chip,
    IconButton,
    MenuItem,
    Select,
    ToggleButton,
    ToggleButtonGroup,
} from '@mui/material';
import { Add, Delete, Edit, TaskAltOutlined } from '@mui/icons-material';
import { DataGrid, GridColDef } from '@mui/x-data-grid';
import { useTranslation } from 'react-i18next';
import PageHeader from '../../components/common/PageHeader';
import { useAuth } from '../../context/AuthContext';
import { usePermission } from '../../context/CollaborationContext';
import { useNotification } from '../../context/NotificationContext';
import { canEditData } from '../../api/types';
import {
    createTask,
    deleteTask,
    eventLinkLabel,
    fetchTasks,
    inventoryLinkLabel,
    Task,
    TaskFilter,
    TaskStatus,
    taskToInput,
    updateTask,
} from '../../api/tasks';
import TaskDialog, { STATUSES } from './TaskDialog';

const FILTERS: TaskFilter[] = ['all', 'mine', 'overdue', 'done'];

export default function Tasks() {
    const { t, i18n } = useTranslation();
    const { appRole } = useAuth();
    const { addNotification } = useNotification();
    const area = usePermission('membersCore');
    const canEdit = canEditData(appRole) && area === 'write';

    const [filter, setFilter] = useState<TaskFilter>('all');
    const [tasks, setTasks] = useState<Task[]>([]);
    const [editing, setEditing] = useState<Partial<Task> | null>(null);

    const reload = useCallback(async () => {
        try {
            setTasks(await fetchTasks(filter));
        } catch {
            addNotification(t('tasks.loadFailed'));
        }
    }, [filter, addNotification, t]);

    useEffect(() => { void reload(); }, [reload]);

    const run = async (fn: () => Promise<unknown>) => {
        try {
            await fn();
            await reload();
        } catch {
            addNotification(t('tasks.saveFailed'));
            await reload();
        }
    };

    const cols: GridColDef<Task>[] = [
        {
            field: 'title', headerName: t('tasks.columns.title'), flex: 1.5, minWidth: 170,
            renderCell: ({ row }) => (
                <Box sx={{ textDecoration: row.status === 'done' ? 'line-through' : 'none' }}>{row.title}</Box>
            ),
        },
        {
            field: 'status', headerName: t('tasks.columns.status'), width: 130,
            renderCell: ({ row }) => canEdit ? (
                <Select size="small" variant="standard" value={row.status} disableUnderline
                        onChange={(e) => run(() => updateTask(row.id, { ...taskToInput(row), status: e.target.value as TaskStatus }))}>
                    {STATUSES.map((s) => <MenuItem key={s} value={s}>{t(`tasks.status.${s}`)}</MenuItem>)}
                </Select>
            ) : t(`tasks.status.${row.status}`),
        },
        {
            field: 'dueDate', headerName: t('tasks.columns.due'), width: 160,
            renderCell: ({ row }) => (
                <>
                    {row.dueDate ? new Date(`${row.dueDate}T00:00:00`).toLocaleDateString(i18n.language) : '–'}
                    {row.overdue && <Chip size="small" color="error" label={t('tasks.overdue')} sx={{ ml: 1 }} />}
                </>
            ),
        },
        {
            field: 'assignee', headerName: t('tasks.columns.assignee'), flex: 1, minWidth: 130,
            valueGetter: (_v, r) => r.assigneeMember ? `${r.assigneeMember.firstName} ${r.assigneeMember.lastName}` : (r.assigneeRole?.name ?? '–'),
        },
        {
            field: 'recurrence', headerName: t('tasks.columns.recurrence'), width: 110,
            valueGetter: (_v, r) => r.recurrence === 'none' ? '' : t(`tasks.recurrence.${r.recurrence}`),
        },
        {
            field: 'event', headerName: t('tasks.columns.event'), flex: 1, minWidth: 130,
            valueGetter: (_v, r) => r.linkedEvent ? eventLinkLabel(r.linkedEvent, t('tasks.eventRemoved'), i18n.language) : '',
            renderCell: ({ row }) => row.linkedEvent?.removed
                ? <Chip size="small" variant="outlined" color="warning"
                        label={eventLinkLabel(row.linkedEvent, t('tasks.eventRemoved'), i18n.language)} />
                : (row.linkedEvent ? eventLinkLabel(row.linkedEvent, t('tasks.eventRemoved'), i18n.language) : ''),
        },
        {
            field: 'inventoryItem', headerName: t('tasks.columns.inventoryItem'), flex: 1, minWidth: 120,
            valueGetter: (_v, r) => r.linkedInventoryItem ? inventoryLinkLabel(r.linkedInventoryItem, t('tasks.inventoryItemRemoved')) : '',
            renderCell: ({ row, value }) => row.linkedInventoryItem?.removed
                ? <Chip size="small" variant="outlined" color="warning" label={value as string} />
                : value as string,
        },
        ...(canEdit ? [{
            field: 'actions', headerName: '', width: 100, sortable: false, filterable: false,
            renderCell: ({ row }) => (
                <>
                    <IconButton aria-label={t('tasks.edit')} onClick={() => setEditing(row)}><Edit /></IconButton>
                    <IconButton aria-label={t('tasks.delete')} onClick={() => {
                        if (window.confirm(t('tasks.confirmDelete'))) void run(() => deleteTask(row.id));
                    }}><Delete /></IconButton>
                </>
            ),
        } as GridColDef<Task>] : []),
    ];

    return (
        <Box p={3}>
            <PageHeader
                title={t('tasks.title')}
                subtitle={t('tasks.subtitle')}
                icon={<TaskAltOutlined fontSize="small" />}
                actions={canEdit && (
                    <Button variant="contained" startIcon={<Add />} onClick={() => setEditing({ status: 'open', recurrence: 'none' })}>
                        {t('tasks.add')}
                    </Button>
                )}
            />
            <ToggleButtonGroup exclusive size="small" value={filter} sx={{ mb: 2 }} aria-label={t('tasks.filter.label')}
                               onChange={(_e, v: TaskFilter | null) => v && setFilter(v)}>
                {FILTERS.map((f) => <ToggleButton key={f} value={f}>{t(`tasks.filter.${f}`)}</ToggleButton>)}
            </ToggleButtonGroup>
            <DataGrid rows={tasks} columns={cols} autoHeight disableRowSelectionOnClick
                      localeText={{ noRowsLabel: t('tasks.empty') }} />
            {editing && (
                <TaskDialog task={editing} onClose={() => setEditing(null)} onSave={async (input) => {
                    const id = editing.id;
                    setEditing(null);
                    await run(() => (id ? updateTask(id, input) : createTask(input)));
                }} />
            )}
        </Box>
    );
}
