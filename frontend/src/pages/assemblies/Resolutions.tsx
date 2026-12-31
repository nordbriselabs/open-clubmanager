import { useEffect, useState } from 'react';
import {
    Alert,
    Autocomplete,
    Box,
    Button,
    Checkbox,
    Chip,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    FormControlLabel,
    IconButton,
    MenuItem,
    TextField,
    Tooltip,
    Typography,
} from '@mui/material';
import { Delete, Edit, HowToRegOutlined, WarningAmber } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import {
    MAX_RESOLUTION_TEXT,
    MAX_VOTES,
    Resolution,
    ResolutionElection,
    ResolutionInput,
    ResolutionOutcome,
    suggestOutcome,
} from '../../api/assemblies';
import LoadError from '../../components/common/LoadError';
import { useMembers } from '../../hooks/useMembers';
import { fetchRoleMembers, fetchRoles } from '../../api/roles';
import { Member, MemberSummary, Role } from '../../api/types';

/** Whether text is a whole number of votes (0 to MAX_VOTES). */
const validVotes = (text: string) => {
    const n = Number(text);
    return text.trim() !== '' && Number.isInteger(n) && n >= 0 && n <= MAX_VOTES;
};

/** The elected member's name, or a note when the member is gone. */
function electedName(e: ResolutionElection, removed: string) {
    return e.memberRemoved ? removed : `${e.memberFirstName} ${e.memberLastName}`.trim();
}

/** The office of an election, or a note when the role is gone. */
function officeName(e: ResolutionElection, removed: string) {
    return e.roleRemoved ? removed : e.roleName;
}

/** The election of a resolution: who was elected to which office, and whether it was taken over. */
function ElectionLine({ resolution, canEdit, onApply }: {
    resolution: Resolution;
    canEdit: boolean;
    onApply: (r: Resolution) => void;
}) {
    const { t } = useTranslation();
    const e = resolution.election;
    if (!e) return null;
    const gone = e.roleRemoved || e.memberRemoved;
    return (
        <Box display="flex" flexWrap="wrap" alignItems="center" gap={1} mt={0.5}>
            <Typography variant="body2" display="flex" alignItems="center" gap={0.5}>
                <HowToRegOutlined fontSize="small" />
                {t('assemblies.elections.summary', {
                    member: electedName(e, t('assemblies.elections.memberRemoved')),
                    role: officeName(e, t('assemblies.elections.roleRemoved')),
                })}
            </Typography>
            {e.held && <Chip size="small" color="success" variant="outlined" label={t('assemblies.elections.held')} />}
            {!e.held && gone && (
                <Typography variant="body2" color="text.secondary">{t('assemblies.elections.gone')}</Typography>
            )}
            {!e.held && !gone && canEdit && resolution.outcome === 'adopted' && (
                <Button size="small" onClick={() => onApply(resolution)}>{t('assemblies.elections.apply')}</Button>
            )}
        </Box>
    );
}

/** The resolutions of one agenda item, each with votes, outcome, election and the warning on too many votes. */
export function ResolutionItems({ resolutions, presentCount, canEdit, onEdit, onDelete, onApply }: {
    resolutions: Resolution[];
    presentCount: number | null;
    canEdit: boolean;
    onEdit: (r: Resolution) => void;
    onDelete: (r: Resolution) => void;
    onApply: (r: Resolution) => void;
}) {
    const { t } = useTranslation();
    if (resolutions.length === 0) return null;
    return (
        <Box display="flex" flexDirection="column" gap={1} mt={1}>
            {resolutions.map((r) => (
                <Box key={r.id} sx={{ borderLeft: 3, borderColor: r.outcome === 'adopted' ? 'success.main' : 'text.disabled', pl: 1.5 }}>
                    <Box display="flex" alignItems="flex-start" gap={1}>
                        <Typography variant="body2" sx={{ whiteSpace: 'pre-wrap', flexGrow: 1, minWidth: 0 }}>{r.text}</Typography>
                        {canEdit && (
                            <Box display="flex" flexShrink={0}>
                                <Tooltip title={t('assemblies.resolutions.edit')}>
                                    <IconButton size="small" aria-label={t('assemblies.resolutions.edit')} onClick={() => onEdit(r)}><Edit fontSize="small" /></IconButton>
                                </Tooltip>
                                <Tooltip title={t('assemblies.resolutions.delete')}>
                                    <IconButton size="small" aria-label={t('assemblies.resolutions.delete')} onClick={() => onDelete(r)}><Delete fontSize="small" /></IconButton>
                                </Tooltip>
                            </Box>
                        )}
                    </Box>
                    <Box display="flex" flexWrap="wrap" alignItems="center" gap={1}>
                        <Chip size="small" variant="outlined" color={r.outcome === 'adopted' ? 'success' : 'default'}
                              label={t(`assemblies.resolutions.${r.outcome}`)} />
                        <Typography variant="body2" color="text.secondary">
                            {t('assemblies.resolutions.votes', { yes: r.votesYes, no: r.votesNo, abstain: r.votesAbstain })}
                        </Typography>
                        {r.exceedsPresent && presentCount !== null && (
                            <Typography variant="body2" color="warning.main" display="flex" alignItems="center" gap={0.5}>
                                <WarningAmber fontSize="small" />
                                {t('assemblies.resolutions.exceedsPresent', { votes: r.votesYes + r.votesNo + r.votesAbstain, present: presentCount })}
                            </Typography>
                        )}
                    </Box>
                    <ElectionLine resolution={r} canEdit={canEdit} onApply={onApply} />
                </Box>
            ))}
        </Box>
    );
}

/**
 * Asks for the explicit confirmation before an adopted election is taken over
 * as a club office, and whether previous holders leave the office.
 */
export function ApplyElectionDialog({ resolution, onClose, onConfirm }: {
    resolution: Resolution;
    onClose: () => void;
    onConfirm: (removePreviousHolders: boolean) => Promise<void>;
}) {
    const { t } = useTranslation();
    const e = resolution.election;
    const [holders, setHolders] = useState<MemberSummary[] | null>(null);
    const [failed, setFailed] = useState(false);
    const [removePrevious, setRemovePrevious] = useState(false);
    const [busy, setBusy] = useState(false);

    useEffect(() => {
        if (!e) return;
        let current = true;
        fetchRoleMembers(e.roleId)
            .then((list) => { if (current) setHolders(list.filter((m) => m.id !== e.memberId)); })
            .catch(() => { if (current) setFailed(true); });
        return () => { current = false; };
    }, [e]);

    if (!e) return null;
    const member = electedName(e, t('assemblies.elections.memberRemoved'));
    const role = officeName(e, t('assemblies.elections.roleRemoved'));
    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="sm">
            <DialogTitle>{t('assemblies.elections.applyTitle')}</DialogTitle>
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <Typography>{t('assemblies.elections.applyText', { member, role })}</Typography>
                    {failed && <Alert severity="warning">{t('assemblies.elections.holdersFailed')}</Alert>}
                    {holders && holders.length === 0 && (
                        <Typography variant="body2" color="text.secondary">{t('assemblies.elections.noPreviousHolders', { role })}</Typography>
                    )}
                    {holders && holders.length > 0 && (
                        <Box>
                            <Typography variant="body2">{t('assemblies.elections.previousHolders', { role })}</Typography>
                            <Typography variant="body2" component="ul" sx={{ mt: 0.5, mb: 1, pl: 3 }}>
                                {holders.map((m) => <li key={m.id}>{`${m.firstName} ${m.lastName} (${m.number})`}</li>)}
                            </Typography>
                            <FormControlLabel
                                control={<Checkbox checked={removePrevious} onChange={(ev) => setRemovePrevious(ev.target.checked)} />}
                                label={t('assemblies.elections.removePrevious', { count: holders.length })} />
                        </Box>
                    )}
                    <Typography variant="body2" color="text.secondary">{t('assemblies.elections.appRolesUnchanged')}</Typography>
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={busy || (holders === null && !failed)}
                        onClick={() => {
                            setBusy(true);
                            void onConfirm(removePrevious && (holders?.length ?? 0) > 0).finally(() => setBusy(false));
                        }}>
                    {t('assemblies.elections.confirm')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}

/** Records or changes a resolution. The outcome follows the simple majority until the user picks one. */
export function ResolutionDialog({ resolution, itemTitle, presentCount, onClose, onSave }: {
    resolution?: Resolution;
    itemTitle: string;
    presentCount: number | null;
    onClose: () => void;
    onSave: (input: ResolutionInput) => Promise<void>;
}) {
    const { t } = useTranslation();
    const [text, setText] = useState(resolution?.text ?? '');
    const [yes, setYes] = useState(resolution ? String(resolution.votesYes) : '');
    const [no, setNo] = useState(resolution ? String(resolution.votesNo) : '');
    const [abstain, setAbstain] = useState(resolution ? String(resolution.votesAbstain) : '0');
    // An existing resolution keeps its confirmed outcome; a new one follows the suggestion until the user picks one.
    const [chosen, setChosen] = useState<ResolutionOutcome | null>(resolution?.outcome ?? null);
    const stored = resolution?.election ?? null;
    const [isElection, setIsElection] = useState(stored !== null);
    const [roleId, setRoleId] = useState(stored?.roleId ?? '');
    const [memberId, setMemberId] = useState(stored?.memberId ?? '');
    const [roles, setRoles] = useState<Role[]>([]);
    const { members, loaded } = useMembers();

    useEffect(() => {
        let current = true;
        fetchRoles().then((r) => { if (current) setRoles(r); }).catch(() => undefined);
        return () => { current = false; };
    }, []);

    const votesValid = [yes, no, abstain].every(validVotes);
    const suggestion = suggestOutcome(Number(yes) || 0, Number(no) || 0);
    const outcome = chosen ?? suggestion;
    const total = (Number(yes) || 0) + (Number(no) || 0) + (Number(abstain) || 0);
    const exceeds = votesValid && presentCount !== null && total > presentCount;
    const electionValid = !isElection || (roleId !== '' && memberId !== '');
    const valid = text.trim() !== '' && text.trim().length <= MAX_RESOLUTION_TEXT && votesValid && electionValid;
    // An unchanged election is left out, so the server keeps it even when its
    // role or member was deleted since; null clears it.
    const election = (): ResolutionInput['election'] => {
        if (!isElection) return stored ? null : undefined;
        if (stored && stored.roleId === roleId && stored.memberId === memberId) return undefined;
        return { roleId, memberId };
    };
    const memberLabel = (m: Member) => `${m.firstName ?? ''} ${m.lastName ?? ''} (${m.number ?? ''})`;
    const storedGone = stored !== null && stored.roleId === roleId && stored.memberId === memberId && (stored.roleRemoved || stored.memberRemoved);

    const votesField = (label: string, value: string, set: (v: string) => void) => (
        <TextField size="small" type="number" required label={label} value={value} onChange={(e) => set(e.target.value)}
                   error={value !== '' && !validVotes(value)}
                   helperText={value !== '' && !validVotes(value) ? t('assemblies.resolutions.votesInvalid') : ' '}
                   slotProps={{ htmlInput: { min: 0, max: MAX_VOTES, step: 1 } }} sx={{ flex: 1, minWidth: 110 }} />
    );

    return (
        <Dialog open onClose={onClose} fullWidth maxWidth="sm">
            <DialogTitle>{resolution ? t('assemblies.resolutions.edit') : t('assemblies.resolutions.new')}</DialogTitle>
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <Typography variant="body2" color="text.secondary">{itemTitle}</Typography>
                    <TextField autoFocus required multiline minRows={2} label={t('assemblies.resolutions.text')} value={text}
                               onChange={(e) => setText(e.target.value)} slotProps={{ htmlInput: { maxLength: MAX_RESOLUTION_TEXT } }} />
                    <Box display="flex" flexWrap="wrap" gap={2}>
                        {votesField(t('assemblies.resolutions.yes'), yes, setYes)}
                        {votesField(t('assemblies.resolutions.no'), no, setNo)}
                        {votesField(t('assemblies.resolutions.abstain'), abstain, setAbstain)}
                    </Box>
                    <TextField select size="small" label={t('assemblies.resolutions.outcome')} value={outcome}
                               onChange={(e) => setChosen(e.target.value as ResolutionOutcome)}
                               helperText={outcome === suggestion
                                   ? t('assemblies.resolutions.suggestion', { outcome: t(`assemblies.resolutions.${suggestion}`) })
                                   : t('assemblies.resolutions.overridden', { outcome: t(`assemblies.resolutions.${suggestion}`) })}>
                        <MenuItem value="adopted">{t('assemblies.resolutions.adopted')}</MenuItem>
                        <MenuItem value="rejected">{t('assemblies.resolutions.rejected')}</MenuItem>
                    </TextField>
                    <FormControlLabel
                        control={<Checkbox checked={isElection} onChange={(e) => setIsElection(e.target.checked)} />}
                        label={t('assemblies.elections.isElection')} />
                    {isElection && (
                        <Box display="flex" flexDirection="column" gap={2}>
                            <Autocomplete options={roles} value={roles.find((r) => r.id === roleId) ?? null}
                                          onChange={(_e, v) => setRoleId(v?.id ?? '')} getOptionLabel={(r) => r.name}
                                          renderInput={(p) => <TextField {...p} required label={t('assemblies.elections.role')} />} />
                            <LoadError loaded={loaded} message={t('memberPicker.loadFailed')} />
                            <Autocomplete options={members} value={members.find((m) => m.id === memberId) ?? null}
                                          onChange={(_e, v) => setMemberId(v?.id ?? '')} getOptionLabel={memberLabel}
                                          renderInput={(p) => <TextField {...p} required label={t('assemblies.elections.member')} />} />
                            {storedGone && (
                                <Typography variant="body2" color="text.secondary">{t('assemblies.elections.gone')}</Typography>
                            )}
                            <Typography variant="body2" color="text.secondary">{t('assemblies.elections.markHint')}</Typography>
                        </Box>
                    )}
                    {exceeds && (
                        <Alert severity="warning">{t('assemblies.resolutions.exceedsPresent', { votes: total, present: presentCount })}</Alert>
                    )}
                    {presentCount === null && (
                        <Typography variant="body2" color="text.secondary">{t('assemblies.resolutions.noAttendance')}</Typography>
                    )}
                </Box>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={!valid}
                        onClick={() => void onSave({ text: text.trim(), votesYes: Number(yes), votesNo: Number(no), votesAbstain: Number(abstain), outcome,
                            election: election() })}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
