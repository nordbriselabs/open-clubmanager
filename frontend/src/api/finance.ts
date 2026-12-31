import api from './api';
import { FinanceTransaction, MemberFee } from './types';

export interface Camt053ImportResult {
    importedCount: number;
    skippedCount: number;
    duplicateCount: number;
    totalCount: number;
    matchedMemberCount: number;
    memberFeesMarkedPaid: number;
    memberFeesCreated: number;
}

export interface FinanceResetResult {
    deletedMemberFees: number;
    deletedTransactions: number;
}

// ─── Finance Transactions ─────────────────────────────────────────────────────

export async function fetchTransactions(): Promise<FinanceTransaction[]> {
    const res = await api.get<FinanceTransaction[]>('/finance/transactions');
    return res.data;
}

export async function createTransaction(
    data: Omit<FinanceTransaction, 'id' | 'createdAt' | 'updatedAt'>
): Promise<FinanceTransaction> {
    const res = await api.post<FinanceTransaction>('/finance/transactions', data);
    return res.data;
}

/** Changes the fields in data and keeps every other one. */
export async function updateTransaction(
    id: string,
    data: Partial<Omit<FinanceTransaction, 'id' | 'createdAt' | 'updatedAt'>>
): Promise<FinanceTransaction> {
    const res = await api.put<FinanceTransaction>(`/finance/transactions/${id}`, data);
    return res.data;
}

export async function deleteTransaction(id: string): Promise<void> {
    await api.delete(`/finance/transactions/${id}`);
}

export async function importCamt053(xml: string): Promise<Camt053ImportResult> {
    const res = await api.post<Camt053ImportResult>('/finance/transactions/import/camt053', { xml });
    return res.data;
}

export async function resetFinanceLedger(): Promise<FinanceResetResult> {
    const res = await api.post<FinanceResetResult>('/finance/reset', {
        confirmation: 'DELETE_KASSENBUCH',
    });
    return res.data;
}

// ─── Member Fees ──────────────────────────────────────────────────────────────

/** Whether a fee is paid, also if its paid date cannot be read. */
export function isFeePaid(fee: MemberFee): boolean {
    return Boolean(fee.paidDate) || Boolean(fee.paidDateUnreadable);
}

export async function fetchMemberFees(): Promise<MemberFee[]> {
    const res = await api.get<MemberFee[]>('/finance/memberfees');
    return res.data;
}

export async function createMemberFee(
    data: Omit<MemberFee, 'id' | 'member' | 'createdAt' | 'updatedAt'>
): Promise<MemberFee> {
    const res = await api.post<MemberFee>('/finance/memberfees', data);
    return res.data;
}

/** Changes the fields in data and keeps every other one. A paidDate of null clears it. */
export async function updateMemberFee(
    id: string,
    data: Partial<Omit<MemberFee, 'id' | 'member' | 'createdAt' | 'updatedAt'>>
): Promise<MemberFee> {
    const res = await api.put<MemberFee>(`/finance/memberfees/${id}`, data);
    return res.data;
}

export async function deleteMemberFee(id: string): Promise<void> {
    await api.delete(`/finance/memberfees/${id}`);
}
