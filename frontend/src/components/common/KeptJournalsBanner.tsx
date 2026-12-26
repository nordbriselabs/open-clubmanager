import { useEffect, useState } from 'react';
import { Alert, AlertTitle, Box, Stack } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { fetchKeptJournals, type KeptJournalNotice } from '../../api/backup';
import { useAuth } from '../../context/AuthContext';

const DISMISSED_KEY = 'clubmanager.keptJournals.dismissed';

function readDismissed(): string[] {
    try {
        const parsed: unknown = JSON.parse(localStorage.getItem(DISMISSED_KEY) ?? '[]');
        return Array.isArray(parsed) ? parsed.filter((id): id is string => typeof id === 'string') : [];
    } catch {
        return [];
    }
}

/**
 * Remembers which notices are closed. Only their ids are stored, which are file
 * names with a time stamp: a path could hold the name of a person.
 */
function writeDismissed(ids: string[]) {
    try {
        if (ids.length === 0) localStorage.removeItem(DISMISSED_KEY);
        else localStorage.setItem(DISMISSED_KEY, JSON.stringify(ids));
    } catch {
        // Without storage the notice comes back after a restart.
    }
}

/**
 * Tells an administrator above every page that a start has put journal files of
 * the database out of the way, or taken one over from next to a link. Until
 * they are deleted after 30 days, they and the copy of the database kept with
 * them are the only way to get missing changes back, so the log must not be
 * the only place that says so. A closed notice stays closed on this computer;
 * the files are not touched by closing it. Exception: as long as journal files
 * could not be kept (`notKept`), the user has to do something, so that notice
 * comes back after a restart.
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
                if (!current) return;
                setNotices(list);
                // What the server no longer names is forgotten, so that nothing
                // stays in the storage once the files are gone.
                const stored = readDismissed();
                const still = stored.filter((id) => list.some((n) => n.id === id));
                if (still.length !== stored.length) writeDismissed(still);
                setDismissed(still);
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
        const next = [...dismissed.filter((d) => d !== id && notices.some((n) => n.id === d)), id];
        setDismissed(next);
        writeDismissed(next.filter((d) => notices.some((n) => n.id === d && n.kind !== 'notKept')));
    };

    const shown = appRole === 'ADMIN' ? notices.filter((n) => !dismissed.includes(n.id)) : [];
    if (shown.length === 0) return null;
    return (
        <Stack spacing={1} sx={{ mb: 2 }}>
            {shown.map((notice) => (
                <Alert key={notice.id} severity="warning" onClose={() => dismiss(notice.id)}>
                    <AlertTitle>{t(`keptJournals.${notice.kind}.title`)}</AlertTitle>
                    {t(`keptJournals.${notice.kind}.text`)}
                    <Box component="code" sx={{ display: 'block', my: 1, wordBreak: 'break-all' }}>
                        {notice.files.map((file) => (
                            <Box component="span" key={file} sx={{ display: 'block' }}>{file}</Box>
                        ))}
                    </Box>
                    {notice.deleteAfter
                        ? t('keptJournals.retention', {
                            date: new Date(notice.deleteAfter).toLocaleDateString(i18n.language),
                        })
                        : t('keptJournals.notKept.next')}
                </Alert>
            ))}
        </Stack>
    );
}
