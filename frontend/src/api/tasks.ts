import api from './api';
import { HonorMember } from './honors';
import { changedFields } from '../lib/changedFields';

export type TaskStatus = 'open' | 'in_progress' | 'done';
export type TaskRecurrence = 'none' | 'weekly' | 'monthly' | 'yearly';
export type TaskFilter = 'all' | 'mine' | 'overdue' | 'done';

/**
 * The event a task is linked to. `removed`: the event was deleted or is not on
 * this device; title and start are then missing. The task keeps the link
 * until it is released.
 */
export interface TaskEventLink {
    id: string;
    title?: string;
    /** ISO date-time of the (first) start. */
    startsAt?: string;
    allDay: boolean;
    removed: boolean;
}

/**
 * The inventory item a task is linked to. `removed`: the item was deleted or is
 * not on this device (not synced yet, or the role may not see the inventory);
 * the name is then missing. The task keeps the link until it is released.
 */
export interface TaskInventoryLink {
    id: string;
    name?: string;
    removed: boolean;
}

export interface Task {
    id: string;
    title: string;
    description?: string;
    dueDate?: string;
    status: TaskStatus;
    recurrence: TaskRecurrence;
    assigneeMember?: HonorMember;
    assigneeRole?: { id: string; name: string };
    linkedMember?: HonorMember;
    linkedEvent?: TaskEventLink;
    linkedInventoryItem?: TaskInventoryLink;
    overdue: boolean;
}

/** The writable fields of a task; null means none. */
export interface TaskInput {
    title: string;
    description: string | null;
    /** YYYY-MM-DD */
    dueDate: string | null;
    status: TaskStatus;
    recurrence: TaskRecurrence;
    assigneeMemberId: string | null;
    assigneeRoleId: string | null;
    linkedMemberId: string | null;
    linkedEventId: string | null;
    linkedInventoryItemId: string | null;
}

export async function fetchTasks(filter: TaskFilter = 'all'): Promise<Task[]> {
    return (await api.get<Task[]>('/tasks', { params: { filter } })).data;
}

/** All tasks linked to the inventory item, finished ones included. */
export async function fetchInventoryItemTasks(inventoryItemId: string): Promise<Task[]> {
    return (await api.get<Task[]>('/tasks', { params: { inventoryItemId } })).data;
}

/** All tasks linked to the event (series), finished ones included. */
export async function fetchEventTasks(eventId: string): Promise<Task[]> {
    return (await api.get<Task[]>('/tasks', { params: { eventId } })).data;
}

export async function createTask(data: TaskInput): Promise<Task> {
    return (await api.post<Task>('/tasks', data)).data;
}

/** Changes the fields in data and keeps every other one. null clears a field or releases a link. */
export async function updateTask(id: string, data: Partial<TaskInput>): Promise<Task> {
    return (await api.put<Task>(`/tasks/${encodeURIComponent(id)}`, data)).data;
}

/**
 * Saves the form of the task dialog, which was opened with task: creates a new
 * task, or changes the fields of an existing one that differ from task.
 */
export async function saveTask(task: Partial<Task>, form: TaskInput): Promise<Task> {
    if (!task.id) return createTask(form);
    // What the dialog showed before anybody edited it.
    const loaded: Partial<TaskInput> = {
        // The form trims the texts; that alone is no change.
        title: task.title?.trim(), description: task.description?.trim(), dueDate: task.dueDate, status: task.status,
        recurrence: task.recurrence, assigneeMemberId: task.assigneeMember?.id,
        // Two devices can assign a member and a role at the same time. The
        // dialog then shows only the member; the role stays until somebody
        // changes who is responsible.
        assigneeRoleId: task.assigneeMember ? undefined : task.assigneeRole?.id,
        linkedMemberId: task.linkedMember?.id, linkedEventId: task.linkedEvent?.id, linkedInventoryItemId: task.linkedInventoryItem?.id,
    };
    const changed = changedFields<Partial<TaskInput>>(loaded, form);
    // A member or a role is responsible, not both. Whoever sets one of them
    // removes the other, also one that was set after task was loaded.
    if ('assigneeMemberId' in changed || 'assigneeRoleId' in changed) {
        changed.assigneeMemberId = form.assigneeMemberId;
        changed.assigneeRoleId = form.assigneeRoleId;
    }
    return updateTask(task.id, changed);
}

export async function deleteTask(id: string): Promise<void> {
    await api.delete(`/tasks/${encodeURIComponent(id)}`);
}

/** Label of a linked inventory item: its name, or "removed" for a deleted or unknown item. */
export function inventoryLinkLabel(link: TaskInventoryLink, removedLabel: string): string {
    if (link.removed) return link.name ? `${link.name} (${removedLabel})` : removedLabel;
    return link.name ?? '';
}

/** Label of a linked event: title and start date, or "removed" for a deleted or unknown event. */
export function eventLinkLabel(link: TaskEventLink, removedLabel: string, language: string): string {
    const date = link.startsAt ? new Date(link.startsAt).toLocaleDateString(language) : '';
    const name = [link.title, date].filter(Boolean).join(', ');
    if (link.removed) return name ? `${name} (${removedLabel})` : removedLabel;
    return name;
}
