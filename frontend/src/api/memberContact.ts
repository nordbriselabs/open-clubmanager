import { Member } from './types';

/** The contact fields of a member. Only a device that may read contact data gets them. */
export const contactFields = ['email', 'phone', 'phoneMobile', 'street', 'postalCode', 'city', 'state'] as const satisfies readonly (keyof Member)[];

/** The member as a device without the right to contact data gets it from the server. */
export function withoutContactData<T extends Partial<Member>>(member: T): T {
    const copy: Partial<Member> = { ...member, contactDataHidden: true };
    for (const field of contactFields) delete copy[field];
    return copy as T;
}
