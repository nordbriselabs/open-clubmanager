import { isAxiosError } from "axios";
import { Member } from "./types";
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
 * Fails with 409 (isMemberChanged) when the member was changed since.
 */
export async function updateMember(data: Member): Promise<Member> {
    return getDataClient().members.update(data);
}

/** Whether a save failed because the member was changed since it was loaded. */
export function isMemberChanged(e: unknown): boolean {
    return isAxiosError(e) && e.response?.data?.code === "MEMBER_CHANGED";
}

/** Whether a key of a member is data to show, not a mark for the app. */
export function isMemberData(key: string): boolean {
    return key !== "bankDataHidden" && key !== "contactDataHidden" && key !== "versionToken";
}
