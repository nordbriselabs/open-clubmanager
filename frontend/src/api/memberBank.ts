import { Member } from './types';

/** The bank fields of a member. Only ADMIN and TREASURER see and change them. */
export const bankFields = ['accountHolder', 'iban', 'bic', 'bankName', 'sepaMandateDate'] as const satisfies readonly (keyof Member)[];

/** The member as a login without the right to bank data gets it from the server. */
export function withoutBankData<T extends Partial<Member>>(member: T): T {
    const copy = { ...member, bankDataHidden: true };
    for (const field of bankFields) delete copy[field];
    return copy;
}

/**
 * The member as it is sent to the server. For the server a missing bank field
 * means "unchanged" and null means "cleared". So the fields of a member that
 * came with bank data are always sent, and those of a member that came without
 * (bankDataHidden) only when they were filled since: otherwise saving would
 * delete bank details the user never saw, e.g. after a change of role.
 */
export function memberRequest<T extends Partial<Member>>(member: T): Record<string, unknown> {
    const { bankDataHidden, ...request }: Record<string, unknown> = { ...member };
    for (const field of bankFields) {
        const value = request[field];
        const empty = value === undefined || value === null || value === '';
        if (!empty) continue;
        if (bankDataHidden) delete request[field];
        else request[field] = null;
    }
    return request;
}
