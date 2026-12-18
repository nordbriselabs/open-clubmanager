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
import {isDatabaseTooNew, onDatabaseTooNew} from "../../api/api";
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
    'RESTORE_COPY_FAILED', 'RESTORE_FAILED', 'RESTORE_SYNC_BUSY', 'RESTORE_DATABASE_SWITCHED',
];

/** A sync run did not end in time, so the database was not switched. */
const DATABASE_SWITCH_SYNC_BUSY = 'DATABASE_SWITCH_SYNC_BUSY';

/** The message for a failed save of the database settings. */
function saveErrorKey(error: unknown): string {
    if (isDatabaseTooNew(error)) return "databaseTooNew.switch";
    if (isAxiosError(error) && error.response?.data?.code === DATABASE_SWITCH_SYNC_BUSY) {
        return "settings.labels.saveSyncBusy";
    }
    return "settings.labels.saveFails";
}

export function Settings() {
    const {t, i18n} = useTranslation();
    const navigate = useNavigate();

    const raw = apppreference.get('DATABASE_URL');
    const [dbPath, setDbPath] = useState<string>(typeof raw == 'string' ? raw : '');
    const [language, setLanguage] = useState<string>('en');
    const [validationMessage, setValidationMessage] = useState<string>("");
    const [snackBarState, setSnackBarState] = useState<{ open: boolean, message: string }>({
        open: false,
        message: ""
    });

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

    const languageCodes = Object.keys(i18n.services.resourceStore.data);

    useEffect(() => {
        const raw = userpreference?.get('1', 'language');
        const savedLanguage = typeof raw === 'string' ? raw : 'de';

        setLanguage(savedLanguage);
        i18n.changeLanguage(savedLanguage);
    }, [i18n]);

    useEffect(() => {
        getDatabaseSettings().then(({ databaseUrl }) => {
            setDbPath(databaseUrl);
        });

    }, []);

    const saveSettings = () => {
        userpreference?.set('1', 'language', language); // TODO: use userID as soon as we have auth
        i18n.changeLanguage(language);
        apppreference.set('DATABASE_URL', dbPath);
        saveDatabaseSettings({ mode: 'sqlite-local', databaseUrl: dbPath }).then(() => {
            setSnackBarState({
                open: true,
                message: t("settings.labels.saveSuccess")
            });
        }, (error: unknown) => {
            setSnackBarState({
                open: true,
                message: t(saveErrorKey(error))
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

    const handleRestoreConfirm = async () => {
        if (!pendingRestoreFile) return;
        setConfirmOpen(false);
        setRestoreLoading(true);
        setPreRestoreCopy(null);
        try {
            const result = await restoreBackup(pendingRestoreFile);
            setPreRestoreCopy(result.preRestoreCopy ?? null);
            setSnackBarState({ open: true, message: t("settings.backup.restoreSuccess") });
            void refreshCollab();
        } catch (e) {
            const code = isAxiosError(e) ? e.response?.data?.code : undefined;
            const message = code && RESTORE_ERROR_CODES.includes(code)
                ? t(`settings.backup.restoreErrors.${code}`)
                : t("settings.backup.restoreError");
            setSnackBarState({ open: true, message });
        } finally {
            setRestoreLoading(false);
            setPendingRestoreFile(null);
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

            <Button variant="contained" onClick={saveSettings} sx={{mt: 2}}>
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
                autoHideDuration={3000}
                slots={{transition: Fade}}
                onClose={() => setSnackBarState((prev) => ({...prev, open: false}))}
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
        </Box>
    )
}
