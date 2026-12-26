import { useEffect, useState } from "react";
import { Alert, Avatar, Box, Button, Paper, Snackbar, TextField, Typography } from "@mui/material";
import AccountCircleIcon from "@mui/icons-material/AccountCircle";
import LockIcon from "@mui/icons-material/Lock";
import { isAxiosError } from "axios";
import { useNavigate } from "react-router-dom";
import { useAuth } from "../../context/AuthContext";
import { getProfile, login } from "../../api/authentication";
import { setAccessToken as setApiAccessToken } from "../../api/api";
import { changePassword } from "../../api/users";
import PageHeader from "../../components/common/PageHeader";
import { useTranslation } from "react-i18next";

/** The server's password policy (server/internal/handlers/password_policy.go). */
const MIN_PASSWORD_LENGTH = 8;

/** Picks the message for a failed password change from the server's answer. */
function changePasswordErrorKey(err: unknown): string {
    if (!isAxiosError(err)) return "profile.changePassword.error";
    const code = (err.response?.data as { code?: string } | undefined)?.code;
    if (err.response?.status === 429) return "profile.changePassword.tooManyAttempts";
    if (code === "WRONG_PASSWORD") return "profile.changePassword.wrongCurrent";
    if (code === "PASSWORD_TOO_SHORT") return "profile.changePassword.tooShort";
    if (code === "KEYS_PASSWORD_MISMATCH") return "profile.changePassword.keysPasswordMismatch";
    return "profile.changePassword.error";
}

export default function Profile() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { accessToken, appRole, setAccessToken, logout } = useAuth();
    const [email, setEmail] = useState("");

    const [currentPassword, setCurrentPassword] = useState("");
    const [newPassword, setNewPassword] = useState("");
    const [confirmPassword, setConfirmPassword] = useState("");
    const [pwLoading, setPwLoading] = useState(false);
    // Stays on the page, unlike the snackbar: the person has to do something.
    const [earlierKeysFailed, setEarlierKeysFailed] = useState(false);
    const [snack, setSnack] = useState<{ open: boolean; message: string; severity: "success" | "error" }>({
        open: false,
        message: "",
        severity: "success",
    });

    useEffect(() => {
        if (accessToken) {
            getProfile(accessToken).then(data => setEmail(data.email));
        }
    }, [accessToken]);

    if (!accessToken) {
        return (
            <Box sx={{ p: 4 }}>
                <Typography color="text.secondary">{t("login.title")}</Typography>
            </Box>
        );
    }

    const initials = email ? email.charAt(0).toUpperCase() : "?";

    const showError = (message: string) => setSnack({ open: true, message, severity: "error" });

    const handleChangePassword = async () => {
        // Count characters like the server's password policy does.
        if ([...newPassword].length < MIN_PASSWORD_LENGTH) {
            showError(t("profile.changePassword.tooShort"));
            return;
        }
        if (newPassword !== confirmPassword) {
            showError(t("profile.changePassword.mismatch"));
            return;
        }
        setPwLoading(true);
        setEarlierKeysFailed(false);
        let keysFailed = false;
        try {
            keysFailed = (await changePassword(newPassword, currentPassword)).earlierKeysFailed === true;
            setEarlierKeysFailed(keysFailed);
        } catch (err) {
            showError(t(changePasswordErrorKey(err)));
            setPwLoading(false);
            return;
        }
        setCurrentPassword("");
        setNewPassword("");
        setConfirmPassword("");
        try {
            // The server revokes all tokens issued before the change,
            // including this session's; sign in again with the new password.
            const { accessToken: token } = await login(email, newPassword);
            setApiAccessToken(token);
            setAccessToken(token);
            setSnack({ open: true, message: t("profile.changePassword.success"), severity: "success" });
        } catch {
            // The password is changed, but this session has ended.
            logout();
            // The login page shows setupWarning as a notice above the form.
            const notices = [t("profile.changePassword.signInAgain")];
            if (keysFailed) notices.push(t("profile.changePassword.earlierKeysFailed"));
            navigate("/login", { replace: true, state: { email, setupWarning: notices.join(" ") } });
        } finally {
            setPwLoading(false);
        }
    };

    return (
        <Box sx={{ p: 4 }}>
            <PageHeader
                title={t("menu.profile")}
                icon={<AccountCircleIcon fontSize="small" />}
            />

            <Paper sx={{ p: 4, maxWidth: 480, mb: 3 }}>
                <Box sx={{ display: "flex", alignItems: "center", gap: 3 }}>
                    <Avatar
                        sx={{
                            width: 72,
                            height: 72,
                            bgcolor: "primary.main",
                            fontSize: "2rem",
                            fontWeight: 700,
                        }}
                    >
                        {initials}
                    </Avatar>
                    <Box>
                        <Typography variant="h6" fontWeight={700}>
                            {email}
                        </Typography>
                        <Typography variant="body2" color="text.secondary">
                            {appRole ? t(`users.roles.${appRole}`) : t("profile.role")}
                        </Typography>
                    </Box>
                </Box>
            </Paper>

            <Paper sx={{ p: 4, maxWidth: 480 }}>
                <Box sx={{ display: "flex", alignItems: "center", gap: 1, mb: 3 }}>
                    <LockIcon color="action" fontSize="small" />
                    <Typography variant="h6" fontWeight={700}>
                        {t("profile.changePassword.title")}
                    </Typography>
                </Box>
                <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                    {t("profile.changePassword.hint")}
                </Typography>
                <Box sx={{ display: "flex", flexDirection: "column", gap: 2 }}>
                    <TextField
                        label={t("profile.changePassword.currentPassword")}
                        type="password"
                        autoComplete="current-password"
                        value={currentPassword}
                        onChange={(e) => setCurrentPassword(e.target.value)}
                        fullWidth
                        size="small"
                        required
                    />
                    <TextField
                        label={t("profile.changePassword.newPassword")}
                        type="password"
                        autoComplete="new-password"
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                        fullWidth
                        size="small"
                        required
                    />
                    <TextField
                        label={t("profile.changePassword.confirmPassword")}
                        type="password"
                        autoComplete="new-password"
                        value={confirmPassword}
                        onChange={(e) => setConfirmPassword(e.target.value)}
                        fullWidth
                        size="small"
                        required
                    />
                    <Button
                        variant="contained"
                        onClick={handleChangePassword}
                        disabled={pwLoading || !currentPassword || !newPassword || !confirmPassword}
                        sx={{ alignSelf: "flex-start" }}
                    >
                        {pwLoading ? t("profile.changePassword.saving") : t("profile.changePassword.save")}
                    </Button>
                    {earlierKeysFailed && (
                        <Alert severity="warning" onClose={() => setEarlierKeysFailed(false)}>
                            {t("profile.changePassword.earlierKeysFailed")}
                        </Alert>
                    )}
                </Box>
            </Paper>

            <Snackbar
                open={snack.open}
                autoHideDuration={4000}
                onClose={() => setSnack((s) => ({ ...s, open: false }))}
            >
                <Alert severity={snack.severity} onClose={() => setSnack((s) => ({ ...s, open: false }))}>
                    {snack.message}
                </Alert>
            </Snackbar>
        </Box>
    );
}
