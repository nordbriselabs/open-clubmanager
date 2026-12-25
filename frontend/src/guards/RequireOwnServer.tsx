import { ReactNode, useEffect, useState } from 'react';
import { Alert, AlertTitle, Box, CircularProgress, Dialog, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { BACKEND_PORT, ServerCheck, checkOwnServer, onServerCheck } from '../api/ownServer';
import BrandMark from '../components/common/BrandMark';

const RETRY_MS = 2_000;
const START_RETRY_MS = 300;

/**
 * How long the start may stay silent before the message appears. The server
 * itself waits up to 20 seconds for a port in use (portWait in listen.go).
 */
const START_PATIENCE_MS = 25_000;

function ServerMessage({ check }: { check: 'foreign' | 'unknown' }) {
    const { t } = useTranslation();
    return (
        <Box component="main" sx={{ minHeight: '100vh', display: 'grid', placeItems: 'center', p: 3 }}>
            <Box sx={{ maxWidth: 560, display: 'grid', gap: 3 }}>
                <BrandMark size={36} />
                <Alert severity="error">
                    <AlertTitle>{t(`ownServer.${check}.title`)}</AlertTitle>
                    <Typography variant="body2" sx={{ mb: 1 }}>
                        {t(`ownServer.${check}.cause`, { port: BACKEND_PORT })}
                    </Typography>
                    <Typography variant="body2">{t(`ownServer.${check}.next`, { port: BACKEND_PORT })}</Typography>
                </Alert>
                <Typography variant="body2" color="text.secondary">{t('ownServer.retry')}</Typography>
            </Box>
        </Box>
    );
}

/**
 * Mounts the app only once its own server has answered (#600): before that,
 * even the silent login on start would send a token. If a later check fails,
 * the message covers the app, which stays mounted so that no input is lost.
 */
export default function RequireOwnServer({ children }: { children: ReactNode }) {
    const { t } = useTranslation();
    const [check, setCheck] = useState<ServerCheck | null>(null);
    const [started, setStarted] = useState(false);
    const [patient, setPatient] = useState(true);

    useEffect(() => {
        const unsubscribe = onServerCheck((result) => {
            setCheck(result);
            if (result === 'own') setStarted(true);
        });
        void checkOwnServer();
        const timer = window.setTimeout(() => setPatient(false), START_PATIENCE_MS);
        return () => {
            unsubscribe();
            window.clearTimeout(timer);
        };
    }, []);

    useEffect(() => {
        if (check === null || check === 'own') return;
        // On a normal start the server only needs a moment longer than the page.
        const starting = !started && patient && check === 'unknown';
        const timer = window.setInterval(() => void checkOwnServer(), starting ? START_RETRY_MS : RETRY_MS);
        return () => window.clearInterval(timer);
    }, [check, started, patient]);

    if (started) {
        return (
            <>
                {children}
                {(check === 'foreign' || check === 'unknown') && (
                    <Dialog open fullScreen transitionDuration={0} aria-label={t(`ownServer.${check}.title`)}>
                        <ServerMessage check={check} />
                    </Dialog>
                )}
            </>
        );
    }
    if (check === 'foreign' || (check === 'unknown' && !patient)) return <ServerMessage check={check} />;
    return (
        <Box sx={{ minHeight: '100vh', display: 'grid', placeItems: 'center' }}>
            <CircularProgress aria-label={t('ownServer.starting')} />
        </Box>
    );
}
