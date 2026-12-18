import api from './api';
import { HonorMember } from './honors';

export type QualificationStatus = 'valid' | 'expiring' | 'expired';

export interface QualificationType {
    id: string;
    name: string;
    validityMonths?: number;
    /** Only the inspection date is stored (police clearance certificate). */
    inspectionOnly: boolean;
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

export async function saveQualificationType(type: Partial<QualificationType> & { name: string }): Promise<QualificationType> {
    const body = { name: type.name, validityMonths: type.validityMonths, inspectionOnly: !!type.inspectionOnly };
    if (type.id) return (await api.put<QualificationType>(`/qualification-types/${encodeURIComponent(type.id)}`, body)).data;
    return (await api.post<QualificationType>('/qualification-types', body)).data;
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
