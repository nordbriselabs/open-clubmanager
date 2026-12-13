import { Box, Typography } from "@mui/material";
import { useTheme } from "@mui/material/styles";
import { useTranslation } from "react-i18next";
import { nbl } from "../../theme/createAppTheme";

type Props = {
    /** On a Tiefsee surface: use the negative mark (Schaum + Gischt). */
    inverted?: boolean;
};

/**
 * "A project by nordbriselabs" with the nordbriselabs mark ("Prompt-Welle" › ~)
 * and wordmark, as specified in github.com/nordbriselabs/corporate-identity:
 * "nordbrise" in Space Grotesk SemiBold, "labs" in JetBrains Mono Medium in the
 * accent colour, always lower case.
 */
export default function NordbriseByline({ inverted = false }: Props) {
    const { t } = useTranslation();
    const theme = useTheme();
    const onDark = inverted || theme.palette.mode === "dark";
    const ink = onDark ? nbl.schaum : nbl.tiefsee;
    const accent = onDark ? nbl.gischt : nbl.brise;
    const muted = onDark ? nbl.textMutedDark : nbl.textMuted;

    return (
        <Box sx={{ display: "flex", alignItems: "center", gap: 1, color: muted, fontSize: "0.8125rem" }}>
            <Typography component="span" sx={{ fontSize: "inherit", color: "inherit" }}>
                {t("auth.brand.byline")}
            </Typography>
            <Box component="span" sx={{ display: "inline-flex", alignItems: "center", gap: 0.6 }} aria-label="nordbriselabs" role="img">
                <Box component="svg" viewBox="0 0 120 120" aria-hidden sx={{ width: 18, height: 18, display: "block", overflow: "visible" }}>
                    <path d="M24 28 L54 56 L24 84" fill="none" stroke={ink} strokeWidth={13} strokeLinecap="round" strokeLinejoin="round" />
                    <path d="M60 88 C68 76 78 76 86 86 C94 96 104 96 110 84" fill="none" stroke={accent} strokeWidth={13} strokeLinecap="round" />
                </Box>
                <Box component="span" aria-hidden sx={{ fontFamily: theme.typography.h1.fontFamily, fontWeight: 600, color: ink, letterSpacing: "-0.01em" }}>
                    nordbrise
                    <Box component="span" sx={{ fontFamily: theme.custom.fontMono, fontWeight: 500, color: accent }}>labs</Box>
                </Box>
            </Box>
        </Box>
    );
}
