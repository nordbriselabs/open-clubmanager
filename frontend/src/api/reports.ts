import api from './api';

export type MemberColumn =
    | 'number' | 'name' | 'birthday' | 'entryDate' | 'exitDate'
    | 'email' | 'phone' | 'address'
    | 'groups' | 'sections' | 'roles'
    | 'iban';

/** Data area each column reads; the server checks the same. */
export const MEMBER_COLUMNS: { key: MemberColumn; area: 'membersCore' | 'membersContact' | 'membersBank' }[] = [
    { key: 'number', area: 'membersCore' },
    { key: 'name', area: 'membersCore' },
    { key: 'birthday', area: 'membersCore' },
    { key: 'entryDate', area: 'membersCore' },
    { key: 'exitDate', area: 'membersCore' },
    { key: 'email', area: 'membersContact' },
    { key: 'phone', area: 'membersContact' },
    { key: 'address', area: 'membersContact' },
    { key: 'groups', area: 'membersCore' },
    { key: 'sections', area: 'membersCore' },
    { key: 'roles', area: 'membersCore' },
    { key: 'iban', area: 'membersBank' },
];

export type MemberStatus = 'active' | 'joined' | 'left' | 'all';
export const MEMBER_STATUSES: MemberStatus[] = ['active', 'joined', 'left', 'all'];

export type ReportFormat = 'pdf' | 'csv' | 'xlsx';

const MIME_TYPES: Record<ReportFormat, string> = {
    pdf: 'application/pdf',
    csv: 'text/csv',
    xlsx: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
};

export interface MemberListParams {
    from: string;
    to: string;
    status: MemberStatus;
    columns: MemberColumn[];
    groupId?: string;
    sectionId?: string;
}

// The PDF is written in the app's language, which may differ from the system's.
async function download(path: string, params: Record<string, string | undefined>, name: string, format: ReportFormat, lang: string) {
    const res = await api.get(path, { params: { ...params, format }, responseType: 'blob', headers: { 'Accept-Language': lang } });
    saveReportFile(res.data, name, format);
}

/** Saves a downloaded report the way every report is saved (a download named `<name>.<format>`). */
export function saveReportFile(data: BlobPart, name: string, format: ReportFormat) {
    const href = URL.createObjectURL(new Blob([data], { type: MIME_TYPES[format] }));
    const anchor = document.createElement('a');
    anchor.href = href;
    anchor.download = `${name}.${format}`;
    document.body.appendChild(anchor);
    anchor.click();
    document.body.removeChild(anchor);
    URL.revokeObjectURL(href);
}

/** The inventory list shows today's state and takes no period. */
export function downloadInventoryReport(format: ReportFormat, lang: string): Promise<void> {
    const now = new Date();
    const today = [now.getFullYear(), now.getMonth() + 1, now.getDate()].map((n) => String(n).padStart(2, '0')).join('-');
    return download('/reports/inventory', {}, `inventory-${today}`, format, lang);
}

export function downloadMemberList(p: MemberListParams, format: ReportFormat, lang: string): Promise<void> {
    return download('/reports/members', {
        from: p.from, to: p.to, status: p.status, columns: p.columns.join(','), groupId: p.groupId, sectionId: p.sectionId,
    }, `members-${p.from}-${p.to}`, format, lang);
}

export function downloadCashReport(from: string, to: string, format: ReportFormat, lang: string): Promise<void> {
    return download('/reports/cash', { from, to }, `cash-report-${from}-${to}`, format, lang);
}

/** The census counts the members on 1 January of the year; it takes no period. */
export function downloadCensusReport(year: number, format: ReportFormat, lang: string): Promise<void> {
    return download('/reports/census', { year: String(year) }, `census-${year}`, format, lang);
}

/** The voting roll of an assembly with a signature column; date is the day of the meeting (YYYY-MM-DD). */
export function downloadVotingRoll(eventId: string, date: string, format: ReportFormat, lang: string): Promise<void> {
    return download(`/assemblies/${encodeURIComponent(eventId)}/voting-roll/download`, {}, `voting-roll-${date}`, format, lang);
}

export function downloadOutstandingFees(from: string, to: string, format: ReportFormat, lang: string): Promise<void> {
    return download('/reports/outstanding-fees', { from, to }, `outstanding-fees-${from}-${to}`, format, lang);
}
