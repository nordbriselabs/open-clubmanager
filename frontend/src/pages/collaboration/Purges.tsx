import React, { useEffect, useState } from 'react';
import {
    Alert, Box, Button, Chip, CircularProgress, Paper, Stack, Table, TableBody, TableCell, TableContainer, TableHead,
    TableRow, Typography,
} from '@mui/material';
import { alpha, Theme } from '@mui/material/styles';
import DeleteForeverOutlinedIcon from '@mui/icons-material/DeleteForeverOutlined';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { ClubDevice, listDevices, PurgeListEntry, purgeWarnings } from '../../api/collaboration';
import { fetchMembers } from '../../api/members';
import { Member } from '../../api/types';
import PageHeader from '../../components/common/PageHeader';
import { useCollaboration, usePermission } from '../../context/CollaborationContext';

/**
 * Purge list of the sync status (ADR 0004 §2.1): every final erasure this
 * device applied, from another device's change file or a snapshot it took
 * over. It shows ids, names that are still known here, devices and times,
 * never an erased value (the API has none).
 */
export default function Purges() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { status } = useCollaboration();
    const canReadMembers = usePermission('membersCore') !== 'none';
    const [devices, setDevices] = useState<ClubDevice[]>([]);
    const [members, setMembers] = useState<Member[]>([]);

    const inClub = !!status && status.mode !== 'local';

    useEffect(() => {
        if (!inClub) return;
        // Names only make the list easier to read; without them it falls back to ids.
        listDevices().then(setDevices).catch(() => setDevices([]));
    }, [inClub]);

    useEffect(() => {
        if (!inClub || !canReadMembers) return;
        fetchMembers().then(setMembers).catch(() => setMembers([]));
    }, [inClub, canReadMembers]);

    const deviceLabel = (id: string) => {
        const d = devices.find((x) => x.deviceId === id);
        if (!d) return t('collaboration.purges.unknownDevice', { id: id.slice(0, 8) });
        const name = d.deviceName ? `${d.person} – ${d.deviceName}` : d.person;
        return d.active ? name : t('collaboration.purges.removedDevice', { name });
    };

    const memberLabel = (e: PurgeListEntry) => {
        if (e.members.length === 0) return t('collaboration.purges.memberUnknown');
        return e.members.map((ref) => {
            const m = members.find((x) => x.id === ref.id);
            if (m) return [m.firstName, m.lastName].filter(Boolean).join(' ') || ref.id.slice(0, 8);
            return ref.known ? t('collaboration.purges.memberDeleted') : t('collaboration.purges.memberUnknown');
        }).join(', ');
    };

    const warningText = (e: PurgeListEntry) => {
        const device = deviceLabel(e.authorDeviceId);
        if (e.source === 'op') return t('collaboration.purges.warningOp', { device });
        const purgeDevice = deviceLabel(e.purgeDeviceId);
        if (e.notReceived) {
            const order = e.clockVsLastVerified ?? 'unknown';
            return t(`collaboration.purges.warningNotReceived.${order}`, { device, purgeDevice });
        }
        return t('collaboration.purges.warningSnapshot', { device, purgeDevice });
    };

    const purges = status?.purges ?? [];
    const isAdmin = !!status?.isAdmin;
    const warnings = purgeWarnings(purges, isAdmin);
    const warnBg = (theme: Theme) => alpha(theme.palette.error.main, theme.palette.mode === 'dark' ? 0.16 : 0.08);

    return (
        <Box sx={{ p: { xs: 2, sm: 4 } }}>
            <PageHeader title={t('collaboration.purges.title')} icon={<DeleteForeverOutlinedIcon fontSize="small" />} />
            <Stack spacing={2}>
                <Typography variant="body2" color="text.secondary">{t('collaboration.purges.intro')}</Typography>
                {warnings > 0 && (
                    <Alert
                        severity="error"
                        action={<Button size="small" color="inherit" onClick={() => navigate('/collaboration?tab=people')}>{t('collaboration.purges.toDevices')}</Button>}
                    >
                        {t('collaboration.purges.warningSummary', { count: warnings })}
                    </Alert>
                )}
                {!status ? <CircularProgress size={24} />
                    : purges.length === 0 ? <Paper sx={{ p: 3 }}><Typography>{t('collaboration.purges.none')}</Typography></Paper>
                    : (
                        <TableContainer component={Paper}>
                            <Table size="small" aria-label={t('collaboration.purges.title')}>
                                <TableHead>
                                    <TableRow>
                                        <TableCell>{t('collaboration.purges.time')}</TableCell>
                                        <TableCell>{t('collaboration.purges.table')}</TableCell>
                                        <TableCell>{t('collaboration.purges.member')}</TableCell>
                                        <TableCell>{t('collaboration.purges.author')}</TableCell>
                                        <TableCell>{t('collaboration.purges.source')}</TableCell>
                                    </TableRow>
                                </TableHead>
                                <TableBody>
                                    {purges.map((e, i) => {
                                        const warn = isAdmin && e.warning;
                                        const claimed = e.source === 'snapshot' && e.purgeDeviceId !== e.authorDeviceId;
                                        return (
                                            <React.Fragment key={`${i}:${e.source}:${e.table}:${e.hlc}`}>
                                                <TableRow sx={warn ? { bgcolor: warnBg, '& td': { borderBottom: 0 } } : undefined}>
                                                    <TableCell sx={{ fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap' }}>
                                                        {e.purgedAt ? new Date(e.purgedAt).toLocaleString() : t('collaboration.purges.timeUnknown')}
                                                    </TableCell>
                                                    <TableCell>{t(`collaboration.purges.tables.${e.table}`, { defaultValue: e.table })}</TableCell>
                                                    <TableCell>{memberLabel(e)}</TableCell>
                                                    <TableCell>
                                                        {deviceLabel(e.authorDeviceId)}
                                                        {claimed && (
                                                            <Typography variant="caption" color="text.secondary" component="div">
                                                                {t('collaboration.purges.claimedBy', { device: deviceLabel(e.purgeDeviceId) })}
                                                            </Typography>
                                                        )}
                                                    </TableCell>
                                                    <TableCell>
                                                        <Chip
                                                            size="small"
                                                            variant="outlined"
                                                            label={t(e.source === 'op' ? 'collaboration.purges.sourceOp' : 'collaboration.purges.sourceSnapshot')}
                                                        />
                                                    </TableCell>
                                                </TableRow>
                                                {warn && (
                                                    <TableRow sx={{ bgcolor: warnBg }}>
                                                        <TableCell colSpan={5} sx={{ pt: 0 }}>
                                                            <Alert severity="error" variant="outlined">
                                                                {warningText(e)}
                                                            </Alert>
                                                        </TableCell>
                                                    </TableRow>
                                                )}
                                            </React.Fragment>
                                        );
                                    })}
                                </TableBody>
                            </Table>
                        </TableContainer>
                    )}
            </Stack>
        </Box>
    );
}
