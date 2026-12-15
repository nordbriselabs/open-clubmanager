import api from './api';
import { HonorMember } from './honors';

export type MemberStatus = 'active' | 'former' | 'all';

export interface RecipientQuery {
    groupIds: string[];
    sectionIds: string[];
    roleIds: string[];
    status: MemberStatus;
    /** Only members with an unpaid fee; needs access to the finances. */
    feeOpen: boolean;
}

export interface MailRecipient extends HonorMember {
    email?: string;
    street?: string;
    postalCode?: string;
    city?: string;
}

export interface MailRecipients {
    withEmail: MailRecipient[];
    /** Selected members without an e-mail address, with their postal address. */
    withoutEmail: MailRecipient[];
}

export type RecipientList = 'email' | 'letter';

function params(q: RecipientQuery) {
    return {
        groupIds: q.groupIds.join(',') || undefined,
        sectionIds: q.sectionIds.join(',') || undefined,
        roleIds: q.roleIds.join(',') || undefined,
        status: q.status,
        feeOpen: q.feeOpen ? 'true' : undefined,
    };
}

/** Selects the members to write to. Nothing is sent by the app. */
export async function fetchMailRecipients(q: RecipientQuery): Promise<MailRecipients> {
    const res = await api.get<MailRecipients>('/mail-recipients', { params: params(q) });
    return res.data;
}

/** Downloads the e-mail list or the letter list (members without e-mail) as CSV. */
export async function downloadRecipientsCsv(q: RecipientQuery, list: RecipientList): Promise<void> {
    const res = await api.get('/mail-recipients', { params: { ...params(q), format: 'csv', list }, responseType: 'blob' });
    const url = URL.createObjectURL(new Blob([res.data], { type: 'text/csv' }));
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = `${list === 'email' ? 'email' : 'letter'}-list.csv`;
    document.body.appendChild(anchor);
    anchor.click();
    document.body.removeChild(anchor);
    URL.revokeObjectURL(url);
}

/**
 * Longest mailto: link we open. Some mail programs (and Windows) cut longer
 * links; then the BCC list has to be copied instead.
 */
export const MAILTO_MAX_LENGTH = 2000;

/** Builds a mailto: link with all addresses in BCC (RFC 6068), or null when it is too long. */
export function bccMailto(emails: string[]): string | null {
    if (emails.length === 0) return null;
    const href = `mailto:?bcc=${emails.map(encodeURIComponent).join(',')}`;
    return href.length <= MAILTO_MAX_LENGTH ? href : null;
}
