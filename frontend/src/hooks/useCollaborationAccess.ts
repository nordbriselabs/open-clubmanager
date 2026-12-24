import { useTranslation } from 'react-i18next';
import { useAuth } from '../context/AuthContext';
import { useCollaboration } from '../context/CollaborationContext';

// Who may set up and manage the collaboration. The server decides; this only
// keeps the UI from offering what it refuses (ADMIN_ACCOUNT_REQUIRED).

/** Only an administrator account may set up, join, recover or manage a club on this computer. */
export function useIsAdminAccount(): boolean {
    return useAuth().appRole === 'ADMIN';
}

/** Managing the club takes both: a device with admin rights in it and an administrator account. */
export function useManagesClub(): boolean {
    const { status } = useCollaboration();
    const adminAccount = useIsAdminAccount();
    return !!status?.isAdmin && adminAccount;
}

/** Why the collaboration is locked; names the account that unlocks it if the server does (to administrators only). */
export function useLockedText(): string {
    const { t } = useTranslation();
    const { status } = useCollaboration();
    return status?.lockedAccount
        ? t('collaboration.status.lockedBy', { account: status.lockedAccount })
        : t('collaboration.status.locked');
}
