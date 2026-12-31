import { fetchMembers } from '../api/members';
import { Member } from '../api/types';
import { Loaded, useLoad } from './useLoad';

const NONE: Member[] = [];

/**
 * The members to choose from in a dialog, empty until they are loaded. Show
 * `loaded` with LoadError, so that a failed load does not look like a club
 * without members.
 */
export function useMembers(): { members: Member[]; loaded: Loaded<Member[]> } {
    const loaded = useLoad(fetchMembers);
    return { members: loaded.status === 'ready' ? loaded.data : NONE, loaded };
}
