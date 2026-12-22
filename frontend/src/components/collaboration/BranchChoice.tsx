import React from 'react';
import { Alert, Box, Chip, FormControlLabel, Paper, Radio, RadioGroup, Stack, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { AccessListBranch, AccessListFork, ClubDevice } from '../../api/collaboration';
import { useRoleName } from './common';

/** Author of a version signed with the recovery kit. */
const ROOT = 'root';

/** End of a device id; names and persons are chosen by the devices and can repeat. */
const shortId = (id: string) => id.slice(-6);

type Difference = 'active' | 'removed' | 'missing' | 'role';

/** How device d of branch b stands in the other branches, as far as that differs. */
function differences(d: ClubDevice, b: AccessListBranch, branches: AccessListBranch[]): Difference[] {
    const out = new Set<Difference>();
    for (const other of branches) {
        if (other.id === b.id) continue;
        const o = other.devices.find((x) => x.deviceId === d.deviceId);
        if (!o) out.add('missing');
        else if (o.active !== d.active) out.add(o.active ? 'active' : 'removed');
        else if (d.active && o.role !== d.role) out.add('role');
    }
    return [...out];
}

function DeviceList({ title, devices, branch, branches }: {
    title: string; devices: ClubDevice[]; branch: AccessListBranch; branches: AccessListBranch[];
}) {
    const { t } = useTranslation();
    const roleName = useRoleName();
    return (
        <Box sx={{ flex: 1, minWidth: 220 }}>
            <Typography variant="subtitle2" component="h3">{title}</Typography>
            {devices.length === 0 ? <Typography variant="body2" color="text.secondary">{t('collaboration.fork.noDevices')}</Typography> : (
                <Box component="ul" sx={{ m: 0, p: 0, listStyle: 'none' }}>
                    {devices.map((d) => {
                        const diff = differences(d, branch, branches);
                        return (
                            <Box component="li" key={d.deviceId} sx={{
                                my: 0.5, px: 1, py: 0.5, borderLeft: 3, wordBreak: 'break-word',
                                borderColor: diff.length > 0 ? 'warning.main' : 'divider',
                                bgcolor: diff.length > 0 ? 'action.hover' : 'transparent',
                            }}>
                                <Typography variant="body2" sx={{ fontWeight: diff.length > 0 ? 600 : 400 }}>
                                    {d.person} – {d.deviceName || t('collaboration.people.unnamedDevice')} ({roleName(d.role)})
                                    {d.me && ` ${t('collaboration.fork.thisDevice')}`}
                                </Typography>
                                <Typography variant="caption" color="text.secondary">{t('collaboration.fork.deviceId', { id: shortId(d.deviceId) })}</Typography>
                                {diff.map((k) => (
                                    <Typography key={k} variant="body2" sx={{ fontWeight: 600 }}>{t(`collaboration.fork.diff.${k}`)}</Typography>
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
    const chosen = fork.branches.find((b) => b.id === value);
    const author = (b: AccessListBranch) =>
        b.authorDeviceId === ROOT ? t('collaboration.fork.byKit')
        : t('collaboration.fork.by', { name: b.author || t('collaboration.fork.unknownPerson'), id: shortId(b.authorDeviceId) });

    return (
        <Stack spacing={1.5}>
            <Typography id="collab-branches-title" variant="h6" component="h2">{t('collaboration.fork.choose')}</Typography>
            <Typography variant="body2">{t('collaboration.fork.howToChoose')}</Typography>
            {fork.truncated && <Alert severity="error">{t('collaboration.fork.truncated')}</Alert>}
            <RadioGroup aria-labelledby="collab-branches-title" value={value} onChange={(_, id) => onChange(id)}>
                <Stack spacing={1.5}>
                    {fork.branches.map((b, i) => (
                        <Paper key={b.id} variant="outlined" sx={{ p: 1.5, borderColor: b.id === value ? 'primary.main' : 'divider' }}>
                            <Box sx={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 1 }}>
                                <FormControlLabel value={b.id} disabled={disabled} control={<Radio />} sx={{ mr: 0 }}
                                                  label={<Typography sx={{ fontWeight: 600 }}>{t('collaboration.fork.option', { number: i + 1, author: author(b) })}</Typography>} />
                                {b.own && <Chip size="small" variant="outlined" label={t('collaboration.fork.own')} />}
                            </Box>
                            <Typography variant="body2" color="text.secondary" sx={{ mb: 1 }}>
                                {t('collaboration.fork.time', { time: new Date(b.createdAt).toLocaleString() })}
                            </Typography>
                            <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 2 }}>
                                <DeviceList title={t('collaboration.fork.activeDevices')} devices={b.devices.filter((d) => d.active)} branch={b} branches={fork.branches} />
                                <DeviceList title={t('collaboration.fork.removedDevices')} devices={b.devices.filter((d) => !d.active)} branch={b} branches={fork.branches} />
                            </Box>
                        </Paper>
                    ))}
                </Stack>
            </RadioGroup>
            {chosen?.devices.some((d) => d.me && !d.active) && <Alert severity="warning">{t('collaboration.fork.meRemoved')}</Alert>}
        </Stack>
    );
}
