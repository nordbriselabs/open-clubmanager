import { useEffect, useState } from 'react';
import { Alert, AlertTitle, Box, Stack } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { fetchKeptJournals, type KeptJournalNotice } from '../../api/backup';
import { useAuth } from '../../context/AuthContext';

const DISMISSED_KEY = 'clubmanager.keptJournals.dismissed';

/** The copy of the database file names a notice: its name holds the time stamp. */
const idOf = (notice: KeptJournalNotice) => notice.files[0] ?? '';

function readDismissed(): string[] {
    try {
        const parsed: unknown = JSON.parse(localStorage.getItem(DISMISSED_KEY) ?? '[]');
        return Array.isArray(parsed) ? parsed.filter((id): id is string => typeof id === 'string') : [];
    } catch {
        return [];
    }
}

/**
 * Tells an administrator above every page that a start has put journal files of
 * the database out of the way, or taken one over from next to a link. Until
 * they are deleted after 30 days, they and the copy of the database kept with
 * them are the only way to get missing changes back, so the log must not be
 * the only place that says so. A closed notice stays closed on this computer;
 * the files are not touched by closing it.
 */
export default function KeptJournalsBanner() {
    const { t, i18n } = useTranslation();
    const { appRole } = useAuth();
    const [notices, setNotices] = useState<KeptJournalNotice[]>([]);
    const [dismissed, setDismissed] = useState<string[]>(readDismissed);

    useEffect(() => {
        if (appRole !== 'ADMIN') return;
        let current = true;
        fetchKeptJournals().then(
            (list) => {
                if (current) setNotices(list);
            },
            () => {
                // The banner is a hint; the pages work without it.
            },
        );
        return () => {
            current = false;
        };
    }, [appRole]);

    const dismiss = (id: string) => {
        // Only what is still there is remembered, so the list does not grow.
        const next = [...dismissed.filter((d) => notices.some((n) => idOf(n) === d)), id];
        setDismissed(next);
        try {
            localStorage.setItem(DISMISSED_KEY, JSON.stringify(next));
        } catch {
            // Without storage the notice comes back after a restart.
        }
    };

    const shown = appRole === 'ADMIN' ? notices.filter((n) => !dismissed.includes(idOf(n))) : [];
    if (shown.length === 0) return null;
    return (
        <Stack spacing={1} sx={{ mb: 2 }}>
            {shown.map((notice) => (
                <Alert key={idOf(notice)} severity="warning" onClose={() => dismiss(idOf(notice))}>
                    <AlertTitle>{t(`keptJournals.${notice.kind}.title`)}</AlertTitle>
                    {t(`keptJournals.${notice.kind}.text`)}
                    <Box component="code" sx={{ display: 'block', my: 1, wordBreak: 'break-all' }}>
                        {notice.files.map((file) => (
                            <Box component="span" key={file} sx={{ display: 'block' }}>{file}</Box>
                        ))}
                    </Box>
                    {t('keptJournals.retention', {
                        date: new Date(notice.deleteAfter).toLocaleDateString(i18n.language),
                    })}
                </Alert>
            ))}
        </Stack>
    );
}
