import React from 'react';
import { Alert, Box, Button, CircularProgress, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useScopeNames } from './RevokeLossWarning';

// Section "This computer doesn't know all changes" of the user guide (German and English only).
const GUIDE = {
    de: 'https://nordbriselabs.github.io/open-clubmanager/zusammenarbeit/personen-geraete/#dieser-computer-kennt-nicht-alle-anderungen',
    en: 'https://nordbriselabs.github.io/open-clubmanager/en/zusammenarbeit/personen-geraete/#this-computer-does-not-know-all-changes',
};

/**
 * Removing the device can lose its changes in `unknownScopes`, since this computer has not read all of them:
 * what that means and how to keep them. In `unreadableScopes` and `stoppedScopes`, parts of these, syncing here does
 * not help.
 */
export default function RevokeUnknownWarning(props: {
    deviceLabel: string;
    name: string;
    unknownScopes: string[];
    unreadableScopes: string[];
    stoppedScopes: string[];
    /**
     * The device got a role back only to be removed: what it prepared for that can be what is not known. After an
     * 'older' app gave the role, syncing makes that valid (ADR 0011).
     */
    restored?: 'current' | 'older';
    syncing: boolean;
    /** What the last sync from here led to, empty before it. */
    syncResult: string;
    onSync: () => void;
}) {
    const { deviceLabel, name, unknownScopes, unreadableScopes, stoppedScopes, restored, syncing, syncResult, onSync } = props;
    const { t, i18n } = useTranslation();
    const scopeNames = useScopeNames();
    const syncHelps = unknownScopes.some((s) => !unreadableScopes.includes(s) && !stoppedScopes.includes(s));
    const steps = [
        t('collaboration.unknown.step.folder', { name }),
        t('collaboration.loss.step.lastSync', { name }),
        ...(syncHelps ? [t('collaboration.unknown.step.sync')] : []),
        ...(unreadableScopes.length > 0 ? [t('collaboration.unknown.step.unreadable', { areas: scopeNames(unreadableScopes) })] : []),
        ...(stoppedScopes.length > 0 ? [t('collaboration.unknown.step.stopped', { areas: scopeNames(stoppedScopes) })] : []),
        ...(syncHelps ? [t('collaboration.unknown.step.elsewhere')] : []),
        t('collaboration.unknown.step.everywhere'),
    ];

    return (
        <>
            <Alert severity="error">
                <Typography variant="body2" sx={{ fontWeight: 600 }}>
                    {t('collaboration.unknown.what', { device: deviceLabel, areas: scopeNames(unknownScopes) })}
                </Typography>
            </Alert>
            {/* Before the steps: after an older app gave the role, syncing can do harm. */}
            {restored && (
                <Alert severity="warning">
                    <Typography variant="body2">{t(restored === 'older' ? 'collaboration.unknown.restoredOld' : 'collaboration.unknown.restored')}</Typography>
                </Alert>
            )}
            <Alert severity="warning">
                <Typography variant="body2" sx={{ fontWeight: 600 }}>{t('collaboration.loss.safeTitle')}</Typography>
                <Box component="ol" sx={{ m: 0, mt: 0.5, pl: 3 }}>
                    {steps.map((s) => <li key={s}><Typography variant="body2">{s}</Typography></li>)}
                </Box>
                <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.unknown.emergency')}</Typography>
                <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', mt: 1 }}>
                    {syncHelps && (
                        <Button size="small" variant="outlined" color="inherit" disabled={syncing} onClick={onSync}
                                startIcon={syncing ? <CircularProgress size={14} color="inherit" /> : undefined}>
                            {t('collaboration.popover.syncNow')}
                        </Button>
                    )}
                    <Button size="small" color="inherit" href={i18n.language.startsWith('de') ? GUIDE.de : GUIDE.en} target="_blank" rel="noreferrer">
                        {t('collaboration.loss.guide')}
                    </Button>
                </Box>
                {!syncing && syncResult && <Typography variant="body2" role="status" sx={{ mt: 1 }}>{syncResult}</Typography>}
            </Alert>
        </>
    );
}
