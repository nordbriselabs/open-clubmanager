import { isAxiosError } from "axios";
import { Member, MemberSummary } from "./types";
import { getDataClient } from "./clientFactory";

export async function fetchMembers(): Promise<Member[]> {
    return getDataClient().members.list();
}

export async function fetchMember(id: string): Promise<Member> {
    return getDataClient().members.get(id);
}

export async function deleteMembers(data: Member[]): Promise<void> {
    return getDataClient().members.delete(data);
}

export async function createMember(data: Omit<Member, "id">): Promise<Member> {
    return getDataClient().members.create(data);
}

/**
 * Saves a member as it was loaded, with its versionToken, plus the changes.
 * Fails with 409 (isMemberChanged) when the member was changed since, and
 * (replacedIbanMembers) when that would replace a different IBAN of household
 * members that are not in confirmedIbanMemberIds.
 */
export async function updateMember(data: Member, confirmedIbanMemberIds?: string[]): Promise<Member> {
    return getDataClient().members.update(data, confirmedIbanMemberIds);
}

/**
 * The members whose different IBAN a refused save would have replaced, or null
 * when it was refused for another reason. Saving again with their ids confirms
 * it.
 */
export function replacedIbanMembers(e: unknown): MemberSummary[] | null {
    if (!isAxiosError(e) || e.response?.data?.code !== "IBAN_REPLACEMENT_UNCONFIRMED") return null;
    return e.response.data.replacedIbanMembers ?? [];
}

/** Whether a save failed because the member was changed since it was loaded. */
export function isMemberChanged(e: unknown): boolean {
    return isAxiosError(e) && e.response?.data?.code === "MEMBER_CHANGED";
}

/** Whether a key of a member is data to show, not a mark for the app. */
export function isMemberData(key: string): boolean {
    return key !== "bankDataHidden" && key !== "contactDataHidden" && key !== "versionToken";
}
