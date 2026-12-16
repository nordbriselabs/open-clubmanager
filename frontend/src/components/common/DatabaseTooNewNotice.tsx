import { Dialog, DialogContent, DialogContentText, DialogTitle } from "@mui/material";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { onDatabaseTooNew } from "../../api/api";

/**
 * Asks the user to update the app once the server reports that the club
 * database was migrated by a newer version (DATABASE_TOO_NEW). The server
 * leaves that database untouched, so nothing in the app works until the
 * update; the notice therefore stays open.
 */
export default function DatabaseTooNewNotice() {
    const { t } = useTranslation();
    const [open, setOpen] = useState(false);

    useEffect(() => onDatabaseTooNew(() => setOpen(true)), []);

    return (
        <Dialog open={open} aria-labelledby="database-too-new-title" aria-describedby="database-too-new-text">
            <DialogTitle id="database-too-new-title">{t("databaseTooNew.title")}</DialogTitle>
            <DialogContent>
                <DialogContentText id="database-too-new-text">{t("databaseTooNew.message")}</DialogContentText>
            </DialogContent>
        </Dialog>
    );
}
