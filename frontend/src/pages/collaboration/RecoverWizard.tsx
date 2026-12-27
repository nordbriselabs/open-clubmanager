import React, { useEffect, useState } from 'react';
import { Alert, Box, Button, Checkbox, CircularProgress, FormControlLabel, Stack, TextField, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import {
    AccessListFork, CollaborationError, CollaborationStatus, FolderInfo, getLocalData, getStatus, localDataCopyOf, recoverClub, syncNow,
} from '../../api/collaboration';
import AclForkAlert from '../../components/collaboration/AclForkAlert';
import BranchChoice from '../../components/collaboration/BranchChoice';
import FolderPicker, { folderUsable, joinFolderClub } from '../../components/collaboration/FolderPicker';
import { useErrorText } from '../../components/collaboration/common';
import { useCollaboration } from '../../context/CollaborationContext';
import WizardFrame from './WizardFrame';

/** Names what the person is shown of a fork; an id stands for the content of its branch. */
const forkKey = (f?: AccessListFork) =>
    (f ? [f.rootConflict, f.truncated, ...f.branches.map((b) => b.id).sort()].join() : '');

/** Reports that st says nothing about a fork, because the club is not open. */
const forkUnknown = (st: CollaborationStatus | null) => !st || st.locked || !!st.storageError;

type Notice = 'found' | 'changed' | 'gone' | 'open';

/**
 * UX F12: use the emergency key to become an admin device. During a fork of
 * the access list the person also chooses the branch the club continues with.
 */
export default function RecoverWizard() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const errorText = useErrorText();
    const { status, refresh } = useCollaboration();
    // An interrupted recovery is started again like the first time.
    const needsFolder = !status || status.mode === 'local' || status.mode === 'recovering';

    const [kit, setKit] = useState('');
    const [folder, setFolder] = useState<FolderInfo | null>(null);
    const [hasLocalData, setHasLocalData] = useState(false);
    const [replaceLocal, setReplaceLocal] = useState(false);
    const [person, setPerson] = useState(status?.person ?? '');
    const [deviceName, setDeviceName] = useState(status?.deviceName ?? '');
    const [password, setPassword] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    // The copy of the local data an attempt cleared before it failed. It stays
    // while the person tries again: the data is only there.
    const [clearedCopy, setClearedCopy] = useState('');
    const [done, setDone] = useState(false);
    const [fork, setFork] = useState<AccessListFork | undefined>(status?.aclFork);
    const [branch, setBranch] = useState('');
    const [notice, setNotice] = useState<Notice | ''>('');
    // Device without a club whose shown branches are out of date: the next
    // attempt reads the folder again, and without a fork it recovers at once.
    const [stale, setStale] = useState(false);
    const [staleConfirmed, setStaleConfirmed] = useState(false);

    useEffect(() => {
        if (needsFolder) getLocalData().then((r) => setHasLocalData(r.hasLocalData), () => {});
    }, [needsFolder]);

    // The status is polled; do not wait for the next poll when the page opens.
    useEffect(() => { refresh(); }, [refresh]);

    /** Shows next and drops the choice: the person has to choose again. */
    const showFork = (next: AccessListFork | undefined, why: Notice | '') => {
        setFork(next);
        setBranch('');
        setNotice(why);
        setStale(false);
        setStaleConfirmed(false);
    };

    /** Shows the branches in st unless they are shown already; reports whether they were not. */
    const adoptFork = (st: CollaborationStatus | null): boolean => {
        const next = st?.aclFork;
        if (forkKey(next) === forkKey(fork) || (!next && forkUnknown(st))) return false;
        showFork(next, !next ? 'gone' : fork ? 'changed' : 'found');
        return true;
    };

    // Follow the polled status, but not while a request with the choice runs:
    // its answer decides then.
    const statusFork = forkKey(status?.aclFork);
    useEffect(() => {
        if (!needsFolder && !busy) adoptFork(status);
    }, [statusFork, forkUnknown(status), needsFolder]);

    // On a device without a club the branches belong to the club in the chosen folder.
    useEffect(() => {
        if (needsFolder) showFork(undefined, '');
    }, [folder?.path]);

    const showError = async (e: unknown) => {
        const code = e instanceof CollaborationError ? e.code : '';
        if (code === 'DEVICE_REVOKED') {
            setError(t('collaboration.recover.deviceRemoved'));
            return;
        }
        if (code !== 'ACL_FORK' && code !== 'ACL_BRANCH_UNKNOWN') {
            setError(errorText(e));
            return;
        }
        // The shown branches are not the current ones: load them again. A
        // device without a club has no status to read them from; it gets them
        // with ACL_FORK, which is the answer to the next attempt if not to this.
        let next = (e as CollaborationError).aclFork;
        if (!needsFolder) {
            try {
                const st = await getStatus();
                if (!st.aclFork && forkUnknown(st)) {
                    // Keep what is shown; the choice is checked again when sent.
                    setBranch('');
                    setError(errorText(e));
                    return;
                }
                next = st.aclFork ?? next;
            } catch (statusError) {
                setBranch('');
                setError(errorText(statusError));
                return;
            }
        }
        if (next) {
            showFork(next, fork ? 'changed' : 'found');
        } else if (needsFolder) {
            showFork(undefined, '');
            setStale(true);
        } else {
            showFork(undefined, 'gone');
        }
    };

    const submit = async () => {
        setBusy(true);
        setError('');
        setNotice('');
        try {
            // Without a choice the server continues this device's own branch.
            // So look for a fork first, and only send what is on the screen.
            if (!needsFolder && adoptFork(await syncNow())) return;
            const club = folder ? joinFolderClub(folder) : undefined;
            const st = await recoverClub({
                folder: needsFolder ? club?.path ?? folder?.path : undefined,
                recoveryKit: kit, person, deviceName, password,
                replaceLocalData: hasLocalData && replaceLocal,
                aclBranch: fork ? branch : undefined,
            });
            if (st.aclFork) {
                // Another version arrived meanwhile: the kit has to decide again.
                showFork(st.aclFork, 'open');
                return;
            }
            setKit('');
            setPassword('');
            setDone(true);
        } catch (e) {
            // Whatever the error is, also one that only asks to choose a branch.
            if (localDataCopyOf(e)) {
                setClearedCopy(localDataCopyOf(e));
                // There is no longer data to replace, so do not ask for it again.
                // Read it: after a commit that reported an error it may still be there.
                await getLocalData().then((r) => setHasLocalData(r.hasLocalData), () => {});
            }
            await showError(e);
        } finally {
            refresh();
            setBusy(false);
        }
    };

    if (done) {
        return (
            <WizardFrame title={t('collaboration.recover.title')}>
                <Alert severity="success">{t('collaboration.recover.done')}</Alert>
                <Typography>{t('collaboration.recover.afterRemove')}</Typography>
                <Typography>{t('collaboration.recover.reminder')}</Typography>
                <Box sx={{ display: 'flex', justifyContent: 'flex-end' }}>
                    <Button variant="contained" onClick={() => navigate('/collaboration?tab=people')}>{t('collaboration.recover.toPeople')}</Button>
                </Box>
            </WizardFrame>
        );
    }

    const ready = kit.trim() && person.trim() && password && (!needsFolder || folderUsable(folder, 'join')) && (!needsFolder || !hasLocalData || replaceLocal)
        && (!stale || staleConfirmed) && (!fork || fork.branches.some((b) => b.id === branch));

    return (
        <WizardFrame title={t('collaboration.recover.title')}>
            <Stack spacing={2} component="form" onSubmit={(e: React.FormEvent) => { e.preventDefault(); submit(); }}>
                {status?.mode === 'recovering' && <Alert severity="info">{t('collaboration.status.recovering')}</Alert>}
                {fork && <AclForkAlert fork={fork} withoutClub={needsFolder} />}
                <Alert severity="warning">{t(fork ? 'collaboration.recover.introFork' : 'collaboration.recover.intro')}</Alert>
                {fork && <BranchChoice fork={fork} value={branch} onChange={setBranch} disabled={busy} />}
                <TextField id="collab-recover-kit" label={t('collaboration.recover.kitLabel')} value={kit}
                           onChange={(e) => setKit(e.target.value)} helperText={t('collaboration.recover.kitHelp')}
                           multiline minRows={6} inputProps={{ style: { fontFamily: 'ui-monospace, monospace', fontSize: 13 }, autoComplete: 'off', spellCheck: false }} />
                {needsFolder && (
                    <>
                        <Typography variant="h6">{t('collaboration.join.storageQuestion')}</Typography>
                        <FolderPicker purpose="join" onChange={setFolder} />
                    </>
                )}
                <TextField id="collab-recover-person" label={t('collaboration.create.person')} value={person}
                           onChange={(e) => setPerson(e.target.value)} required />
                <TextField id="collab-recover-device" label={t('collaboration.create.deviceName')} value={deviceName}
                           onChange={(e) => setDeviceName(e.target.value)} />
                <TextField id="collab-recover-password" type="password" label={t('collaboration.create.password')} value={password}
                           onChange={(e) => setPassword(e.target.value)} helperText={t('collaboration.create.passwordHelp')}
                           autoComplete="current-password" required />
                {needsFolder && hasLocalData && (
                    <Alert severity="warning">
                        <Typography sx={{ fontWeight: 600 }}>{t('collaboration.join.localDataTitle')}</Typography>
                        <Typography variant="body2">{t('collaboration.join.localDataText')}</Typography>
                        <FormControlLabel
                            control={<Checkbox id="collab-recover-replace" checked={replaceLocal} onChange={(e) => setReplaceLocal(e.target.checked)} />}
                            label={t('collaboration.join.localDataConfirm')}
                        />
                    </Alert>
                )}
                {/* Next to the button, where the person looks after a click. */}
                <Box aria-live="polite">
                    {notice && <Alert severity={notice === 'gone' ? 'info' : 'warning'}>{t(`collaboration.recover.notice.${notice}`)}</Alert>}
                    {stale && (
                        <Alert severity="warning">
                            <Typography variant="body2">{t('collaboration.recover.stale')}</Typography>
                            {hasLocalData && <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.recover.staleLocalData')}</Typography>}
                            <FormControlLabel
                                control={<Checkbox id="collab-recover-stale" checked={staleConfirmed} disabled={busy} onChange={(e) => setStaleConfirmed(e.target.checked)} />}
                                label={t('collaboration.recover.staleConfirm')}
                            />
                        </Alert>
                    )}
                </Box>
                {error && <Alert severity="error">{error}</Alert>}
                {clearedCopy && (
                    <Alert id="collab-recover-cleared" severity="warning" sx={{ wordBreak: 'break-word' }}>
                        {t('collaboration.join.localDataCleared', { copy: clearedCopy })}
                    </Alert>
                )}
                <Box sx={{ display: 'flex', justifyContent: 'space-between' }}>
                    <Button onClick={() => navigate(-1)} disabled={busy}>{t('buttons.abort')}</Button>
                    <Button type="submit" variant="contained" disabled={busy || !ready}>
                        {busy ? <CircularProgress size={18} /> : t(fork ? 'collaboration.recover.submitFork' : 'collaboration.recover.submit')}
                    </Button>
                </Box>
            </Stack>
        </WizardFrame>
    );
}
