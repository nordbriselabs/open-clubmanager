import { contactFields } from './memberContact';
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
 * The member as it is sent to the server. For the server a missing contact or
 * bank field means "unchanged" and null means "cleared". So the fields of a
 * member that came with them are always sent, and those of a member that came
 * without (contactDataHidden, bankDataHidden) only when they were filled since:
 * otherwise saving would delete data the user never saw, e.g. after a change of
 * role or after the device keys were unlocked.
 */
export function memberRequest<T extends Partial<Member>>(member: T): Record<string, unknown> {
    const { bankDataHidden, contactDataHidden, ...request }: Record<string, unknown> = { ...member };
    const send = (fields: readonly (keyof Member)[], hidden: unknown) => {
        for (const field of fields) {
            const value = request[field];
            const empty = value === undefined || value === null || value === '';
            if (!empty) continue;
            if (hidden) delete request[field];
            else request[field] = null;
        }
    };
    send(contactFields, contactDataHidden);
    send(bankFields, bankDataHidden);
    return request;
}
