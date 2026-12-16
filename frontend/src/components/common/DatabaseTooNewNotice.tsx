import { Button, Dialog, DialogActions, DialogContent, DialogContentText, DialogTitle } from "@mui/material";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router-dom";
import { onDatabaseTooNew } from "../../api/api";

const SETTINGS_PATH = "/settings";

/**
 * Asks the user to update the app once the server reports that the club
 * database was migrated by a newer version (DATABASE_TOO_NEW). The server
 * leaves that database untouched, so the other pages do not work until the
 * update. The settings stay reachable: there the user can choose another
 * database or restore a backup, which clears the state.
 */
export default function DatabaseTooNewNotice() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { pathname } = useLocation();
    const [tooNew, setTooNew] = useState(false);

    useEffect(() => onDatabaseTooNew(setTooNew), []);

    const open = tooNew && pathname !== SETTINGS_PATH;

    return (
        <Dialog open={open} aria-labelledby="database-too-new-title" aria-describedby="database-too-new-text">
            <DialogTitle id="database-too-new-title">{t("databaseTooNew.title")}</DialogTitle>
            <DialogContent>
                <DialogContentText id="database-too-new-text">{t("databaseTooNew.message")}</DialogContentText>
            </DialogContent>
            <DialogActions>
                <Button variant="contained" onClick={() => navigate(SETTINGS_PATH)}>
                    {t("databaseTooNew.openSettings")}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
