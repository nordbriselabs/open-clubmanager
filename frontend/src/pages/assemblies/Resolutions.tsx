import { useState } from 'react';
import {
    Alert,
    Box,
    Button,
    Chip,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    IconButton,
    MenuItem,
    TextField,
    Tooltip,
    Typography,
} from '@mui/material';
import { Delete, Edit, WarningAmber } from '@mui/icons-material';
import { useTranslation } from 'react-i18next';
import {
    MAX_RESOLUTION_TEXT,
    MAX_VOTES,
    Resolution,
    ResolutionInput,
    ResolutionOutcome,
    suggestOutcome,
} from '../../api/assemblies';

/** Whether text is a whole number of votes (0 to MAX_VOTES). */
const validVotes = (text: string) => {
    const n = Number(text);
    return text.trim() !== '' && Number.isInteger(n) && n >= 0 && n <= MAX_VOTES;
};

/** The resolutions of one agenda item, each with votes, outcome and the warning on too many votes. */
export function ResolutionItems({ resolutions, presentCount, canEdit, onEdit, onDelete }: {
    resolutions: Resolution[];
    presentCount: number | null;
    canEdit: boolean;
    onEdit: (r: Resolution) => void;
    onDelete: (r: Resolution) => void;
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
                </Box>
            ))}
        </Box>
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

    const votesValid = [yes, no, abstain].every(validVotes);
    const suggestion = suggestOutcome(Number(yes) || 0, Number(no) || 0);
    const outcome = chosen ?? suggestion;
    const total = (Number(yes) || 0) + (Number(no) || 0) + (Number(abstain) || 0);
    const exceeds = votesValid && presentCount !== null && total > presentCount;
    const valid = text.trim() !== '' && text.trim().length <= MAX_RESOLUTION_TEXT && votesValid;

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
                        onClick={() => void onSave({ text: text.trim(), votesYes: Number(yes), votesNo: Number(no), votesAbstain: Number(abstain), outcome })}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
