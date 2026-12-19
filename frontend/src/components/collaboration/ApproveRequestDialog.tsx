import React, { useEffect, useState } from 'react';
import {
    Alert, Button, CircularProgress, Dialog, DialogActions, DialogContent, DialogTitle, Stack, TextField, Typography,
} from '@mui/material';
import { useTranslation } from 'react-i18next';
import { approveRequest, ClubJoinRequest, CollaborationError, listRequests, rejectRequest, syncNow } from '../../api/collaboration';
import { useErrorText, useRoleName } from './common';

type Props = {
    request: ClubJoinRequest | null;
    onClose: (result?: 'approved' | 'rejected') => void;
};

/**
 * UX F5: the admin types the safety code the new member reads out. Typing
 * forces a real comparison; two codes side by side are easily clicked away.
 */
export default function ApproveRequestDialog({ request, onClose }: Props) {
    const { t } = useTranslation();
    const errorText = useErrorText();
    const roleName = useRoleName();
    const [code, setCode] = useState('');
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    // The request as last listed: it changes from waiting to ready once the
    // new device has answered the challenge (ADR 0006).
    const [current, setCurrent] = useState<ClubJoinRequest | null>(request);

    useEffect(() => setCurrent(request), [request]);

    const deviceId = current?.deviceId;
    const waiting = !!current?.waiting && !current.error;
    useEffect(() => {
        if (!deviceId || !waiting) return;
        const poll = async () => {
            try {
                await syncNow();
                const found = (await listRequests()).find((r) => r.deviceId === deviceId);
                if (found) setCurrent(found);
            } catch {
                // try again
            }
        };
        const id = window.setInterval(poll, 5000);
        poll();
        return () => window.clearInterval(id);
    }, [deviceId, waiting]);

    const close = (result?: 'approved' | 'rejected') => {
        setCode('');
        setError('');
        onClose(result);
    };

    if (!request || !current) return null;
    const name = current.person;
    const digits = code.replace(/\D/g, '');
    const invalid = current.error;

    const approve = async () => {
        setBusy(true);
        setError('');
        try {
            await approveRequest(request.deviceId, digits);
            close('approved');
        } catch (e) {
            if (e instanceof CollaborationError && e.code === 'WRONG_SAFETY_CODE') {
                setError(t('collaboration.request.wrongCode'));
                setCode('');
            } else if (e instanceof CollaborationError && e.code === 'REVEAL_PENDING') {
                setCurrent({ ...current, waiting: true });
            } else if (e instanceof CollaborationError && e.code === 'TOO_MANY_ATTEMPTS') {
                setError(t('collaboration.request.tooMany'));
                setTimeout(() => close('rejected'), 2500);
            } else {
                setError(errorText(e));
            }
        } finally {
            setBusy(false);
        }
    };

    const reject = async () => {
        setBusy(true);
        try {
            await rejectRequest(request.deviceId);
            close('rejected');
        } catch (e) {
            setError(errorText(e));
        } finally {
            setBusy(false);
        }
    };

    return (
        <Dialog open onClose={() => close()} maxWidth="xs" fullWidth>
            <DialogTitle>{t('collaboration.request.title')}</DialogTitle>
            <DialogContent>
                <Stack spacing={2}>
                    <div>
                        <Typography sx={{ fontWeight: 600 }}>
                            {name}{request.deviceName ? ` – ${request.deviceName}` : ''}
                        </Typography>
                        {request.role && (
                            <Typography variant="body2" color="text.secondary">
                                {t('collaboration.request.invitedAs', { role: roleName(request.role) })}
                            </Typography>
                        )}
                    </div>
                    {invalid ? (
                        <Alert severity={invalid === 'FOREIGN_FILE' || invalid === 'INVITE_CONTESTED' ? 'error' : 'warning'}>
                            {t(`collaboration.request.invalid.${invalid}`, { defaultValue: t('collaboration.request.invalid.default') })}
                        </Alert>
                    ) : waiting ? (
                        <Alert severity="info" icon={<CircularProgress size={18} />}>
                            {t('collaboration.request.waitingForDevice', { name })}
                        </Alert>
                    ) : (
                        <>
                            <Typography>{t('collaboration.request.askCode', { name })}</Typography>
                            <TextField
                                id="collab-safety-input"
                                value={code}
                                onChange={(e) => setCode(e.target.value.replace(/[^\d ]/g, '').slice(0, 7))}
                                placeholder="000 000"
                                inputProps={{
                                    inputMode: 'numeric', autoComplete: 'off',
                                    style: { fontFamily: 'ui-monospace, monospace', fontSize: 24, textAlign: 'center', letterSpacing: '0.1em' },
                                }}
                                onKeyDown={(e) => { if (e.key === 'Enter' && digits.length === 6) approve(); }}
                                sx={{ maxWidth: 200, alignSelf: 'center' }}
                                autoFocus
                            />
                            <Typography variant="body2" color="text.secondary">{t('collaboration.request.mismatchHint')}</Typography>
                        </>
                    )}
                    {error && <Alert severity="error">{error}</Alert>}
                </Stack>
            </DialogContent>
            <DialogActions>
                <Button color="error" onClick={reject} disabled={busy}>{t('collaboration.request.reject')}</Button>
                <Button onClick={() => close()} disabled={busy}>{t('collaboration.request.later')}</Button>
                {!invalid && !waiting && (
                    <Button variant="contained" onClick={approve} disabled={busy || digits.length !== 6}>
                        {t('collaboration.request.approve')}
                    </Button>
                )}
            </DialogActions>
        </Dialog>
    );
}
