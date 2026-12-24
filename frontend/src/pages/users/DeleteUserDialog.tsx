import React, { useState } from 'react';
import {
    Alert,
    Button,
    Checkbox,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    FormControlLabel,
    Stack,
    TextField,
    Typography,
} from '@mui/material';
import { useTranslation } from 'react-i18next';
import { AppUser } from '../../api/types';
import { AccountDeviceKeys, deleteAppUser, deviceKeysAtStake } from '../../api/users';
import { CollaborationError, takeOverKeys } from '../../api/collaboration';
import { useAuth } from '../../context/AuthContext';
import { useCollaboration } from '../../context/CollaborationContext';

/** What stops on this computer, by the mode of the collaboration. */
function consequenceKey(mode: AccountDeviceKeys['mode']): string {
    switch (mode) {
        case 'joining': return 'users.dialogs.delete.keys.lossJoining';
        case 'recovering': return 'users.dialogs.delete.keys.lossRecovering';
        case 'creating': return 'users.dialogs.delete.keys.lossCreating';
        default: return 'users.dialogs.delete.keys.lossMember';
    }
}

function takeOverErrorKey(e: unknown): string {
    const code = e instanceof CollaborationError ? e.code : undefined;
    switch (code) {
        case 'WRONG_PASSWORD': return 'users.errors.wrongPassword';
        case 'LOCKED': return 'users.errors.keysLocked';
        case 'KEYS_PASSWORD_MISMATCH': return 'users.errors.keysPasswordMismatch';
        default: return 'users.errors.takeOverFailed';
    }
}

/**
 * Asks before an account is deleted. The server refuses it if the password of the account may be the only one that
 * opens the device keys. Then the administrator takes over the keys first, or, if they are locked, has to accept what
 * is lost. Mount it anew for each account.
 */
export default function DeleteUserDialog({ user, onClose, onDeleted }: {
    user: AppUser;
    onClose: () => void;
    onDeleted: () => void;
}) {
    const { t } = useTranslation();
    const { email: ownEmail } = useAuth();
    const { refresh } = useCollaboration();
    const [keys, setKeys] = useState<AccountDeviceKeys | null>(null);
    const [password, setPassword] = useState('');
    const [accepted, setAccepted] = useState(false);
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);

    const names = { email: user.email, admin: ownEmail ?? '' };
    const own = user.email === ownEmail;

    const remove = async (acceptLockedKeys: boolean, failed: string) => {
        try {
            await deleteAppUser(user.id, acceptLockedKeys);
        } catch (e) {
            const atStake = deviceKeysAtStake(e);
            if (atStake) {
                setKeys(atStake);
                setAccepted(false);
            }
            // The first refusal is no failure: the dialog goes on with the keys.
            if (!atStake || keys) setError(t(failed));
            return;
        }
        void refresh();
        onDeleted();
    };

    const run = async (action: () => Promise<void>) => {
        setBusy(true);
        setError('');
        try {
            await action();
        } finally {
            setBusy(false);
        }
    };

    const confirmDelete = () => run(() => remove(false, 'users.errors.deleteFailed'));
    const deleteAnyway = () => run(() => remove(true, 'users.errors.deleteFailed'));
    const takeOverAndDelete = () => run(async () => {
        try {
            await takeOverKeys(password);
        } catch (e) {
            // The account stays.
            setError(t(takeOverErrorKey(e)));
            return;
        }
        await remove(false, 'users.errors.deleteAfterTakeOver');
    });

    const protects = (state: 'open' | 'locked') =>
        t(`users.dialogs.delete.keys.${keys?.accountKnown ? 'known' : 'unknown'}`, names) + ' ' +
        t(`users.dialogs.delete.keys.${state}`);

    return (
        <Dialog open onClose={busy ? undefined : onClose} maxWidth={keys ? 'sm' : 'xs'} fullWidth>
            <DialogTitle>{t('users.dialogs.delete.title')}</DialogTitle>
            <DialogContent>
                {!keys && <Typography>{t('users.dialogs.delete.confirm', names)}</Typography>}
                {keys && own && (
                    <Stack spacing={2}>
                        <Alert severity="warning">{protects(keys.locked ? 'locked' : 'open')}</Alert>
                        <Typography>{t('users.dialogs.delete.keys.own', names)}</Typography>
                    </Stack>
                )}
                {keys && !own && !keys.locked && (
                    <Stack spacing={2}>
                        <Alert severity="warning">{protects('open')}</Alert>
                        <Typography>{t('users.dialogs.delete.keys.takeOver')}</Typography>
                        <Typography>{t('users.dialogs.delete.keys.takeOverAfter', names)}</Typography>
                        <TextField
                            id="delete-user-own-password"
                            label={t('users.dialogs.delete.keys.password', names)}
                            type="password"
                            autoComplete="current-password"
                            value={password}
                            onChange={(e) => setPassword(e.target.value)}
                            onKeyDown={(e) => {
                                if (e.key === 'Enter' && password && !busy) void takeOverAndDelete();
                            }}
                            autoFocus
                            fullWidth
                            required
                        />
                    </Stack>
                )}
                {keys && !own && keys.locked && (
                    <Stack spacing={2}>
                        <Alert severity="warning">{protects('locked')}</Alert>
                        <Typography>{t('users.dialogs.delete.keys.loginFirst', names)}</Typography>
                        <Typography>{t(consequenceKey(keys.mode))}</Typography>
                        {(keys.unsentChanges > 0 || keys.mode === 'member') && (
                            <Typography sx={{ fontWeight: keys.unsentChanges > 0 ? 600 : 400 }}>
                                {keys.unsentChanges > 0
                                    ? t('users.dialogs.delete.keys.unsent', { count: keys.unsentChanges })
                                    : t('users.dialogs.delete.keys.nothingUnsent')}
                            </Typography>
                        )}
                        <FormControlLabel
                            control={<Checkbox id="delete-user-accept" checked={accepted} onChange={(e) => setAccepted(e.target.checked)} />}
                            label={t('users.dialogs.delete.keys.accept')}
                        />
                    </Stack>
                )}
                {error && <Alert severity="error" sx={{ mt: 2 }}>{error}</Alert>}
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose} disabled={busy}>{t('buttons.abort')}</Button>
                {!keys && (
                    <Button variant="contained" color="error" onClick={confirmDelete} disabled={busy}>
                        {t('buttons.delete')}
                    </Button>
                )}
                {keys && !own && !keys.locked && (
                    <Button variant="contained" color="error" onClick={takeOverAndDelete} disabled={busy || !password}>
                        {t('users.dialogs.delete.keys.takeOverButton')}
                    </Button>
                )}
                {keys && !own && keys.locked && (
                    <Button variant="contained" color="error" onClick={deleteAnyway} disabled={busy || !accepted}>
                        {t('users.dialogs.delete.keys.deleteAnyway')}
                    </Button>
                )}
            </DialogActions>
        </Dialog>
    );
}
