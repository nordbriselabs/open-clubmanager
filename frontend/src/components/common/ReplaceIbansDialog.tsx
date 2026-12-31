import {Button, Dialog, DialogActions, DialogContent, DialogContentText, DialogTitle} from "@mui/material";
import {useId} from "react";
import {useTranslation} from "react-i18next";
import {MemberSummary} from "../../api/types";

type Props = {
    /** The members whose different IBAN would be replaced (replacedIbanMembers). */
    members: MemberSummary[];
    onCancel: () => void;
    onConfirm: () => void;
};

/** Asks before shared bank details replace a different IBAN of household members. */
export function ReplaceIbansDialog({members, onCancel, onConfirm}: Props) {
    const {t} = useTranslation();
    const id = useId();
    return (
        <Dialog open onClose={onCancel} maxWidth="sm" fullWidth slotProps={{paper: {role: "alertdialog"}}}
                aria-labelledby={`${id}-title`} aria-describedby={`${id}-text`}>
            <DialogTitle id={`${id}-title`}>{t("households.replaceIbans.title")}</DialogTitle>
            <DialogContent id={`${id}-text`}>
                <DialogContentText>{t("households.replaceIbans.intro")}</DialogContentText>
                <ul>
                    {members.map((m) => (
                        <li key={m.id}>{m.firstName} {m.lastName} ({m.number})</li>
                    ))}
                </ul>
                <DialogContentText>{t("households.replaceIbans.consequence")}</DialogContentText>
            </DialogContent>
            <DialogActions>
                <Button onClick={onCancel} autoFocus>{t("buttons.abort")}</Button>
                <Button variant="contained" onClick={onConfirm}>{t("households.replaceIbans.confirm")}</Button>
            </DialogActions>
        </Dialog>
    );
}
