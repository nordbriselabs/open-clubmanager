import { useCallback, useId, useState } from 'react';
import {
    Alert,
    Button,
    Dialog,
    DialogActions,
    DialogContent,
    DialogContentText,
    DialogTitle,
    LinearProgress,
    Stack,
    Table,
    TableBody,
    TableCell,
    TableContainer,
    TableHead,
    TableRow,
} from '@mui/material';
import { useTranslation } from 'react-i18next';
import LoadError from '../../components/common/LoadError';
import {
    fetchQualificationNotes,
    isNotesConflict,
    QualificationNote,
    QualificationType,
    QualificationTypeInput,
    updateQualificationType,
} from '../../api/qualifications';
import { useLoad } from '../../hooks/useLoad';

/**
 * Shows all notes of a type and removes them on request. With changes it
 * decides about the notes of a type that becomes "inspection date only" by
 * them: nothing of changes is saved before the decision. Without changes the
 * type is one already, and closing the dialog keeps its notes.
 */
export default function StoredNotesDialog({ type, changes, onClose, onSaved, onConflict }: {
    type: QualificationType;
    changes?: Partial<QualificationTypeInput>;
    onClose: () => void;
    onSaved: () => void;
    /** The notes or the type were changed meanwhile; nothing was saved. Returns whether the type is still inspection-only. */
    onConflict: () => Promise<boolean>;
}) {
    const { t, i18n } = useTranslation();
    const id = useId();
    const loaded = useLoad(useCallback(() => fetchQualificationNotes(type.id), [type.id]));
    const [saving, setSaving] = useState(false);
    const [problem, setProblem] = useState<'changed' | 'failed' | null>(null);
    // Without changes only the notes of an inspection-only type are removed.
    const [allowedAgain, setAllowedAgain] = useState(false);
    const notes = loaded.status === 'ready' ? loaded.data.notes : [];
    const disabled = saving || loaded.status !== 'ready';

    const save = async (existingNotes?: 'keep' | 'remove') => {
        if (loaded.status !== 'ready') return;
        setSaving(true);
        setProblem(null);
        try {
            await updateQualificationType(type.id, { ...changes, existingNotes, notesVersion: loaded.data.version });
            onSaved();
        } catch (e) {
            if (isNotesConflict(e)) {
                const inspectionOnly = await onConflict();
                setAllowedAgain(!changes && !inspectionOnly);
                setProblem('changed');
                loaded.retry();
            } else {
                setProblem('failed');
            }
            setSaving(false);
        }
    };

    const memberName = ({ member }: QualificationNote) => {
        const name = `${member.firstName} ${member.lastName}`.trim();
        return name ? `${name} (${member.number})` : t('qualifications.notes.unknownMember');
    };

    if (allowedAgain) {
        return (
            <Dialog open onClose={onClose} fullWidth maxWidth="sm" aria-labelledby={`${id}-title`}>
                <DialogTitle id={`${id}-title`}>{t('qualifications.notes.title', { type: type.name })}</DialogTitle>
                <DialogContent>
                    <Alert severity="warning">{t('qualifications.notes.allowedAgain')}</Alert>
                </DialogContent>
                <DialogActions>
                    <Button onClick={onClose}>{t('buttons.close')}</Button>
                </DialogActions>
            </Dialog>
        );
    }

    return (
        <Dialog open onClose={saving ? undefined : onClose} fullWidth maxWidth="md" aria-labelledby={`${id}-title`}>
            <DialogTitle id={`${id}-title`}>{t('qualifications.notes.title', { type: type.name })}</DialogTitle>
            <DialogContent>
                <Stack spacing={2}>
                    {problem && (
                        <Alert severity={problem === 'changed' ? 'warning' : 'error'}>
                            {t(problem === 'changed' ? 'qualifications.notes.changed' : 'qualifications.saveFailed')}
                        </Alert>
                    )}
                    <LoadError loaded={loaded} message={t('qualifications.notes.loadFailed')} />
                    {loaded.status === 'loading' && <LinearProgress />}
                    {loaded.status === 'ready' && notes.length === 0 && (
                        <DialogContentText>{t('qualifications.notes.none')}</DialogContentText>
                    )}
                    {notes.length > 0 && (
                        <>
                            <DialogContentText>
                                {t(changes ? 'qualifications.notes.decide' : 'qualifications.notes.review')}
                            </DialogContentText>
                            <TableContainer sx={{ maxHeight: '40vh' }} tabIndex={0} role="region" aria-labelledby={`${id}-title`}>
                                <Table size="small" stickyHeader>
                                    <TableHead>
                                        <TableRow>
                                            <TableCell>{t('qualifications.columns.member')}</TableCell>
                                            <TableCell>{t('qualifications.notes.date')}</TableCell>
                                            <TableCell>{t('qualifications.columns.note')}</TableCell>
                                        </TableRow>
                                    </TableHead>
                                    <TableBody>
                                        {notes.map((n) => (
                                            <TableRow key={n.qualificationId}>
                                                <TableCell>{memberName(n)}</TableCell>
                                                <TableCell sx={{ whiteSpace: 'nowrap' }}>
                                                    {n.issuedDate ? new Date(`${n.issuedDate}T00:00:00`).toLocaleDateString(i18n.language) : '–'}
                                                </TableCell>
                                                <TableCell sx={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{n.note}</TableCell>
                                            </TableRow>
                                        ))}
                                    </TableBody>
                                </Table>
                            </TableContainer>
                            <Alert severity="info">{t('qualifications.notes.removeHint')}</Alert>
                        </>
                    )}
                </Stack>
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose} disabled={saving}>{t(changes ? 'buttons.abort' : 'buttons.close')}</Button>
                {notes.length > 0 && (
                    <>
                        {changes && (
                            <Button variant="outlined" disabled={disabled} onClick={() => void save('keep')}>
                                {t('qualifications.notes.keep')}
                            </Button>
                        )}
                        <Button variant="outlined" color="error" disabled={disabled} onClick={() => void save('remove')}>
                            {t('qualifications.notes.remove')}
                        </Button>
                    </>
                )}
                {changes && loaded.status === 'ready' && notes.length === 0 && (
                    // Asks again if a note arrives before it is saved.
                    <Button variant="contained" disabled={disabled} onClick={() => void save()}>{t('buttons.save')}</Button>
                )}
            </DialogActions>
        </Dialog>
    );
}
