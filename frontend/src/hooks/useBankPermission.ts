import { AreaPermission } from '../api/collaboration';
import { canEditFinance } from '../api/types';
import { useAuth } from '../context/AuthContext';
import { usePermission } from '../context/CollaborationContext';

/**
 * What the login may do with the bank data of members on this device: only
 * ADMIN and TREASURER may see or change it, and only as far as the device may.
 * Mirrors mayReadBank in the server.
 */
export function useBankPermission(): AreaPermission {
    const { appRole } = useAuth();
    const device = usePermission('membersBank');
    return canEditFinance(appRole) ? device : 'none';
}
