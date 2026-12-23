import React from 'react';
import { Alert, Box, Chip, FormControlLabel, Paper, Radio, RadioGroup, Stack, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { AccessListBranch, AccessListFork, ClubDevice } from '../../api/collaboration';
import { useRoleName } from './common';

/** Author of a version signed with the recovery kit. */
const ROOT = 'root';

/** Longest name shown; a longer one ends in "…". */
const MAX_NAME = 40;

/**
 * Makes a name safe to show. The author of a branch chooses the names in it,
 * so characters that are invisible or change the direction of the text around
 * them (control, format, private and unassigned ones) are replaced by a
 * visible mark, and long names are cut.
 */
function shown(name: string): string {
    const chars = [...name.replace(/[\p{C}\p{Zl}\p{Zp}]/gu, '\uFFFD').replace(/\s+/gu, ' ').trim()];
    return chars.length > MAX_NAME ? `${chars.slice(0, MAX_NAME).join('')}…` : chars.join('');
}

/** A name from the access list, kept apart from the text around it. */
const Name = ({ children }: { children: string }) => <bdi>{shown(children)}</bdi>;

/** The whole device id in groups of four, to read out: only the id cannot be chosen freely. */
function DeviceId({ id }: { id: string }) {
    const { t } = useTranslation();
    return (
        <Typography variant="caption" component="div" color="text.secondary">
            {t('collaboration.fork.deviceId')}{' '}
            <Box component="span" sx={{ fontFamily: '"JetBrains Mono", ui-monospace, monospace' }}>{id.match(/.{1,4}/g)?.join(' ')}</Box>
        </Typography>
    );
}

type Difference = 'active' | 'removed' | 'missing' | 'role';

interface Differences {
    kinds: Difference[];
    /** Other person and device names the same device has in other branches. */
    names: Pick<ClubDevice, 'person' | 'deviceName'>[];
}

/** How device d of branch b stands in the other branches, as far as that differs. */
function differences(d: ClubDevice, b: AccessListBranch, branches: AccessListBranch[]): Differences {
    const kinds = new Set<Difference>();
    const names = new Map<string, ClubDevice>();
    for (const other of branches) {
        if (other.id === b.id) continue;
        const o = other.devices.find((x) => x.deviceId === d.deviceId);
        if (!o) {
            kinds.add('missing');
            continue;
        }
        if (o.active !== d.active) kinds.add(o.active ? 'active' : 'removed');
        else if (d.active && o.role !== d.role) kinds.add('role');
        // The keys of a device cannot change, but its names can: a branch may
        // give a device the name of another one.
        if (o.person !== d.person || (o.deviceName ?? '') !== (d.deviceName ?? '')) {
            names.set(JSON.stringify([o.person, o.deviceName ?? '']), o);
        }
    }
    return { kinds: [...kinds], names: [...names.values()] };
}

function DeviceNames({ device }: { device: Differences['names'][number] }) {
    const { t } = useTranslation();
    return (
        <>
            <Name>{device.person}</Name> – {device.deviceName ? <Name>{device.deviceName}</Name> : t('collaboration.people.unnamedDevice')}
        </>
    );
}

function DeviceList({ title, devices, branch, branches }: {
    title: string; devices: ClubDevice[]; branch: AccessListBranch; branches: AccessListBranch[];
}) {
    const { t } = useTranslation();
    const roleName = useRoleName();
    return (
        <Box sx={{ flex: 1, minWidth: 260 }}>
            <Typography variant="subtitle2" component="h3">{title}</Typography>
            {devices.length === 0 ? <Typography variant="body2" color="text.secondary">{t('collaboration.fork.noDevices')}</Typography> : (
                <Box component="ul" sx={{ m: 0, p: 0, listStyle: 'none' }}>
                    {devices.map((d) => {
                        const { kinds, names } = differences(d, branch, branches);
                        const differs = kinds.length > 0 || names.length > 0;
                        const role = roleName(d.role);
                        return (
                            <Box component="li" key={d.deviceId} sx={{
                                my: 0.5, px: 1, py: 0.5, borderLeft: 3, wordBreak: 'break-word',
                                borderColor: differs ? 'warning.main' : 'divider',
                                bgcolor: differs ? 'action.hover' : 'transparent',
                            }}>
                                {d.me && <Chip size="small" color="primary" label={t('collaboration.fork.thisDevice')} />}
                                <Typography variant="body2" sx={{ fontWeight: differs ? 600 : 400 }}><DeviceNames device={d} /></Typography>
                                <Typography variant="body2">
                                    {/* The id of a role the app does not know is free text as well. */}
                                    {role === d.role ? <>{t('collaboration.fork.unknownRole')} <Name>{d.role}</Name></> : role}
                                </Typography>
                                <DeviceId id={d.deviceId} />
                                {kinds.map((k) => (
                                    <Typography key={k} variant="body2" sx={{ fontWeight: 600 }}>{t(`collaboration.fork.diff.${k}`)}</Typography>
                                ))}
                                {names.map((o) => (
                                    <Typography key={JSON.stringify([o.person, o.deviceName])} variant="body2" sx={{ fontWeight: 600 }}>
                                        {t('collaboration.fork.diff.name')} <DeviceNames device={o} />
                                    </Typography>
                                ))}
                            </Box>
                        );
                    })}
                </Box>
            )}
        </Box>
    );
}

/**
 * Lets the person with the recovery kit choose the version of the access list
 * the club continues with. The version this device follows is only marked: it
 * is the wrong one if this device did not know of a removal yet.
 */
export default function BranchChoice({ fork, value, onChange, disabled }: {
    fork: AccessListFork; value: string; onChange: (id: string) => void; disabled?: boolean;
}) {
    const { t } = useTranslation();
    // Shows each branch with the names it gives the devices; DeviceList marks where they differ.
    const branches = fork.branches.map((b) => ({
        ...b, devices: b.devices.map((d) => (d.renamed ? { ...d, person: d.renamed.person, deviceName: d.renamed.deviceName } : d)),
    }));
    const chosen = branches.find((b) => b.id === value);

    return (
        <Stack spacing={1.5}>
            <Typography id="collab-branches-title" variant="h6" component="h2">{t('collaboration.fork.choose')}</Typography>
            <Typography variant="body2">{t('collaboration.fork.howToChoose')}</Typography>
            <Box component="ul" sx={{ m: 0, pl: 3 }}>
                {['ruleRemoved', 'ruleKnown'].map((k) => <li key={k}><Typography variant="body2">{t(`collaboration.fork.${k}`)}</Typography></li>)}
            </Box>
            {['ids', 'notShown', 'ownMayBeWrong'].map((k) => <Typography key={k} variant="body2">{t(`collaboration.fork.${k}`)}</Typography>)}
            {fork.truncated && <Alert severity="error">{t('collaboration.fork.truncated')}</Alert>}
            <RadioGroup aria-labelledby="collab-branches-title" value={value} onChange={(_, id) => onChange(id)}>
                <Stack spacing={1.5}>
                    {branches.map((b, i) => (
                        <Paper key={b.id} variant="outlined" sx={{ p: 1.5, borderColor: b.id === value ? 'primary.main' : 'divider' }}>
                            <Box sx={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 1 }}>
                                <FormControlLabel value={b.id} disabled={disabled} control={<Radio />} sx={{ mr: 0 }} label={(
                                    <Typography sx={{ fontWeight: 600, wordBreak: 'break-word' }}>
                                        {t('collaboration.fork.option', { number: i + 1 })}{' '}
                                        {b.authorDeviceId === ROOT ? t('collaboration.fork.byKit')
                                            : <>{t('collaboration.fork.by')} {b.author ? <Name>{b.author}</Name> : t('collaboration.fork.unknownPerson')}</>}
                                    </Typography>
                                )} />
                                {b.own && <Chip size="small" variant="outlined" label={t('collaboration.fork.own')} />}
                            </Box>
                            {b.authorDeviceId !== ROOT && <DeviceId id={b.authorDeviceId} />}
                            <Typography variant="body2" color="text.secondary" sx={{ mb: 1 }}>
                                {b.createdAt ? t('collaboration.fork.time', { time: new Date(b.createdAt).toLocaleString() }) : t('collaboration.fork.timeUnknown')}
                                {b.version > fork.version && ` ${t('collaboration.fork.later', { count: b.version - fork.version })}`}
                            </Typography>
                            <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 2 }}>
                                <DeviceList title={t('collaboration.fork.activeDevices')} devices={b.devices.filter((d) => d.active)} branch={b} branches={branches} />
                                <DeviceList title={t('collaboration.fork.removedDevices')} devices={b.devices.filter((d) => !d.active)} branch={b} branches={branches} />
                            </Box>
                        </Paper>
                    ))}
                </Stack>
            </RadioGroup>
            {chosen?.devices.some((d) => d.me && !d.active) && <Alert severity="warning">{t('collaboration.fork.meRemoved')}</Alert>}
        </Stack>
    );
}
