import { isAxiosError } from 'axios';
import api from './api';
import { HonorMember } from './honors';

export type QualificationStatus = 'valid' | 'expiring' | 'expired';

export interface QualificationType {
    id: string;
    name: string;
    /** Missing means unlimited, unless validityInvalid is set. */
    validityMonths?: number;
    /** Another device stored a validity that cannot be used. */
    validityInvalid: boolean;
    /** Only the inspection date is stored (police clearance certificate). */
    inspectionOnly: boolean;
    /** Number of notes an inspection-only type still has; only in fetchQualificationTypes, missing for none. */
    storedNotes?: number;
}

export interface QualificationNote {
    qualificationId: string;
    /** May have left the club or be deleted; the names are empty then if they are not known. */
    member: HonorMember;
    /** Missing if another device stored a date that cannot be read. */
    issuedDate?: string;
    note: string;
}

export interface Qualification {
    id: string;
    member: HonorMember;
    type: QualificationType;
    issuedDate: string;
    expiryDate?: string;
    note?: string;
    status: QualificationStatus;
}

export async function fetchQualificationTypes(): Promise<QualificationType[]> {
    return (await api.get<QualificationType[]>('/qualification-types')).data;
}

/** The writable fields of a type; a validity of null means unlimited. */
export type QualificationTypeInput = Pick<QualificationType, 'name' | 'inspectionOnly'> & { validityMonths: number | null };

/** What happens to the notes of a type; notesVersion (fetchQualificationNotes) says which ones are removed. */
interface NotesDecision {
    existingNotes?: 'keep' | 'remove';
    notesVersion?: string;
}

export async function createQualificationType(data: QualificationTypeInput): Promise<QualificationType> {
    return (await api.post<QualificationType>('/qualification-types', data)).data;
}

/**
 * Changes the fields in data and keeps every other one. A validity of null
 * makes the type unlimited. Saves nothing and fails (isNotesConflict) when the
 * type has notes and becomes inspection-only without existingNotes, or when the
 * notes to remove are not the ones of notesVersion.
 */
export async function updateQualificationType(id: string, data: Partial<QualificationTypeInput> & NotesDecision): Promise<QualificationType> {
    return (await api.put<QualificationType>(`/qualification-types/${encodeURIComponent(id)}`, data)).data;
}

/** Whether a change of a type was refused because somebody has to decide (again) about its notes. */
export function isNotesConflict(e: unknown): boolean {
    return isAxiosError(e) && ['QUALIFICATION_NOTES_UNDECIDED', 'QUALIFICATION_NOTES_CHANGED'].includes(e.response?.data?.code);
}

/** All notes of a type, also of replaced qualifications and former members. */
export async function fetchQualificationNotes(typeId: string): Promise<{ version: string; notes: QualificationNote[] }> {
    return (await api.get(`/qualification-types/${encodeURIComponent(typeId)}/notes`)).data;
}

export async function deleteQualificationType(id: string): Promise<void> {
    await api.delete(`/qualification-types/${encodeURIComponent(id)}`);
}

export async function fetchQualifications(warnDays = 60): Promise<Qualification[]> {
    return (await api.get<Qualification[]>('/qualifications', { params: { warnDays } })).data;
}

export async function createQualification(
    memberId: string,
    data: { typeId: string; issuedDate: string; expiryDate?: string; note?: string }
): Promise<void> {
    await api.post(`/members/${encodeURIComponent(memberId)}/qualifications`, data);
}

export async function deleteQualification(id: string): Promise<void> {
    await api.delete(`/qualifications/${encodeURIComponent(id)}`);
}

/** met: someone in the group holds it; expired: only expired ones; missing: nobody. */
export type QualificationRuleStatus = 'met' | 'expired' | 'missing';

/** A group needs at least one member with a valid qualification of a type. */
export interface QualificationRule {
    id: string;
    group: { id: string; name: string };
    type: QualificationType;
    status: QualificationRuleStatus;
    /** Members of the group whose qualification has not expired. */
    holders: number;
}

export async function fetchQualificationRules(): Promise<QualificationRule[]> {
    return (await api.get<QualificationRule[]>('/qualification-rules')).data;
}

export async function createQualificationRule(groupId: string, typeId: string): Promise<QualificationRule> {
    return (await api.post<QualificationRule>('/qualification-rules', { groupId, typeId })).data;
}

export async function deleteQualificationRule(id: string): Promise<void> {
    await api.delete(`/qualification-rules/${encodeURIComponent(id)}`);
}
