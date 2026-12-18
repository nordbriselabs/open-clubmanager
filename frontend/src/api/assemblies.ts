import api from './api';
import { AppRole } from './types';

/** An item of an assembly's agenda. */
export interface AgendaItem {
    id: string;
    /** Orders the agenda; not necessarily consecutive. Number items by their order. */
    position: number;
    title: string;
    description?: string | null;
}

/** A general meeting: an event of category `assembly` with period of notice and agenda. */
export interface Assembly {
    eventId: string;
    title: string;
    location?: string | null;
    start: string;
    end: string;
    allDay: boolean;
    timeZone: string;
    /** Days before the meeting the invitation must be sent. */
    noticeDays: number;
    /** Ordered by position. */
    agenda: AgendaItem[];
}

export interface AgendaItemInput {
    title: string;
    description?: string;
}

/** Whether the role may change assemblies. Mirrors assemblyEditors in the server. */
export function canEditAssemblies(role: AppRole | null | undefined): boolean {
    return role === 'ADMIN' || role === 'SECRETARY';
}

const base = (eventId: string) => `/assemblies/${encodeURIComponent(eventId)}`;

export async function fetchAssemblies(): Promise<Assembly[]> {
    return (await api.get<Assembly[]>('/assemblies')).data;
}

export async function fetchAssembly(eventId: string): Promise<Assembly> {
    return (await api.get<Assembly>(base(eventId))).data;
}

export async function updateNoticeDays(eventId: string, noticeDays: number): Promise<Assembly> {
    return (await api.put<Assembly>(base(eventId), { noticeDays })).data;
}

export async function createAgendaItem(eventId: string, data: AgendaItemInput): Promise<AgendaItem> {
    return (await api.post<AgendaItem>(`${base(eventId)}/agenda-items`, data)).data;
}

export async function updateAgendaItem(eventId: string, itemId: string, data: AgendaItemInput): Promise<AgendaItem> {
    return (await api.put<AgendaItem>(`${base(eventId)}/agenda-items/${encodeURIComponent(itemId)}`, data)).data;
}

export async function deleteAgendaItem(eventId: string, itemId: string): Promise<void> {
    await api.delete(`${base(eventId)}/agenda-items/${encodeURIComponent(itemId)}`);
}

/** Puts the agenda into the given order; itemIds must list every item once (409 otherwise). */
export async function reorderAgenda(eventId: string, itemIds: string[]): Promise<Assembly> {
    return (await api.put<Assembly>(`${base(eventId)}/agenda-order`, { itemIds })).data;
}
