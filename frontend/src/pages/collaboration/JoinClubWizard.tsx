import React, { useEffect, useState } from 'react';
import { Alert, Box, Button, Checkbox, CircularProgress, FormControlLabel, Stack, TextField, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import {
    cancelJoin, CollaborationError, FolderInfo, getJoinState, getLocalData, joinClub, JoinState, localDataCopyOf, syncNow,
} from '../../api/collaboration';
import FolderPicker, { folderUsable, joinFolderClub } from '../../components/collaboration/FolderPicker';
import { SafetyCodeDisplay, useErrorText, useRoleName } from '../../components/collaboration/common';
import { useCollaboration } from '../../context/CollaborationContext';
import WizardFrame from './WizardFrame';

const CODE_CHARS = /^[A-Z2-7]*$/;
/** Invite codes have 26 characters; 24 characters are codes of older admin apps (ADR 0006). */
const CODE_LENGTH = 26;
const OLD_CODE_LENGTH = 24;

export function normalizeInviteCode(code: string): string {
    return code.toUpperCase().replace(/[^A-Z0-9]/g, '');
}

/** UX F4: join a club with an invite code, then wait for approval. */
export default function JoinClubWizard() {
    const { t, i18n } = useTranslation();
    const navigate = useNavigate();
    const genericErrorText = useErrorText();
    // Join-specific wording for invite errors, which mean something else on
    // the admin side.
    const errorText = (e: unknown) => {
        const key = e instanceof CollaborationError ? `collaboration.join.errors.${e.code}` : '';
        return key && i18n.exists(key) ? t(key) : genericErrorText(e);
    };
    const roleName = useRoleName();
    const { status, refresh } = useCollaboration();

    const [step, setStep] = useState(0);
    const [code, setCode] = useState('');
    const [folder, setFolder] = useState<FolderInfo | null>(null);
    const [hasLocalData, setHasLocalData] = useState(false);
    const [replaceLocal, setReplaceLocal] = useState(false);
    const [person, setPerson] = useState('');
    const [deviceName, setDeviceName] = useState('');
    const [password, setPassword] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    // The copy of the local data an attempt cleared before it failed. It stays
    // while the person tries again: the data is only there.
    const [clearedCopy, setClearedCopy] = useState('');
    const [join, setJoin] = useState<JoinState | null>(null);
    const [result, setResult] = useState<'member' | 'revoked' | 'notAdmitted' | 'failed' | null>(null);
    const [failure, setFailure] = useState('');
    const [cancelling, setCancelling] = useState(false);
    const [notice, setNotice] = useState('');
    const [role, setRole] = useState('');

    const normalized = normalizeInviteCode(code);
    const codeError = !CODE_CHARS.test(normalized)
        ? t('collaboration.join.codeInvalid')
        : normalized.length === OLD_CODE_LENGTH ? t('collaboration.join.errors.OUTDATED_INVITE_CODE')
        : normalized.length > CODE_LENGTH ? t('collaboration.join.codeLong')
        : normalized.length > 0 && normalized.length < CODE_LENGTH ? t('collaboration.join.codeShort') : '';

    // Opened while a request is already pending: go straight to the waiting screen.
    useEffect(() => {
        if (status?.mode === 'joining' && !join) {
            getJoinState().then((r) => {
                setJoin(r);
                setStep(3);
            }, () => {});
        }
    }, [status?.mode, join]);

    useEffect(() => {
        getLocalData().then((r) => setHasLocalData(r.hasLocalData), () => {});
    }, []);

    // Wait for the admin's challenge and then for approval: synchronize
    // actively, so both show up within seconds instead of at the next
    // background refresh.
    useEffect(() => {
        if (step !== 3 || result) return;
        const poll = async () => {
            try {
                const st = await syncNow();
                if (st.mode === 'member') {
                    setRole(st.role ?? '');
                    setResult('member');
                    refresh();
                } else if (st.mode === 'revoked') {
                    setResult('revoked');
                } else if (st.mode === 'local') {
                    // Rejected by the board, failed, or cancelled elsewhere.
                    setJoin(null);
                    if (st.joinRejected) setResult('notAdmitted');
                    else if (st.joinFailed) {
                        setFailure(st.joinFailed);
                        setResult('failed');
                    } else setStep(0);
                    refresh();
                } else {
                    setJoin(await getJoinState());
                }
            } catch {
                // try again
            }
        };
        const id = window.setInterval(poll, 5000);
        poll();
        return () => window.clearInterval(id);
    }, [step, result, refresh]);

    const submit = async () => {
        if (!folder) return;
        setBusy(true);
        setError('');
        try {
            const club = joinFolderClub(folder);
            const res = await joinClub({
                folder: club?.path ?? folder.path, code: normalized, person, deviceName, password,
                replaceLocalData: hasLocalData && replaceLocal,
            });
            setPassword('');
            setJoin(res);
            setStep(3);
            refresh();
        } catch (e) {
            setError(errorText(e));
            if (localDataCopyOf(e)) {
                setClearedCopy(localDataCopyOf(e));
                // There is no longer data to replace, so do not ask for it again.
                // Read it: after a commit that reported an error it may still be there.
                await getLocalData().then((r) => setHasLocalData(r.hasLocalData), () => {});
            }
        } finally {
            setBusy(false);
        }
    };

    const cancel = async () => {
        setCancelling(true);
        setError('');
        try {
            await cancelJoin();
            // Update the shared status first, so the wizard does not jump
            // back to the waiting screen.
            await refresh();
            const needsNewInvite = !!join?.challengeFixed;
            setJoin(null);
            setStep(0);
            setNotice(t(needsNewInvite ? 'collaboration.join.cancelledNewInvite' : 'collaboration.join.cancelled'));
        } catch (e) {
            setError(errorText(e));
            refresh();
        } finally {
            setCancelling(false);
        }
    };

    const retry = () => {
        setResult(null);
        setFailure('');
        setJoin(null);
        setStep(0);
    };

    const failedText = (reason?: string) => t(`collaboration.join.failed.${reason}`, { defaultValue: t('collaboration.join.notAdmitted') });

    const steps = ['code', 'storage', 'name', 'safety'].map((s) => t(`collaboration.join.steps.${s}`));

    // This device has a club, so it cannot join one. Step 3 shows the end of
    // its own join, which also makes it a member.
    if (step < 3 && (status?.mode === 'member' || status?.mode === 'revoked')) {
        return (
            <WizardFrame title={t('collaboration.join.title')}>
                <Alert severity="info" action={
                    <Button color="inherit" onClick={() => navigate('/collaboration')}>{t('collaboration.join.toSettings')}</Button>
                }>
                    {t('collaboration.join.errors.ALREADY_IN_CLUB')}
                </Alert>
            </WizardFrame>
        );
    }

    return (
        <WizardFrame title={t('collaboration.join.title')} steps={steps} active={step}>
            {step === 0 && !result && (
                <Stack spacing={2}>
                    {notice && <Alert severity="info" onClose={() => setNotice('')}>{notice}</Alert>}
                    {!notice && status?.mode === 'local' && status.joinRejected && (
                        <Alert severity="error">{t('collaboration.join.notAdmitted')}</Alert>
                    )}
                    {!notice && status?.mode === 'local' && status.joinFailed && (
                        <Alert severity="error">{failedText(status.joinFailed)}</Alert>
                    )}
                    <TextField
                        id="collab-invite-code"
                        label={t('collaboration.join.codeLabel')}
                        value={code}
                        onChange={(e) => setCode(e.target.value)}
                        placeholder="XXXX-XXXX-XXXX-XXXX-XXXX-XXXX-XX"
                        inputProps={{ autoComplete: 'off', style: { fontFamily: 'ui-monospace, monospace', textTransform: 'uppercase', letterSpacing: '0.06em' } }}
                        error={!!codeError}
                        helperText={codeError || t('collaboration.join.codeHelp')}
                        autoFocus
                    />
                    <Box sx={{ display: 'flex', justifyContent: 'space-between' }}>
                        <Button onClick={() => navigate(-1)}>{t('buttons.abort')}</Button>
                        <Button variant="contained" disabled={normalized.length !== CODE_LENGTH || !!codeError} onClick={() => setStep(1)}>
                            {t('collaboration.key.continue')}
                        </Button>
                    </Box>
                </Stack>
            )}

            {step === 1 && (
                <Stack spacing={2}>
                    <Typography variant="h6">{t('collaboration.join.storageQuestion')}</Typography>
                    <Typography color="text.secondary">{t('collaboration.join.storageIntro')}</Typography>
                    <FolderPicker purpose="join" onChange={setFolder} />
                    <Box sx={{ display: 'flex', justifyContent: 'space-between' }}>
                        <Button onClick={() => setStep(0)}>{t('buttons.back', 'Zurück')}</Button>
                        <Button variant="contained" disabled={!folderUsable(folder, 'join')} onClick={() => setStep(2)}>
                            {t('collaboration.key.continue')}
                        </Button>
                    </Box>
                </Stack>
            )}

            {step === 2 && (
                <Stack spacing={2} component="form" onSubmit={(e: React.FormEvent) => { e.preventDefault(); submit(); }}>
                    <TextField id="collab-join-person" label={t('collaboration.create.person')} value={person}
                               onChange={(e) => setPerson(e.target.value)} required autoFocus />
                    <TextField id="collab-join-device" label={t('collaboration.create.deviceName')} value={deviceName}
                               onChange={(e) => setDeviceName(e.target.value)} helperText={t('collaboration.create.deviceHelp')} />
                    <TextField id="collab-join-password" type="password" label={t('collaboration.create.password')} value={password}
                               onChange={(e) => setPassword(e.target.value)} helperText={t('collaboration.create.passwordHelp')}
                               autoComplete="current-password" required />
                    {hasLocalData && (
                        <Alert severity="warning">
                            <Typography sx={{ fontWeight: 600 }}>{t('collaboration.join.localDataTitle')}</Typography>
                            <Typography variant="body2">{t('collaboration.join.localDataText')}</Typography>
                            <FormControlLabel
                                control={<Checkbox id="collab-join-replace" checked={replaceLocal} onChange={(e) => setReplaceLocal(e.target.checked)} />}
                                label={t('collaboration.join.localDataConfirm')}
                            />
                        </Alert>
                    )}
                    {error && <Alert severity="error">{error}</Alert>}
                    {clearedCopy && (
                        <Alert id="collab-join-cleared" severity="warning" sx={{ wordBreak: 'break-word' }}>
                            {t('collaboration.join.localDataCleared', { copy: clearedCopy })}
                        </Alert>
                    )}
                    <Box sx={{ display: 'flex', justifyContent: 'space-between' }}>
                        <Button onClick={() => setStep(1)} disabled={busy}>{t('buttons.back', 'Zurück')}</Button>
                        <Button type="submit" variant="contained"
                                disabled={busy || !person.trim() || !password || (hasLocalData && !replaceLocal)}>
                            {busy ? <CircularProgress size={18} /> : t('collaboration.join.submit')}
                        </Button>
                    </Box>
                </Stack>
            )}

            {step === 3 && !result && (
                <Stack spacing={2}>
                    <Typography variant="h6">{t('collaboration.join.safetyTitle')}</Typography>
                    {join?.state === 'outdated' ? (
                        <Alert severity="warning">{t('collaboration.join.outdatedRequest')}</Alert>
                    ) : join?.state === 'ready' ? (
                        <>
                            <Typography>{t('collaboration.join.safetyText')}</Typography>
                            <SafetyCodeDisplay code={join.safetyCode} />
                            <Typography>{t('collaboration.join.safetyWait')}</Typography>
                            <Alert severity="info" icon={<CircularProgress size={18} />}>{t('collaboration.join.waiting')}</Alert>
                        </>
                    ) : (
                        <Alert severity="info" icon={<CircularProgress size={18} />}>{t('collaboration.join.waitingForAdmin')}</Alert>
                    )}
                    {join?.warning && <Alert severity="error">{t('collaboration.join.foreignFile')}</Alert>}
                    {error && <Alert severity="error">{error}</Alert>}
                    <Typography variant="body2" color="text.secondary">
                        {t(join?.challengeFixed ? 'collaboration.join.cancelHintNewInvite' : 'collaboration.join.cancelHint')}
                    </Typography>
                    <Box>
                        <Button id="collab-cancel-join" variant="outlined" color="inherit" onClick={cancel} disabled={cancelling}>
                            {cancelling ? <CircularProgress size={18} /> : t('collaboration.join.cancel')}
                        </Button>
                    </Box>
                </Stack>
            )}

            {result === 'member' && (
                <Stack spacing={2}>
                    <Alert severity="success">{t('collaboration.join.welcome', { role: roleName(role) })}</Alert>
                    <Box sx={{ display: 'flex', justifyContent: 'flex-end' }}>
                        <Button variant="contained" onClick={() => navigate('/dashboard')}>{t('collaboration.join.toApp')}</Button>
                    </Box>
                </Stack>
            )}
            {result === 'revoked' && <Alert severity="error">{t('collaboration.join.rejected')}</Alert>}
            {(result === 'notAdmitted' || result === 'failed') && (
                <Stack spacing={2}>
                    <Alert severity="error">{result === 'failed' ? failedText(failure) : t('collaboration.join.notAdmitted')}</Alert>
                    <Box sx={{ display: 'flex', justifyContent: 'space-between' }}>
                        <Button onClick={() => navigate('/dashboard')}>{t('collaboration.join.toApp')}</Button>
                        <Button variant="contained" onClick={retry}>{t('collaboration.join.retry')}</Button>
                    </Box>
                </Stack>
            )}
        </WizardFrame>
    );
}
