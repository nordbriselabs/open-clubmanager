import { alpha, createTheme, ThemeOptions } from '@mui/material/styles';

/**
 * Design tokens for Open ClubManager, taken from the nordbriselabs corporate
 * identity (github.com/nordbriselabs/corporate-identity, `--nbl-*` tokens).
 *
 * Tiefsee is the main colour (text, dark surfaces, primary buttons), Brise is
 * the accent on light ground and Gischt the accent on dark ground. Surfaces are
 * flat and separated by hairline borders, no gradients; radii follow hierarchy
 * (surfaces > controls).
 */
export const nbl = {
    tiefsee: '#0E2A47',
    brise: '#138A86',
    gischt: '#5FD3C9',
    schaum: '#E8F4F3',
    nebel: '#F3F6F8',
    textMuted: '#4A5D6B',
    textMutedDark: '#9FB6C8',
} as const;

export const tokens = {
    light: {
        primary: nbl.tiefsee,
        primaryLight: '#1C4066',
        primaryDark: '#071A2E',
        accent: nbl.brise,
        canvas: nbl.nebel,
        surface: '#FFFFFF',
        sunken: '#EAF0F3',
        ink: nbl.tiefsee,
        inkMuted: nbl.textMuted,
        line: '#E2E9EE',
        tint: nbl.schaum,
    },
    dark: {
        primary: nbl.gischt,
        primaryLight: '#8BE2DA',
        primaryDark: '#2FB5AC',
        accent: nbl.gischt,
        canvas: '#071A2E',
        surface: '#0B2239',
        sunken: '#061627',
        ink: nbl.schaum,
        inkMuted: nbl.textMutedDark,
        line: '#1A3450',
        tint: '#0F3044',
    },
} as const;

export const fontDisplay = '"Space Grotesk Variable", "Space Grotesk", system-ui, sans-serif';
export const fontBody = '"Space Grotesk Variable", "Space Grotesk", system-ui, -apple-system, "Segoe UI", sans-serif';
export const fontMono = '"JetBrains Mono Variable", "JetBrains Mono", ui-monospace, monospace';

export function createAppTheme(mode: 'light' | 'dark') {
    const c = tokens[mode];
    const isDark = mode === 'dark';

    const options: ThemeOptions = {
        palette: {
            mode,
            primary: {
                main: c.primary,
                light: c.primaryLight,
                dark: c.primaryDark,
                contrastText: isDark ? nbl.tiefsee : '#FFFFFF',
            },
            secondary: {
                main: c.accent,
                contrastText: isDark ? nbl.tiefsee : '#FFFFFF',
            },
            info: { main: isDark ? '#7FB8E6' : '#24639B' },
            success: { main: isDark ? '#6FCF97' : '#2E7D57' },
            warning: { main: isDark ? '#E3A72F' : '#B7791F' },
            error: { main: isDark ? '#F08A7E' : '#C0392B' },
            background: {
                default: c.canvas,
                paper: c.surface,
            },
            text: {
                primary: c.ink,
                secondary: c.inkMuted,
            },
            divider: c.line,
            action: {
                hover: alpha(c.primary, isDark ? 0.1 : 0.06),
                selected: alpha(c.primary, isDark ? 0.18 : 0.1),
            },
        },
        typography: {
            fontFamily: fontBody,
            h1: { fontFamily: fontDisplay, fontWeight: 600, letterSpacing: '-0.025em' },
            h2: { fontFamily: fontDisplay, fontWeight: 600, letterSpacing: '-0.02em' },
            h3: { fontFamily: fontDisplay, fontWeight: 600, letterSpacing: '-0.02em' },
            h4: { fontFamily: fontDisplay, fontWeight: 600, letterSpacing: '-0.015em', fontSize: '1.875rem' },
            h5: { fontFamily: fontDisplay, fontWeight: 600, letterSpacing: '-0.01em' },
            h6: { fontFamily: fontDisplay, fontWeight: 600, letterSpacing: '-0.005em', fontSize: '1.0625rem' },
            subtitle1: { fontWeight: 600 },
            subtitle2: { fontWeight: 600 },
            body1: { lineHeight: 1.55 },
            body2: { lineHeight: 1.5 },
            button: { fontWeight: 600, textTransform: 'none', letterSpacing: 0 },
            overline: { fontFamily: fontMono, textTransform: 'none', letterSpacing: 0, fontWeight: 500 },
        },
        shape: { borderRadius: 10 },
        custom: {
            border: `1px solid ${c.line}`,
            boxShadow: isDark ? '0 1px 2px rgba(0,0,0,0.4)' : '0 1px 2px rgba(14,42,71,0.05)',
            accent: c.accent,
            sunken: c.sunken,
            tint: c.tint,
            fontMono,
        },
        components: {
            MuiCssBaseline: {
                styleOverrides: {
                    body: { backgroundColor: c.canvas, color: c.ink },
                    '::selection': { backgroundColor: nbl.gischt, color: nbl.tiefsee },
                    ':focus-visible': { outline: `2px solid ${c.primary}`, outlineOffset: 2 },
                },
            },
            MuiAppBar: {
                defaultProps: { elevation: 0, color: 'inherit' },
                styleOverrides: {
                    root: {
                        backgroundColor: alpha(c.canvas, 0.85),
                        backdropFilter: 'saturate(1.4) blur(10px)',
                        borderBottom: `1px solid ${c.line}`,
                        color: c.ink,
                    },
                },
            },
            MuiPaper: {
                defaultProps: { elevation: 0 },
                styleOverrides: {
                    root: { backgroundImage: 'none' },
                    rounded: { borderRadius: 14 },
                    outlined: { borderColor: c.line },
                    elevation0: { border: `1px solid ${c.line}` },
                },
            },
            MuiCard: {
                defaultProps: { elevation: 0 },
                styleOverrides: {
                    root: { border: `1px solid ${c.line}`, borderRadius: 14 },
                },
            },
            MuiButton: {
                defaultProps: { disableElevation: true },
                styleOverrides: {
                    root: { borderRadius: 8, paddingInline: 16, transition: 'background-color .15s, border-color .15s, color .15s' },
                    sizeLarge: { paddingBlock: 10, fontSize: '0.975rem' },
                    sizeSmall: { borderRadius: 7, paddingInline: 12 },
                    outlined: { borderColor: c.line, color: c.ink, '&:hover': { borderColor: alpha(c.primary, 0.5), backgroundColor: alpha(c.primary, 0.05) } },
                    containedPrimary: { '&:hover': { backgroundColor: isDark ? c.primaryLight : c.primaryLight } },
                },
            },
            MuiIconButton: {
                styleOverrides: {
                    root: { borderRadius: 8 },
                    sizeSmall: { padding: 7 },
                },
            },
            MuiOutlinedInput: {
                styleOverrides: {
                    root: {
                        backgroundColor: isDark ? c.sunken : c.surface,
                        borderRadius: 8,
                        '& .MuiOutlinedInput-notchedOutline': { borderColor: isDark ? '#21405E' : '#CFD9E1' },
                        '&:hover .MuiOutlinedInput-notchedOutline': { borderColor: alpha(c.primary, 0.6) },
                        '&.Mui-focused .MuiOutlinedInput-notchedOutline': { borderColor: c.primary, borderWidth: 2 },
                    },
                },
            },
            MuiInputLabel: {
                styleOverrides: { root: { color: c.inkMuted } },
            },
            MuiListItemButton: {
                styleOverrides: {
                    root: {
                        borderRadius: 8,
                        '&.Mui-selected': {
                            backgroundColor: c.tint,
                            color: c.ink,
                            fontWeight: 600,
                            '& .MuiListItemIcon-root': { color: c.accent },
                        },
                        '&.Mui-selected:hover': { backgroundColor: alpha(c.accent, isDark ? 0.24 : 0.16) },
                    },
                },
            },
            MuiDialog: {
                styleOverrides: {
                    paper: {
                        border: `1px solid ${c.line}`,
                        borderRadius: 16,
                        boxShadow: isDark ? '0 24px 64px rgba(0,0,0,0.5)' : '0 24px 64px rgba(14,42,71,0.16)',
                    },
                },
            },
            MuiMenu: {
                styleOverrides: {
                    paper: {
                        border: `1px solid ${c.line}`,
                        borderRadius: 12,
                        boxShadow: isDark ? '0 12px 32px rgba(0,0,0,0.45)' : '0 12px 32px rgba(14,42,71,0.12)',
                    },
                },
            },
            MuiPopover: {
                styleOverrides: {
                    paper: {
                        border: `1px solid ${c.line}`,
                        borderRadius: 12,
                        boxShadow: isDark ? '0 12px 32px rgba(0,0,0,0.45)' : '0 12px 32px rgba(14,42,71,0.12)',
                    },
                },
            },
            MuiTooltip: {
                styleOverrides: {
                    tooltip: {
                        backgroundColor: isDark ? c.ink : nbl.tiefsee,
                        color: isDark ? c.canvas : nbl.schaum,
                        borderRadius: 6,
                        fontSize: '0.75rem',
                        fontWeight: 500,
                        padding: '5px 9px',
                    },
                    arrow: { color: isDark ? c.ink : nbl.tiefsee },
                },
            },
            MuiAlert: {
                styleOverrides: { root: { borderRadius: 10 } },
            },
            MuiChip: {
                styleOverrides: { root: { fontWeight: 600 } },
            },
        },
    };

    return createTheme(options);
}
