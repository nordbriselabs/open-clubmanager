import { Button, Dialog, DialogActions, DialogContent, DialogContentText, DialogTitle } from "@mui/material";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router-dom";
import { onDatabaseFileMissing } from "../../api/api";

const SETTINGS_PATH = "/settings";

/**
 * Tells the user that the server found no database file at the saved path
 * (DATABASE_FILE_MISSING), which mostly means that its drive is not
 * connected. The safe way comes first: connect the drive and restart the app.
 * The server creates nothing by itself. The settings stay reachable; saving
 * the path or restoring a backup there asks before it creates a database.
 */
export default function DatabaseFileMissingNotice() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { pathname } = useLocation();
    const [missing, setMissing] = useState(false);

    useEffect(() => onDatabaseFileMissing(setMissing), []);

    const open = missing && pathname !== SETTINGS_PATH;

    return (
        <Dialog open={open} aria-labelledby="database-file-missing-title" aria-describedby="database-file-missing-text">
            <DialogTitle id="database-file-missing-title">{t("databaseFileMissing.title")}</DialogTitle>
            <DialogContent>
                <DialogContentText id="database-file-missing-text">{t("databaseFileMissing.message")}</DialogContentText>
                <DialogContentText sx={{ mt: 2 }}>{t("databaseFileMissing.otherwise")}</DialogContentText>
            </DialogContent>
            <DialogActions>
                <Button variant="contained" onClick={() => navigate(SETTINGS_PATH)}>
                    {t("databaseFileMissing.openSettings")}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
