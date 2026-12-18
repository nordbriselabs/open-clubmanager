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
    /** Age in full years on the day of the meeting a member needs to vote. */
    votingMinAge: number;
    /** Ordered by position. */
    agenda: AgendaItem[];
}

/** A member on the voting roll: number and name only. */
export interface VotingRollEntry {
    memberId: string;
    number: number;
    firstName: string;
    lastName: string;
}

/** Who may vote at an assembly. */
export interface VotingRoll {
    eventId: string;
    /** The day of the meeting (YYYY-MM-DD). */
    date: string;
    minAge: number;
    /** Members on the day with the minimum age, sorted by name. */
    eligible: VotingRollEntry[];
    /** Members on the day without a valid birthday; check their right to vote by hand. */
    withoutBirthday: VotingRollEntry[];
    /** Number of members on the day below the minimum age. */
    underage: number;
}

/** The details of an assembly to change; at least one. */
export interface AssemblyDetails {
    noticeDays?: number;
    votingMinAge?: number;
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

export async function updateAssembly(eventId: string, details: AssemblyDetails): Promise<Assembly> {
    return (await api.put<Assembly>(base(eventId), details)).data;
}

export async function fetchVotingRoll(eventId: string): Promise<VotingRoll> {
    return (await api.get<VotingRoll>(`${base(eventId)}/voting-roll`)).data;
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
