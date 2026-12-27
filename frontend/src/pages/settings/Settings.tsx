import React, {useEffect, useRef, useState} from 'react';
import {
    Alert,
    Box,
    Button,
    CircularProgress,
    Dialog,
    DialogActions,
    DialogContent,
    DialogContentText,
    DialogTitle,
    Fade,
    FormControl,
    MenuItem,
    Paper,
    Snackbar,
    TextField,
    Typography,
} from '@mui/material';
import {useTranslation} from 'react-i18next';
import {isAxiosError} from 'axios';
import {apppreference, userpreference} from "../../lib/preferences";
import SettingsIcon from "@mui/icons-material/Settings";
import {getDatabaseSettings, saveDatabaseSettings} from "../../api/settings";
import {
    DATABASE_SWITCH_SYNC_UNSAFE,
    isDatabaseEmptyWithJournal,
    isDatabaseFileMissing,
    isDatabaseTooNew,
    onDatabaseFileMissing,
    onDatabaseTooNew,
} from "../../api/api";
import {validatePath} from "../../api/validation";
import {createBackup, restoreBackup, type PreRestoreCopy} from "../../api/backup";
import PageHeader from "../../components/common/PageHeader";
import {useNavigate} from "react-router-dom";
import {SepaCreditorSettings} from "../finance/SepaDirectDebit";
import {DonationSettingsCard} from "../finance/DonationReceipts";
import {useCollaboration} from "../../context/CollaborationContext";
import {PrintSettingsCard} from "./PrintSettings";

const LAST_BACKUP_KEY = 'lastBackupDate';

/** Error codes of the restore endpoint that have their own message. */
const RESTORE_ERROR_CODES = [
    'BACKUP_INVALID', 'BACKUP_TOO_LARGE', 'BACKUP_NOT_SQLITE', 'BACKUP_CORRUPT', 'BACKUP_TOO_NEW',
    'RESTORE_COPY_FAILED', 'RESTORE_JOURNAL_NOT_KEPT', 'RESTORE_FAILED', 'RESTORE_SYNC_BUSY',
    'RESTORE_DATABASE_SWITCHED',
];

/** A sync run did not end in time, so the database was not switched. */
const DATABASE_SWITCH_SYNC_BUSY = 'DATABASE_SWITCH_SYNC_BUSY';

/** The message for a failed save of the database settings. */
function saveErrorKey(error: unknown): string {
    if (isDatabaseTooNew(error)) return "databaseTooNew.switch";
    if (isDatabaseEmptyWithJournal(error)) return "databaseEmptyWithJournal.save";
    const code = isAxiosError(error) ? error.response?.data?.code : undefined;
    if (code === DATABASE_SWITCH_SYNC_BUSY) return "settings.labels.saveSyncBusy";
    if (code === DATABASE_SWITCH_SYNC_UNSAFE) return "settings.labels.saveSyncUnsafe";
    return "settings.labels.saveFails";
}

export function Settings() {
    const {t, i18n} = useTranslation();
    const navigate = useNavigate();

    const raw = apppreference.get('DATABASE_URL');
    const [dbPath, setDbPath] = useState<string>(typeof raw == 'string' ? raw : '');
    // The saved language is applied at app start (i18n/index.ts).
    const [language, setLanguage] = useState<string>(i18n.language);
    const [validationMessage, setValidationMessage] = useState<string>("");
    // stays: the message is long and must not disappear by itself.
    const [snackBarState, setSnackBarState] = useState<{ open: boolean, message: string, stays?: boolean }>({
        open: false,
        message: ""
    });
    const closeSnackBar = () => setSnackBarState((prev) => ({...prev, open: false}));

    // Backup / restore state
    const [backupLoading, setBackupLoading] = useState(false);
    const [restoreLoading, setRestoreLoading] = useState(false);
    const [lastBackupDate, setLastBackupDate] = useState<string | null>(
        localStorage.getItem(LAST_BACKUP_KEY)
    );
    const [pendingRestoreFile, setPendingRestoreFile] = useState<File | null>(null);
    const [confirmOpen, setConfirmOpen] = useState(false);
    // Where the last restore kept the copy of the previous database.
    const [preRestoreCopy, setPreRestoreCopy] = useState<PreRestoreCopy | null>(null);
    const fileInputRef = useRef<HTMLInputElement>(null);
    // While sync is blocked after a restore, a restore deletes no older copy.
    const {status: collabStatus, refresh: refreshCollab} = useCollaboration();

    // The club database is from a newer app version (DATABASE_TOO_NEW).
    const [databaseTooNew, setDatabaseTooNew] = useState(false);
    useEffect(() => onDatabaseTooNew(setDatabaseTooNew), []);

    // There is no database file at the saved path (DATABASE_FILE_MISSING).
    const [databaseFileMissing, setDatabaseFileMissing] = useState(false);
    useEffect(() => onDatabaseFileMissing(setDatabaseFileMissing), []);
    // The server refused to create a database there unasked. The dialog asks
    // for what was refused; the kind stays while the dialog closes.
    const [missingConfirmOpen, setMissingConfirmOpen] = useState(false);
    const [missingConfirmKind, setMissingConfirmKind] = useState<'save' | 'restore'>('save');

    const languageCodes = Object.keys(i18n.services.resourceStore.data);

    useEffect(() => {
        getDatabaseSettings().then(({ databaseUrl }) => {
            setDbPath(databaseUrl);
        });

    }, []);

    const saveSettings = (confirmMissing = false) => {
        userpreference?.set('1', 'language', language); // TODO: use userID as soon as we have auth
        i18n.changeLanguage(language);
        apppreference.set('DATABASE_URL', dbPath);
        saveDatabaseSettings({ mode: 'sqlite-local', databaseUrl: dbPath }, { confirmMissing }).then(() => {
            setSnackBarState({
                open: true,
                message: t("settings.labels.saveSuccess")
            });
        }, (error: unknown) => {
            if (isDatabaseFileMissing(error)) {
                // Nothing was created. Ask before trying again.
                setMissingConfirmKind('save');
                setMissingConfirmOpen(true);
                return;
            }
            setSnackBarState({
                open: true,
                message: t(saveErrorKey(error)),
                stays: isDatabaseEmptyWithJournal(error)
            })
        });

    };

    async function validateDbPath(path: string): Promise<{ valid: boolean, i18nToken?: string }> {
        return await validatePath(path.startsWith('file:') ? path.replace('file:', '').replace(/^\/\//, '') : path);
    }

    const handleBackup = async () => {
        setBackupLoading(true);
        try {
            await createBackup();
            const now = new Date().toISOString();
            localStorage.setItem(LAST_BACKUP_KEY, now);
            setLastBackupDate(now);
            setSnackBarState({ open: true, message: t("settings.backup.backupSuccess") });
        } catch {
            setSnackBarState({ open: true, message: t("settings.backup.backupError") });
        } finally {
            setBackupLoading(false);
        }
    };

    const handleRestoreFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
        const file = e.target.files?.[0];
        if (file) {
            setPendingRestoreFile(file);
            setConfirmOpen(true);
            void refreshCollab();
        }
        // Reset input so the same file can be re-selected after a cancel
        if (fileInputRef.current) {
            fileInputRef.current.value = '';
        }
    };

    const runRestore = async (file: File, confirmMissing: boolean) => {
        setRestoreLoading(true);
        setPreRestoreCopy(null);
        // The chosen file is kept while the user is asked about a missing database.
        let asking = false;
        try {
            const result = await restoreBackup(file, { confirmMissing });
            setPreRestoreCopy(result.preRestoreCopy ?? null);
            setSnackBarState({ open: true, message: t("settings.backup.restoreSuccess") });
            void refreshCollab();
        } catch (e) {
            if (isDatabaseFileMissing(e)) {
                // Nothing was written. Ask before trying again.
                asking = true;
                setMissingConfirmKind('restore');
                setMissingConfirmOpen(true);
                return;
            }
            if (isDatabaseEmptyWithJournal(e)) {
                setSnackBarState({ open: true, message: t("databaseEmptyWithJournal.restore"), stays: true });
                return;
            }
            const code = isAxiosError(e) ? e.response?.data?.code : undefined;
            const message = code && RESTORE_ERROR_CODES.includes(code)
                ? t(`settings.backup.restoreErrors.${code}`)
                : t("settings.backup.restoreError");
            setSnackBarState({ open: true, message });
        } finally {
            setRestoreLoading(false);
            if (!asking) setPendingRestoreFile(null);
        }
    };

    const handleRestoreConfirm = () => {
        if (!pendingRestoreFile) return;
        setConfirmOpen(false);
        if (databaseFileMissing) {
            // The server already told that the file is missing: ask before the
            // backup is uploaded at all. The chosen file stays for the answer.
            setMissingConfirmKind('restore');
            setMissingConfirmOpen(true);
            return;
        }
        void runRestore(pendingRestoreFile, false);
    };

    const cancelMissingConfirm = () => {
        setMissingConfirmOpen(false);
        setPendingRestoreFile(null);
    };

    const handleMissingConfirm = () => {
        setMissingConfirmOpen(false);
        if (missingConfirmKind === 'save') {
            saveSettings(true);
        } else if (pendingRestoreFile) {
            void runRestore(pendingRestoreFile, true);
        }
    };

    const formattedLastBackup = lastBackupDate
        ? new Date(lastBackupDate).toLocaleString()
        : t("settings.backup.never");

    return (
        <Box sx={{p: 4}}>
            <PageHeader
                title={t("settings.title")}
                icon={<SettingsIcon fontSize="small" />}
            />

            {databaseTooNew && (
                <Alert severity="warning" sx={{mb: 2}}>{t("databaseTooNew.settingsHint")}</Alert>
            )}
            {databaseFileMissing && (
                <Alert severity="warning" sx={{mb: 2}}>{t("databaseFileMissing.settingsHint")}</Alert>
            )}

            <Paper sx={{
                p: 3,
            }}>
                <FormControl fullWidth margin="normal">
                    <TextField
                        label={t("settings.labels.dbPath")}
                        variant="outlined"
                        value={dbPath}
                        fullWidth
                        error={dbPath.length === 0}
                        helperText={dbPath.length === 0
                            ? t("settings.validatíon.error.required")
                            : validationMessage}
                        onChange={(e) => {
                            setDbPath(e.target.value);
                            setValidationMessage(""); // Reset message on input change
                        }}
                        onBlur={async () => {
                            const response = await validateDbPath(dbPath);
                            setValidationMessage(
                                response.valid
                                    ? t(`settings.validatíon.${response.i18nToken}`)
                                    : t(`settings.validatíon.${response.i18nToken}`)
                            );
                        }}
                        placeholder="file:/path/to/database.db"
                        margin="normal"/>
                </FormControl>

                <TextField
                    select
                    fullWidth
                    margin="normal"
                    label={t("settings.labels.language")}
                    value={language}
                    onChange={(event) => setLanguage(event.target.value)}
                >
                    {languageCodes.map((code) => (
                        <MenuItem key={code} value={code}>
                            {t(`settings.languages.${code}`, {defaultValue: code})}
                        </MenuItem>
                    ))}
                </TextField>
            </Paper>

            <Button variant="contained" onClick={() => saveSettings()} sx={{mt: 2}}>
                {t("buttons.save")}
            </Button>

            {/* ── Collaboration ────────────────────────────────────────────── */}
            <Typography variant="h6" sx={{mt: 4, mb: 1}}>
                {t("collaboration.title")}
            </Typography>
            <Paper sx={{p: 3, display: 'flex', alignItems: 'center', gap: 2, flexWrap: 'wrap'}}>
                <Typography variant="body2" color="text.secondary" sx={{flex: 1, minWidth: 220}}>
                    {t("collaboration.settings.cardText")}
                </Typography>
                <Button variant="outlined" onClick={() => navigate('/collaboration')}>
                    {t("collaboration.settings.open")}
                </Button>
            </Paper>

            {/* ── Printouts: club name in report PDFs ─────────────────────── */}
            <PrintSettingsCard />

            {/* ── SEPA direct debit (treasurer only) ─────────────────────────── */}
            <SepaCreditorSettings />

            {/* ── Donation receipts (treasurer only) ─────────────────────────── */}
            <DonationSettingsCard />

            {/* ── Backup & Restore ─────────────────────────────────────────── */}
            <Typography variant="h6" sx={{mt: 4, mb: 1}}>
                {t("settings.backup.title")}
            </Typography>

            <Paper sx={{p: 3}}>
                <Typography variant="body2" color="text.secondary" sx={{mb: 2}}>
                    {t("settings.backup.description")}
                </Typography>

                <Typography variant="body2" sx={{mb: 2}}>
                    {t("settings.backup.lastBackup")}: <strong>{formattedLastBackup}</strong>
                </Typography>

                <Button
                    variant="contained"
                    color="primary"
                    onClick={handleBackup}
                    disabled={backupLoading}
                    startIcon={backupLoading ? <CircularProgress size={16} /> : undefined}
                    sx={{mr: 2, mb: 2}}
                >
                    {t("settings.backup.backupButton")}
                </Button>

                <Typography variant="subtitle2" sx={{mt: 2, mb: 1}}>
                    {t("settings.backup.restoreTitle")}
                </Typography>
                <Typography variant="body2" color="text.secondary" sx={{mb: 1}}>
                    {t("settings.backup.restoreDescription")}
                </Typography>

                <input
                    ref={fileInputRef}
                    type="file"
                    accept=".zip"
                    style={{display: 'none'}}
                    onChange={handleRestoreFileChange}
                />
                <Button
                    variant="outlined"
                    color="warning"
                    onClick={() => fileInputRef.current?.click()}
                    disabled={restoreLoading}
                    startIcon={restoreLoading ? <CircularProgress size={16} /> : undefined}
                >
                    {t("settings.backup.selectFile")}
                </Button>

                {preRestoreCopy && (
                    <Alert severity="warning" sx={{mt: 2}} onClose={() => setPreRestoreCopy(null)}>
                        {t("settings.backup.preRestoreCopy.notice")}
                        <Box component="code" sx={{display: 'block', my: 1, wordBreak: 'break-all'}}>
                            {preRestoreCopy.path}
                        </Box>
                        {t("settings.backup.preRestoreCopy.retention", {
                            date: new Date(preRestoreCopy.deleteAfter).toLocaleDateString(i18n.language),
                        })}
                    </Alert>
                )}
            </Paper>

            <Snackbar
                open={snackBarState.open}
                message={snackBarState.message}
                autoHideDuration={snackBarState.stays ? null : 3000}
                slots={{transition: Fade}}
                onClose={(_, reason) => {
                    // A click elsewhere must not take away a message that stays.
                    if (snackBarState.stays && reason === 'clickaway') return;
                    closeSnackBar();
                }}
                action={snackBarState.stays && (
                    <Button color="inherit" size="small" onClick={closeSnackBar}>
                        {t("buttons.close")}
                    </Button>
                )}
            />

            {/* ── Restore confirmation dialog ──────────────────────────────── */}
            <Dialog open={confirmOpen} onClose={() => { setConfirmOpen(false); setPendingRestoreFile(null); }}>
                <DialogTitle>{t("settings.backup.confirmTitle")}</DialogTitle>
                <DialogContent>
                    <DialogContentText>
                        {t("settings.backup.confirmDescription", { filename: pendingRestoreFile?.name ?? '' })}
                    </DialogContentText>
                    {!collabStatus?.syncBlocked && (
                        <DialogContentText sx={{mt: 2}}>
                            {t("settings.backup.confirmOlderCopies")}
                        </DialogContentText>
                    )}
                </DialogContent>
                <DialogActions>
                    <Button onClick={() => { setConfirmOpen(false); setPendingRestoreFile(null); }}>
                        {t("buttons.abort")}
                    </Button>
                    <Button onClick={handleRestoreConfirm} color="error" variant="contained">
                        {t("settings.backup.confirmButton")}
                    </Button>
                </DialogActions>
            </Dialog>

            {/* ── No database file at the saved path: ask before creating one ── */}
            <Dialog
                open={missingConfirmOpen}
                onClose={cancelMissingConfirm}
                aria-labelledby="database-file-missing-confirm-title"
            >
                <DialogTitle id="database-file-missing-confirm-title">
                    {t("databaseFileMissing.confirm.title")}
                </DialogTitle>
                <DialogContent>
                    <DialogContentText>
                        {t("databaseFileMissing.confirm.safe")}
                    </DialogContentText>
                    <DialogContentText sx={{mt: 2}}>
                        {missingConfirmKind === 'save'
                            ? t("databaseFileMissing.confirm.saveRisk")
                            : t("databaseFileMissing.confirm.restoreRisk")}
                    </DialogContentText>
                </DialogContent>
                <DialogActions>
                    <Button onClick={cancelMissingConfirm} variant="contained" autoFocus>
                        {t("buttons.abort")}
                    </Button>
                    <Button onClick={handleMissingConfirm} color="error">
                        {missingConfirmKind === 'save'
                            ? t("databaseFileMissing.confirm.saveButton")
                            : t("databaseFileMissing.confirm.restoreButton")}
                    </Button>
                </DialogActions>
            </Dialog>
        </Box>
    )
}
