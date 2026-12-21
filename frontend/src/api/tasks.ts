import api from './api';
import { HonorMember } from './honors';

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

export interface TaskInput {
    title: string;
    description?: string;
    dueDate?: string;
    status: TaskStatus;
    recurrence: TaskRecurrence;
    assigneeMemberId?: string;
    assigneeRoleId?: string;
    linkedMemberId?: string;
    linkedEventId?: string;
    /**
     * Inventory item the task is about. Unlike the other fields, leaving it out
     * of an update keeps the stored link; `null` releases it.
     */
    linkedInventoryItemId?: string | null;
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

export async function updateTask(id: string, data: TaskInput): Promise<Task> {
    return (await api.put<Task>(`/tasks/${encodeURIComponent(id)}`, data)).data;
}

export async function deleteTask(id: string): Promise<void> {
    await api.delete(`/tasks/${encodeURIComponent(id)}`);
}

/** The writable fields of an existing task, for changing a single field. */
export function taskToInput(t: Task): TaskInput {
    return {
        title: t.title, description: t.description, dueDate: t.dueDate, status: t.status, recurrence: t.recurrence,
        assigneeMemberId: t.assigneeMember?.id, assigneeRoleId: t.assigneeRole?.id, linkedMemberId: t.linkedMember?.id,
        // A removed event stays linked until the user releases it.
        linkedEventId: t.linkedEvent?.id,
        // Left out when there is no link, so the server keeps a link that
        // another device set after this list was loaded.
        linkedInventoryItemId: t.linkedInventoryItem?.id,
    };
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
