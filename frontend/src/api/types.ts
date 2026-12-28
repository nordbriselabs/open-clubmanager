export interface Id {
    id: string;
}

export interface NamedArtifact extends Id {
    name: string;
    description?: string;
}

export interface MemberContainingNamedArtifact extends NamedArtifact {
    members: Member[];
}

export type MemberSummary = {
    id: string;
    number: number;
    firstName: string;
    lastName: string;
};

/** Values of Member.gender, as in the server (store.Genders). */
export const genders = ["female", "male", "diverse"] as const;
export type Gender = typeof genders[number];

/**
 * Whether value is one of the known genders. A member synced from another
 * device may carry any text in members.gender, so values are checked before
 * they are translated or put into a form.
 */
export function isGender(value: unknown): value is Gender {
    return typeof value === "string" && (genders as readonly string[]).includes(value);
}

export type Member = {
    id: string;
    versionToken?: string;
    number?: number;
    firstName?: string;
    lastName?: string;
    /** Missing when the member has none or when contactDataHidden is set. */
    email?: string;
    birthday?: Date;
    /** Missing or null: no statement. */
    gender?: Gender | null;
    phone?: string;
    phoneMobile?: string;
    comment?: string;
    entryDate?: Date;
    exitDate?: Date;
    street?: string;
    postalCode?: string;
    city?: string;
    state?: string;
    accountHolder?: string;
    iban?: string;
    bic?: string;
    bankName?: string;
    sepaMandateDate?: Date;
    /** The server left out the bank fields: the login or the device may not see them. */
    bankDataHidden?: boolean;
    /** The server left out the contact fields: the device may not see them, or its keys are locked. */
    contactDataHidden?: boolean;
    roles?: Role[];
    groups?: Group[];
    sections?: ClubSection[];
};

export type Group = MemberContainingNamedArtifact

export type Role = MemberContainingNamedArtifact

export type ClubSection = MemberContainingNamedArtifact

export type AppRole = 'ADMIN' | 'TREASURER' | 'SECRETARY' | 'READONLY' | 'TRAINER';

/**
 * Whether the role may change club data in general (members, club structure,
 * inventory, events, households, tasks). Mirrors dataEditors in the server; any
 * other role, such as READONLY or TRAINER (who only records attendance), is
 * read-only.
 */
export function canEditData(role: AppRole | null | undefined): boolean {
    return role === 'ADMIN' || role === 'TREASURER' || role === 'SECRETARY';
}

/** Whether the role may change finance data. Mirrors financeEditors in the server. */
export function canEditFinance(role: AppRole | null | undefined): boolean {
    return role === 'ADMIN' || role === 'TREASURER';
}

export type AppUser = {
    id: string;
    email: string;
    appRole: AppRole;
    createdAt: string;
};

export type FinanceTransaction = {
    id: string;
    date: string;
    description: string;
    amount: number;
    type: 'income' | 'expense';
    category?: string;
    notes?: string;
    createdAt?: string;
    updatedAt?: string;
};

export type MemberFee = {
    id: string;
    memberId: string;
    member?: {
        id: string;
        firstName: string;
        lastName: string;
        number: number;
    };
    amount: number;
    dueDate: string;
    paidDate?: string | null;
    /** Paid, but the stored date cannot be read; paidDate is then missing. */
    paidDateUnreadable?: boolean;
    description?: string;
    year: number;
    createdAt?: string;
    updatedAt?: string;
};

export type InventoryItem = {
    id: string;
    name: string;
    description?: string;
    serialNumber?: string;
    category: string;
    quantity: number;
    location: string;
    purchaseDate?: string | null;
    purchasePrice?: number | null;
    createdAt?: string;
    updatedAt?: string;
};

export type InventoryLoan = {
    id: string;
    itemId: string;
    memberId: string;
    loanedAt: string;
    dueDate?: string | null;
    returnedAt?: string | null;
    notes: string;
    createdAt?: string;
};