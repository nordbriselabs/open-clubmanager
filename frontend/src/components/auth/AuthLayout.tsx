import { Box, Typography } from "@mui/material";
import { alpha, useTheme } from "@mui/material/styles";
import CheckRoundedIcon from "@mui/icons-material/CheckRounded";
import { ReactNode, useRef } from "react";
import { useTranslation } from "react-i18next";
import BrandMark from "../common/BrandMark";
import ThemeToggle from "../header/ThemeToggle";
import { nbl } from "../../theme/createAppTheme";
import NordbriseByline from "../common/NordbriseByline";
import { blow, fadeIn, reveal, slideInLeft } from "./authAnimations";

type AuthLayoutProps = {
    title: string;
    subtitle?: ReactNode;
    /** Optional element above the title, e.g. a step indicator. */
    eyebrow?: ReactNode;
    children: ReactNode;
    /** Width of the form column content. Setup needs a little more room. */
    formWidth?: number;
};

/**
 * Split-screen frame for login, password reset and first-time setup:
 * a brand panel that says what the app is for, and a calm form column.
 * The panel follows the nordbriselabs corporate identity: a flat Tiefsee surface
 * with wind lines, a terminal-style eyebrow and the "a project by nordbriselabs"
 * byline. Pure SVG and CSS, so no image has to be shipped. Below the md breakpoint the panel is dropped and the form stands alone.
 */
/** Wind lines from the nordbriselabs homepage hero. */
const WIND = [
    "M-40 110 C240 70 500 160 780 100 S1240 50 1480 120",
    "M-40 210 C200 150 420 270 700 210 S1180 140 1480 220",
    "M-40 330 C260 280 520 390 820 320 S1260 270 1480 340",
    "M-40 520 C220 470 480 580 760 520 S1220 450 1480 530",
    "M-40 620 C300 580 560 680 880 610 S1300 560 1480 640",
];

export default function AuthLayout({ title, subtitle, eyebrow, children, formWidth = 400 }: AuthLayoutProps) {
    const { t } = useTranslation();
    const theme = useTheme();
    const points = t("auth.brand.points", { returnObjects: true }) as string[];
    const asideRef = useRef<HTMLElement>(null);

    // Cursor parallax for the wind lines: write CSS variables directly, no React re-renders on mousemove.
    const handlePointerMove = (e: React.PointerEvent<HTMLElement>) => {
        const el = asideRef.current;
        if (!el) return;
        const rect = el.getBoundingClientRect();
        const x = e.clientX - rect.left;
        const y = e.clientY - rect.top;
        el.style.setProperty("--mx", `${x}px`);
        el.style.setProperty("--my", `${y}px`);
        el.style.setProperty("--px", `${(x / rect.width - 0.5) * 2}`);
        el.style.setProperty("--py", `${(y / rect.height - 0.5) * 2}`);
    };

    return (
        <Box
            sx={{
                minHeight: "100vh",
                display: "grid",
                gridTemplateColumns: { xs: "1fr", md: "minmax(380px, 5fr) 6fr" },
                bgcolor: "background.default",
            }}
        >
            <Box
                component="aside"
                ref={asideRef}
                onPointerMove={handlePointerMove}
                sx={{
                    "--mx": "50%",
                    "--my": "50%",
                    "--px": "0",
                    "--py": "0",
                    display: { xs: "none", md: "flex" },
                    position: "relative",
                    flexDirection: "column",
                    justifyContent: "space-between",
                    p: { md: 5, lg: 6 },
                    color: nbl.schaum,
                    overflow: "hidden",
                    isolation: "isolate",
                    backgroundColor: nbl.tiefsee,
                    animation: `${fadeIn} 0.9s ease both`,
                }}
            >
                {/* Wind lines (nordbriselabs style): flat strokes, a dash drifts along each */}
                <Box
                    aria-hidden
                    component="svg"
                    viewBox="0 0 1440 800"
                    preserveAspectRatio="none"
                    sx={{
                        position: "absolute", inset: 0, width: "100%", height: "100%", zIndex: -1, pointerEvents: "none",
                        transform: "translate3d(calc(var(--px) * 10px), calc(var(--py) * 8px), 0)",
                        transition: "transform 0.6s cubic-bezier(0.22, 1, 0.36, 1)",
                        "& path": { fill: "none", strokeLinecap: "round", strokeWidth: 2, vectorEffect: "non-scaling-stroke" },
                        "& .base": { stroke: alpha(nbl.gischt, 0.1) },
                        "& .gust": { strokeDasharray: "180 1400", animation: `${blow} 11s linear infinite` },
                        "& .gust:nth-of-type(2n)": { stroke: nbl.brise, animationDuration: "14s", animationDelay: "-4s" },
                        "& .gust:nth-of-type(2n+1)": { stroke: nbl.gischt, opacity: 0.7 },
                        "& .gust:nth-of-type(3)": { animationDelay: "-7s", animationDuration: "13s" },
                    }}
                >
                    {WIND.map((d) => <path key={`b${d}`} className="base" d={d} />)}
                    {WIND.map((d) => <path key={`g${d}`} className="gust" d={d} />)}
                </Box>

                <Box sx={{ animation: reveal(0.15, slideInLeft), width: "fit-content" }}>
                    <BrandMark inverted animated size={36} />
                </Box>

                <Box
                    sx={{
                        maxWidth: 440,
                        transform: "translate3d(calc(var(--px) * -8px), calc(var(--py) * -6px), 0)",
                        transition: "transform 0.5s cubic-bezier(0.22, 1, 0.36, 1)",
                    }}
                >
                    <Typography
                        component="p"
                        sx={{ fontFamily: theme.custom.fontMono, fontSize: "0.9rem", color: nbl.gischt, mb: 2.5, animation: reveal(0.25, fadeIn) }}
                        aria-hidden
                    >
                        › ~/open-clubmanager
                    </Typography>
                    <Typography
                        component="p"
                        sx={{
                            fontFamily: theme.typography.h1.fontFamily,
                            fontWeight: 500,
                            fontSize: { md: "2.5rem", lg: "3rem" },
                            lineHeight: 1.05,
                            letterSpacing: "-0.04em",
                            mb: 3,
                            animation: reveal(0.3, undefined, 1),
                        }}
                    >
                        {t("auth.brand.tagline")}
                    </Typography>
                    {Array.isArray(points) && (
                        <Box component="ul" sx={{ listStyle: "none", p: 0, m: 0, display: "grid", gap: 1.25 }}>
                            {points.map((point, i) => (
                                <Box
                                    component="li"
                                    key={point}
                                    sx={{ display: "flex", gap: 1.25, alignItems: "flex-start", animation: reveal(0.55 + i * 0.14, slideInLeft) }}
                                >
                                    <CheckRoundedIcon aria-hidden sx={{ fontSize: 20, mt: "2px", flexShrink: 0, color: nbl.gischt }} />
                                    <Typography sx={{ color: alpha(nbl.schaum, 0.88), fontSize: "0.975rem" }}>{point}</Typography>
                                </Box>
                            ))}
                        </Box>
                    )}
                </Box>
                <Box sx={{ animation: reveal(1.1, fadeIn, 1) }}>
                    <NordbriseByline inverted />
                </Box>
            </Box>

            <Box
                component="main"
                sx={{
                    display: "flex",
                    flexDirection: "column",
                    minHeight: "100vh",
                    px: { xs: 2.5, sm: 4 },
                    py: { xs: 2.5, sm: 3 },
                }}
            >
                <Box sx={{ display: "flex", alignItems: "center", justifyContent: { xs: "space-between", md: "flex-end" }, animation: reveal(0.2, fadeIn, 0.8) }}>
                    <Box sx={{ display: { xs: "block", md: "none" } }}>
                        <BrandMark size={30} />
                    </Box>
                    <ThemeToggle />
                </Box>

                <Box sx={{ flexGrow: 1, display: "flex", alignItems: "center", justifyContent: "center", py: { xs: 4, md: 6 } }}>
                    <Box sx={{ width: "100%", maxWidth: formWidth }}>
                        {eyebrow && <Box sx={{ mb: 2.5, animation: reveal(0.2) }}>{eyebrow}</Box>}
                        <Typography variant="h4" component="h1" sx={{ mb: subtitle ? 1 : 3.5, animation: reveal(0.25) }}>
                            {title}
                        </Typography>
                        {subtitle && (
                            <Typography color="text.secondary" sx={{ mb: 3.5, maxWidth: "60ch", animation: reveal(0.35) }}>
                                {subtitle}
                            </Typography>
                        )}
                        {children}
                    </Box>
                </Box>
            </Box>
        </Box>
    );
}
