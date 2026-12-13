import { Box, Typography } from "@mui/material";
import { keyframes, useTheme } from "@mui/material/styles";
import { nbl } from "../../theme/createAppTheme";

const drawRing = keyframes`
    from { stroke-dashoffset: 100; }
    to { stroke-dashoffset: 0; }
`;
const popDot = keyframes`
    0% { transform: scale(0); opacity: 0; }
    70% { transform: scale(1.35); opacity: 1; }
    100% { transform: scale(1); opacity: 1; }
`;

type BrandMarkProps = {
    /** Hide the wordmark and show only the mark. */
    compact?: boolean;
    /** Render on a Tiefsee surface (negative colours). */
    inverted?: boolean;
    size?: number;
    /** Draw the circle and pop the dot in on mount. */
    animated?: boolean;
};

/**
 * Logo of open-clubmanager from github.com/nordbriselabs/corporate-identity
 * (brands/open-clubmanager, copies in assets/logo/): the mark "Offener Kreis",
 * the club as a circle with a gap through which a new member (the dot) joins,
 * and the wordmark "open-" in JetBrains Mono Medium in the accent colour plus
 * "clubmanager" in Space Grotesk SemiBold, always lower case.
 */
export default function BrandMark({ compact = false, inverted = false, size = 32, animated = false }: BrandMarkProps) {
    const theme = useTheme();
    const onDark = inverted || theme.palette.mode === "dark";
    const ink = onDark ? nbl.schaum : nbl.tiefsee;
    const accent = onDark ? nbl.gischt : nbl.brise;

    return (
        <Box
            sx={{ display: "flex", alignItems: "center", gap: size * 0.025, minWidth: 0 }}
            role="img"
            aria-label="Open ClubManager"
        >
            <Box
                component="svg"
                viewBox="0 0 120 120"
                aria-hidden
                sx={{ width: size, height: size, flexShrink: 0, display: "block", overflow: "visible" }}
            >
                <path
                    d="M60 22 A38 38 0 1 0 98 60"
                    pathLength={100}
                    fill="none"
                    stroke={ink}
                    strokeWidth={13}
                    strokeLinecap="round"
                    strokeDasharray={100}
                    style={animated ? { animation: `${drawRing} 1.1s cubic-bezier(0.22, 1, 0.36, 1) 0.3s both` } : undefined}
                />
                <circle
                    cx={87}
                    cy={33}
                    r={10}
                    fill={accent}
                    style={animated ? { transformBox: "fill-box", transformOrigin: "center", animation: `${popDot} 0.5s ease-out 1.2s both` } : undefined}
                />
            </Box>
            {!compact && (
                <Typography
                    component="span"
                    noWrap
                    aria-hidden
                    sx={{
                        fontFamily: theme.typography.h1.fontFamily,
                        fontWeight: 600,
                        fontSize: size * 0.56,
                        letterSpacing: "-0.01em",
                        color: ink,
                        lineHeight: 1.25,
                    }}
                >
                    <Box component="span" sx={{ fontFamily: theme.custom.fontMono, fontWeight: 500, color: accent, letterSpacing: 0 }}>
                        open-
                    </Box>
                    clubmanager
                </Typography>
            )}
        </Box>
    );
}
