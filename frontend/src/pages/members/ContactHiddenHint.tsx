import {Alert} from "@mui/material";
import {useTranslation} from "react-i18next";
import {useCollaboration} from "../../context/CollaborationContext";

/**
 * While the device keys are locked, nobody knows whether the device may read
 * contact data, so the server leaves it out. Says that it is not deleted.
 */
export function ContactHiddenHint() {
    const {t} = useTranslation();
    const {status} = useCollaboration();
    // A removed device does not get it back by unlocking the keys.
    if (!status?.locked || status.mode === "revoked") return null;
    return <Alert severity="info" sx={{mb: 2}}>{t("members.contactHidden")}</Alert>;
}
