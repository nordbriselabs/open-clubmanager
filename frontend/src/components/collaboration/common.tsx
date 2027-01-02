import React from 'react';
import {
    Box,
    Table,
    TableBody,
    TableCell,
    TableContainer,
    TableHead,
    TableRow,
    Typography,
} from '@mui/material';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import RadioButtonCheckedIcon from '@mui/icons-material/RadioButtonChecked';
import RadioButtonUncheckedIcon from '@mui/icons-material/RadioButtonUnchecked';
import { AREAS, AreaPermission, AreaPermissions, ClubRole, CollaborationError, KeyHolder, SCOPE_AREAS } from '../../api/collaboration';
import { NotOwnServerError } from '../../api/ownServer';
import { useLockedText } from '../../hooks/useCollaborationAccess';

/** Names of data areas as the API lists them; one this app does not know shows its id. */
export function useScopeNames(): (scopes: string[]) => string {
    const { t } = useTranslation();
    return (scopes) => scopes.map((s) => (SCOPE_AREAS[s] ? t(`collaboration.areas.${SCOPE_AREAS[s]}`) : s)).join(', ');
}

/** Longest name shown; a longer one ends in "…". */
const MAX_NAME = 40;

/**
 * Makes a name from the access list safe to show. Whoever wrote the entry
 * chose it, so characters that are invisible or change the direction of the
 * text around them (control, format, private and unassigned ones) are replaced
 * by a visible mark, and long names are cut.
 */
export function shownName(name: string): string {
    const chars = [...name.replace(/[\p{C}\p{Zl}\p{Zp}]/gu, '\uFFFD').replace(/\s+/gu, ' ').trim()];
    return chars.length > MAX_NAME ? `${chars.slice(0, MAX_NAME).join('')}…` : chars.join('');
}

/** The whole device id in groups of four, to read out: only the id cannot be chosen freely. */
export const shownDeviceId = (id: string): string => id.match(/.{1,4}/g)?.join(' ') ?? id;

/** More devices than this are only counted: anybody who can write to the folder can invent some, which come last. */
const MAX_KEY_HOLDERS = 10;

/**
 * One line per device that may have a key its role does not allow, with the
 * areas. The id comes first: the device chose its names itself, so they may be
 * those of another device or look like the end of the line. `id` is unique.
 */
export function useKeyHolderNames(): (holders: KeyHolder[]) => { id: string; text: string }[] {
    const { t } = useTranslation();
    const scopeNames = useScopeNames();
    return (holders) => {
        const lines = holders.slice(0, MAX_KEY_HOLDERS).map((h) => {
            const id = shownDeviceId(h.deviceId);
            const device = h.person
                ? `${t('collaboration.fork.deviceId')} ${id}, ${shownName(h.person)} – ${h.deviceName ? shownName(h.deviceName) : t('collaboration.people.unnamedDevice')}`
                : t('collaboration.keyWarning.unknownDevice', { id });
            return { id: h.deviceId, text: `${device} (${scopeNames(h.scopes)})` };
        });
        if (holders.length > lines.length) lines.push({ id: 'more', text: t('collaboration.keyWarning.more', { count: holders.length - lines.length }) });
        return lines;
    };
}

/** Ends a text with a full stop if it has no end of its own, e.g. a message of the server, so that a sentence can follow. */
const asSentence = (text: string): string => (/[.!?…]$/.test(text) ? text : `${text}.`);

/** Turns an error of the collaboration API into a sentence for the user. */
export function useErrorText(): (e: unknown) => string {
    const { t, i18n } = useTranslation();
    const lockedText = useLockedText();
    const keyHolderNames = useKeyHolderNames();
    const scopeNames = useScopeNames();
    const collaborationText = (e: CollaborationError) => {
        const key = `collaboration.errors.${e.code}`;
        if (i18n.exists(key)) return t(key, { entry: e.folderEntry, area: e.tooLargeScope ? scopeNames([e.tooLargeScope]) : undefined });
        return t('collaboration.errors.default', { message: e.message });
    };
    return (e: unknown) => {
        // The request was not sent; the message of the error itself is English only.
        if (e instanceof NotOwnServerError) return t('ownServer.notSent');
        if (e instanceof CollaborationError) {
            if (e.code === 'LOCKED') return lockedText;
            // Another computer may not know that the failed change left keys behind, so the person has to.
            if (!e.keyHolders?.length) return collaborationText(e);
            const devices = keyHolderNames(e.keyHolders).map((line) => line.text).join('; ');
            return `${asSentence(collaborationText(e).trim())} ${t('collaboration.keyWarning.failed', { devices })}`;
        }
        // Plain API calls (members, groups, ...) fail with an Axios error; use the
        // server's code or message instead of "Request failed with status code …".
        if (isAxiosError(e)) {
            const data = e.response?.data as { code?: string; error?: string } | undefined;
            const code = data?.code ?? (e.response ? undefined : 'NETWORK');
            if (code && i18n.exists(`collaboration.errors.${code}`)) return t(`collaboration.errors.${code}`);
            return t('collaboration.errors.default', { message: data?.error ?? e.message });
        }
        return t('collaboration.errors.default', { message: e instanceof Error ? e.message : String(e) });
    };
}

/** Display name of a role id; unknown (custom) roles show their id. */
export function useRoleName(): (id?: string) => string {
    const { t, i18n } = useTranslation();
    return (id?: string) => {
        if (!id) return '';
        const key = `collaboration.roles.${id}`;
        return i18n.exists(key) ? t(key) : id;
    };
}

/** Copies text, calling back with whether it worked. */
export async function copyText(text: string): Promise<boolean> {
    try {
        await navigator.clipboard.writeText(text);
        return true;
    } catch {
        return false;
    }
}

const permColor: Record<AreaPermission, string> = {
    write: 'primary.main',
    read: 'text.primary',
    none: 'text.disabled',
};

function PermCell({ p }: { p: AreaPermission }) {
    const { t } = useTranslation();
    return (
        <TableCell sx={{ color: permColor[p], fontWeight: p === 'none' ? 400 : 600, whiteSpace: 'nowrap' }}>
            {t(`collaboration.perm.${p}`)}
        </TableCell>
    );
}

/** One row: what a role may see and change per area. */
export function PermissionRow({ permissions }: { permissions: AreaPermissions }) {
    const { t } = useTranslation();
    return (
        <TableContainer>
            <Table size="small">
                <TableHead>
                    <TableRow>
                        {AREAS.map((a) => (
                            <TableCell key={a} sx={{ color: 'text.secondary', whiteSpace: 'nowrap' }}>
                                {t(`collaboration.areas.${a}`)}
                            </TableCell>
                        ))}
                    </TableRow>
                </TableHead>
                <TableBody>
                    <TableRow>
                        {AREAS.map((a) => <PermCell key={a} p={permissions[a]} />)}
                    </TableRow>
                </TableBody>
            </Table>
        </TableContainer>
    );
}

/** All roles with their permissions; the selected role is highlighted. */
export function RoleTable({ roles, highlight }: { roles: ClubRole[]; highlight?: string }) {
    const { t } = useTranslation();
    const roleName = useRoleName();
    return (
        <TableContainer>
            <Table size="small">
                <TableHead>
                    <TableRow>
                        <TableCell />
                        {AREAS.map((a) => (
                            <TableCell key={a} sx={{ color: 'text.secondary', whiteSpace: 'nowrap' }}>
                                {t(`collaboration.areas.${a}`)}
                            </TableCell>
                        ))}
                    </TableRow>
                </TableHead>
                <TableBody>
                    {roles.map((r) => (
                        <TableRow key={r.id} selected={r.id === highlight}>
                            <TableCell sx={{ fontWeight: 600, whiteSpace: 'nowrap' }}>{roleName(r.id)}</TableCell>
                            {AREAS.map((a) => <PermCell key={a} p={r.permissions[a]} />)}
                        </TableRow>
                    ))}
                </TableBody>
            </Table>
        </TableContainer>
    );
}

/** A selectable card with a radio, a title and a description. */
export function ChoiceCard(props: {
    selected: boolean;
    onSelect: () => void;
    title: React.ReactNode;
    description?: React.ReactNode;
    children?: React.ReactNode;
}) {
    const { selected, onSelect, title, description, children } = props;
    const id = React.useId();
    // The card itself is the radio; it is named by its title (not by nested
    // fields). The icon is only the visual indicator, so there is no second,
    // unnamed radio input inside.
    return (
        <Box
            role="radio"
            aria-checked={selected}
            aria-labelledby={`${id}-title`}
            aria-describedby={description ? `${id}-desc` : undefined}
            tabIndex={0}
            onClick={onSelect}
            onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    onSelect();
                }
            }}
            sx={{
                display: 'flex',
                gap: 1,
                alignItems: 'flex-start',
                p: 1.5,
                borderRadius: 2,
                border: 1,
                borderColor: selected ? 'primary.main' : 'divider',
                bgcolor: selected ? 'action.selected' : 'transparent',
                cursor: 'pointer',
                '&:focus-visible': { outline: 2, outlineColor: 'primary.main', outlineStyle: 'solid' },
            }}
        >
            <Box aria-hidden sx={{ p: 0.25, display: 'flex', color: selected ? 'primary.main' : 'action.active' }}>
                {selected ? <RadioButtonCheckedIcon fontSize="small" /> : <RadioButtonUncheckedIcon fontSize="small" />}
            </Box>
            <Box sx={{ minWidth: 0, flex: 1 }}>
                <Typography id={`${id}-title`} sx={{ fontWeight: 600, wordBreak: 'break-word' }}>{title}</Typography>
                {description && <Typography id={`${id}-desc`} variant="body2" color="text.secondary">{description}</Typography>}
                {children}
            </Box>
        </Box>
    );
}

/** Large, grouped safety code that is easy to read aloud. */
export function SafetyCodeDisplay({ code }: { code: string }) {
    const formatted = code.length === 6 ? `${code.slice(0, 3)} ${code.slice(3)}` : code;
    return (
        <Typography
            aria-label={code.split('').join(' ')}
            sx={{
                fontFamily: '"JetBrains Mono", ui-monospace, monospace',
                fontWeight: 700,
                fontSize: '2.5rem',
                letterSpacing: '0.08em',
                textAlign: 'center',
                py: 1.5,
                borderRadius: 2,
                bgcolor: 'action.hover',
            }}
        >
            {formatted}
        </Typography>
    );
}
