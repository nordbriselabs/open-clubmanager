import { changedFields } from '../lib/changedFields';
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

/**
 * How the quorum is set: none (always a quorum), percent (at least quorumValue
 * percent of the members entitled to vote, rounded up) or count (at least
 * quorumValue of them).
 */
export type QuorumKind = 'none' | 'percent' | 'count';
export const QUORUM_KINDS: QuorumKind[] = ['none', 'percent', 'count'];
/** Largest quorumValue per kind; same limits as the server (store.Quorum.Valid). */
export const MAX_QUORUM_VALUE: Record<QuorumKind, number> = { none: 0, percent: 100, count: 100000 };

/** Whether an assembly has a quorum: counts only, no names. */
export interface AssemblyQuorum {
    eventId: string;
    /** The day of the meeting (YYYY-MM-DD); attendance is recorded for this date. */
    date: string;
    quorumKind: QuorumKind;
    quorumValue: number;
    /** Members entitled to vote. */
    eligible: number;
    /** Of them, recorded present; only they count. */
    presentEligible: number;
    /** Present members without birthday; not counted, check by hand. */
    presentWithoutBirthday: number;
    /** Other present members without the right to vote (under age, no members that day). */
    presentWithoutVote: number;
    /** Present members entitled to vote the quorum needs. */
    required: number;
    quorate: boolean;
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
    quorumKind: QuorumKind;
    /** percent: 1 to 100; count: 1 to 100000; none: 0. */
    quorumValue: number;
    /** Last day (YYYY-MM-DD, time zone of the event) on which the invitation keeps the period of notice. */
    invitationDeadline: string;
    /** As of today, fewer than noticeDays days are left until the meeting; never true for a past meeting. */
    noticeShort: boolean;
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

/** The details of an assembly to change; at least one. The quorum is set as a pair. */
export interface AssemblyDetails {
    noticeDays?: number;
    votingMinAge?: number;
    quorumKind?: QuorumKind;
    quorumValue?: number;
}

export interface AgendaItemInput {
    title: string;
    /** Left out: unchanged, for a new item none; null: no description. */
    description?: string | null;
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

export async function fetchQuorum(eventId: string): Promise<AssemblyQuorum> {
    return (await api.get<AssemblyQuorum>(`${base(eventId)}/quorum`)).data;
}

export async function createAgendaItem(eventId: string, data: AgendaItemInput): Promise<AgendaItem> {
    return (await api.post<AgendaItem>(`${base(eventId)}/agenda-items`, data)).data;
}

/** Changes the fields in data and keeps every other one. A description of null clears it. */
export async function updateAgendaItem(eventId: string, itemId: string, data: Partial<AgendaItemInput>): Promise<AgendaItem> {
    return (await api.put<AgendaItem>(`${base(eventId)}/agenda-items/${encodeURIComponent(itemId)}`, data)).data;
}

export async function deleteAgendaItem(eventId: string, itemId: string): Promise<void> {
    await api.delete(`${base(eventId)}/agenda-items/${encodeURIComponent(itemId)}`);
}

/**
 * Downloads the invitation as PDF in the app's language. The server answers 409
 * when no club name for printouts is set on this device.
 */
export async function downloadInvitation(assembly: Assembly, lang: string): Promise<void> {
    await downloadAssemblyPdf(assembly, 'invitation', lang);
}

/**
 * Downloads the minutes (attendance, quorum and resolutions per agenda item) as
 * PDF in the app's language. The server answers 409 when no club name for
 * printouts is set on this device. The PDF is built anew on every call.
 */
export async function downloadMinutes(assembly: Assembly, lang: string): Promise<void> {
    await downloadAssemblyPdf(assembly, 'minutes', lang);
}

async function downloadAssemblyPdf(assembly: Assembly, kind: 'invitation' | 'minutes', lang: string): Promise<void> {
    const res = await api.get(`${base(assembly.eventId)}/${kind}`, { responseType: 'blob', headers: { 'Accept-Language': lang } });
    const href = URL.createObjectURL(new Blob([res.data], { type: 'application/pdf' }));
    const anchor = document.createElement('a');
    anchor.href = href;
    anchor.download = `${kind}-${meetingDay(assembly)}.pdf`;
    document.body.appendChild(anchor);
    anchor.click();
    document.body.removeChild(anchor);
    URL.revokeObjectURL(href);
}

/** The invitation deadline as a local date in the given language, e.g. "6. März 2027". */
export function formatDeadline(a: Assembly, lang: string): string {
    const [y, m, d] = a.invitationDeadline.split('-').map(Number);
    return new Date(y, m - 1, d).toLocaleDateString(lang, { day: 'numeric', month: 'long', year: 'numeric' });
}

/** The local date (YYYY-MM-DD) of the meeting in the event's time zone. */
export function meetingDay(a: Assembly): string {
    try {
        return new Intl.DateTimeFormat('en-CA', { timeZone: a.timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(a.start));
    } catch {
        return a.start.slice(0, 10);
    }
}

/** The confirmed or suggested result of a resolution. */
export type ResolutionOutcome = 'adopted' | 'rejected';

/** A resolution on an agenda item with its counted votes. */
export interface Resolution {
    id: string;
    agendaItemId: string;
    text: string;
    votesYes: number;
    votesNo: number;
    votesAbstain: number;
    /** The result the user confirmed. */
    outcome: ResolutionOutcome;
    /** The result by simple majority (see suggestOutcome). */
    suggestedOutcome: ResolutionOutcome;
    /** More votes recorded than members entitled to vote recorded present; never true without attendance. */
    exceedsPresent: boolean;
    /** Set when the resolution elects a member to a club office. */
    election: ResolutionElection | null;
}

/** The election of a resolution: club office (role) and elected member. */
export interface ResolutionElection {
    roleId: string;
    /** Empty when roleRemoved. */
    roleName: string;
    /** The role is deleted or not on this device. */
    roleRemoved: boolean;
    memberId: string;
    /** Empty when memberRemoved. */
    memberFirstName: string;
    memberLastName: string;
    /** The member is deleted or not on this device. */
    memberRemoved: boolean;
    /** The member currently holds the office. */
    held: boolean;
}

/** What taking over an election changed. */
export interface ElectionResult {
    roleId: string;
    memberId: string;
    alreadyHeld: boolean;
    removedMemberIds: string[];
}

/** The resolutions of an assembly. */
export interface Resolutions {
    eventId: string;
    /** Members entitled to vote recorded present on the day of the meeting (as presentEligible of the quorum); null when no one is recorded. */
    presentCount: number | null;
    /** Ordered like the agenda. */
    resolutions: Resolution[];
}

export interface ResolutionInput {
    text: string;
    votesYes: number;
    votesNo: number;
    votesAbstain: number;
    outcome: ResolutionOutcome;
    /** Left out: unchanged, for a new resolution none; null: no election. */
    election?: { roleId: string; memberId: string } | null;
}

/** Same limits as the server (maxResolutionText, store.MaxVotes). */
export const MAX_RESOLUTION_TEXT = 5000;
export const MAX_VOTES = 1_000_000;

/** Simple majority, as the server suggests it: more yes than no votes; abstentions do not count, a tie is rejected. */
export function suggestOutcome(yes: number, no: number): ResolutionOutcome {
    return yes > no ? 'adopted' : 'rejected';
}

export async function fetchResolutions(eventId: string): Promise<Resolutions> {
    return (await api.get<Resolutions>(`${base(eventId)}/resolutions`)).data;
}

export async function createResolution(eventId: string, itemId: string, data: ResolutionInput): Promise<Resolution> {
    return (await api.post<Resolution>(`${base(eventId)}/agenda-items/${encodeURIComponent(itemId)}/resolutions`, data)).data;
}

/**
 * The fields of input that differ from the loaded resolution. Votes and outcome
 * are one count: if one of them changed, all four are sent, so that numbers and
 * result of two versions are never mixed.
 */
export function changedResolution(loaded: Resolution, input: ResolutionInput): Partial<ResolutionInput> {
    const { text, election, ...count } = input;
    const countChanged = Object.keys(changedFields<typeof count>(loaded, count)).length > 0;
    return { ...changedFields({ text: loaded.text }, { text }), ...(countChanged ? count : {}), election };
}

/** Changes the fields in data and keeps every other one. */
export async function updateResolution(eventId: string, resolutionId: string, data: Partial<ResolutionInput>): Promise<Resolution> {
    return (await api.put<Resolution>(`${base(eventId)}/resolutions/${encodeURIComponent(resolutionId)}`, data)).data;
}

export async function deleteResolution(eventId: string, resolutionId: string): Promise<void> {
    await api.delete(`${base(eventId)}/resolutions/${encodeURIComponent(resolutionId)}`);
}

/**
 * Takes an adopted election over as a club office after the user confirmed it.
 * Previous holders keep the office unless removePreviousHolders is set.
 */
export async function applyElection(eventId: string, resolutionId: string, removePreviousHolders: boolean): Promise<ElectionResult> {
    return (await api.post<ElectionResult>(`${base(eventId)}/resolutions/${encodeURIComponent(resolutionId)}/apply-election`,
        { confirm: true, removePreviousHolders })).data;
}

/** Puts the agenda into the given order; itemIds must list every item once (409 otherwise). */
export async function reorderAgenda(eventId: string, itemIds: string[]): Promise<Assembly> {
    return (await api.put<Assembly>(`${base(eventId)}/agenda-order`, { itemIds })).data;
}
