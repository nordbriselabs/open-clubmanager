import { useCallback, useEffect, useState } from 'react';
import {
    Alert,
    Autocomplete,
    Box,
    Button,
    Chip,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    FormControlLabel,
    FormHelperText,
    IconButton,
    MenuItem,
    Switch,
    TextField,
    Tooltip,
} from '@mui/material';
import { Add, Delete, Edit, FamilyRestroomOutlined, Star, WarningAmber } from '@mui/icons-material';
import { DataGrid, GridColDef } from '@mui/x-data-grid';
import { isAxiosError } from 'axios';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import LoadError from '../../components/common/LoadError';
import PageHeader from '../../components/common/PageHeader';
import { ReplaceIbansDialog } from '../../components/common/ReplaceIbansDialog';
import { useAuth } from '../../context/AuthContext';
import { useRoleName } from '../../components/collaboration/common';
import { useCollaboration, usePermission } from '../../context/CollaborationContext';
import { useNotification } from '../../context/NotificationContext';
import { useBankPermission } from '../../hooks/useBankPermission';
import { useMembers } from '../../hooks/useMembers';
import { replacedIbanMembers } from '../../api/members';
import { Member, MemberSummary, canEditData } from '../../api/types';
import {
    createHousehold,
    deleteHousehold,
    fetchHouseholds,
    Household,
    HouseholdInput,
    memberName,
    updateHousehold,
} from '../../api/households';

/** Texts for the error codes of the server when saving a household. */
const saveErrors: Record<string, string> = {
    MEMBER_IN_OTHER_HOUSEHOLD: 'households.memberInOther',
    BANK_DATA_FORBIDDEN: 'households.bankForbidden',
    READ_ONLY_AREA: 'households.bankReadOnlyDevice',
};

/** Texts that also name the role the device needs in a collaboration. */
const saveErrorsInClub: Record<string, string> = {
    ...saveErrors,
    BANK_DATA_FORBIDDEN: 'households.bankForbiddenInClub',
};

function saveErrorKey(e: unknown, inClub = false): string {
    if (!isAxiosError(e)) return 'households.saveFailed';
    if (e.response?.status === 404) return 'households.gone';
    return (inClub ? saveErrorsInClub : saveErrors)[e.response?.data?.code] ?? 'households.saveFailed';
}

function isHouseholdChanged(e: unknown): boolean {
    return isAxiosError(e) && e.response?.data?.code === 'HOUSEHOLD_CHANGED';
}

export default function Households() {
    const { t } = useTranslation();
    const { appRole } = useAuth();
    const { addNotification } = useNotification();
    const navigate = useNavigate();
    const area = usePermission('membersCore');
    const canEdit = canEditData(appRole) && area === 'write';

    const [households, setHouseholds] = useState<Household[]>([]);
    // The dialog; household is null for a new one. A new key opens the dialog
    // afresh, also for the same household.
    const [editing, setEditing] = useState<{ key: number; household: Household | null } | null>(null);
    const [opening, setOpening] = useState(false);

    const openDialog = (household: Household | null) =>
        setEditing((prev) => ({ key: (prev?.key ?? 0) + 1, household }));

    /**
     * Opens the dialog with the current state of a household, not the one of the
     * list. Returns false when it no longer exists; rejects when it cannot be
     * loaded.
     */
    const openCurrent = async (id: string): Promise<boolean> => {
        const list = await fetchHouseholds();
        setHouseholds(list);
        const household = list.find((h) => h.id === id);
        if (household) openDialog(household);
        return !!household;
    };

    const edit = async (id: string) => {
        setOpening(true);
        try {
            if (!await openCurrent(id)) addNotification(t('households.gone'));
        } catch {
            addNotification(t('households.loadFailed'));
        } finally {
            setOpening(false);
        }
    };

    const reload = useCallback(async () => {
        try {
            setHouseholds(await fetchHouseholds());
        } catch {
            addNotification(t('households.loadFailed'));
        }
    }, [addNotification, t]);

    useEffect(() => { void reload(); }, [reload]);

    const remove = async (id: string) => {
        try {
            await deleteHousehold(id);
        } catch (e) {
            addNotification(t(saveErrorKey(e)));
        }
        await reload();
    };

    const cols: GridColDef<Household>[] = [
        {
            field: 'name', headerName: t('households.columns.name'), flex: 1, minWidth: 180,
            renderCell: ({ row }) => (
                <Box display="flex" alignItems="center" gap={1}>
                    {row.name}
                    {row.payerMissing && (
                        <Tooltip title={t('households.payerMissing')}>
                            <WarningAmber color="warning" fontSize="small" aria-label={t('households.payerMissing')} />
                        </Tooltip>
                    )}
                </Box>
            ),
        },
        {
            field: 'members', headerName: t('households.columns.members'), flex: 2, minWidth: 280, sortable: false,
            renderCell: ({ row }) => (
                <Box display="flex" flexWrap="wrap" gap={0.5} alignItems="center" height="100%">
                    {row.members.map((m) => (
                        <Chip key={m.id} size="small" clickable label={memberName(m)}
                              variant={m.active ? 'filled' : 'outlined'}
                              icon={row.payer?.id === m.id ? <Star fontSize="small" /> : undefined}
                              title={m.active ? undefined : t('households.left')}
                              sx={m.active ? undefined : { textDecoration: 'line-through' }}
                              onClick={() => navigate(`/members?edit=${encodeURIComponent(m.id)}`)} />
                    ))}
                </Box>
            ),
        },
        {
            field: 'payer', headerName: t('households.columns.payer'), flex: 1, minWidth: 160,
            valueGetter: (_v, r) => r.payer ? memberName(r.payer) : '–',
        },
        {
            field: 'sharing', headerName: t('households.columns.sharing'), width: 200, sortable: false,
            valueGetter: (_v, r) => [r.shareAddress && t('households.shareAddress'), r.shareBank && t('households.shareBank')]
                .filter(Boolean).join(', '),
        },
        ...(canEdit ? [{
            field: 'actions', headerName: '', width: 110, sortable: false, filterable: false,
            renderCell: ({ row }) => (
                <>
                    <IconButton aria-label={t('households.edit')} disabled={opening}
                                onClick={() => void edit(row.id)}><Edit /></IconButton>
                    <IconButton aria-label={t('households.delete')} onClick={() => {
                        if (window.confirm(t('households.confirmDelete'))) void remove(row.id);
                    }}><Delete /></IconButton>
                </>
            ),
        } as GridColDef<Household>] : []),
    ];

    const missing = households.filter((h) => h.payerMissing);

    return (
        <Box p={3}>
            <PageHeader
                title={t('households.title')}
                subtitle={t('households.subtitle')}
                icon={<FamilyRestroomOutlined fontSize="small" />}
                actions={canEdit && (
                    <Button variant="contained" startIcon={<Add />} disabled={opening} onClick={() => openDialog(null)}>
                        {t('households.add')}
                    </Button>
                )}
            />
            {missing.length > 0 && (
                <Alert severity="warning" sx={{ mb: 2 }}>
                    {t('households.payerMissingList', { names: missing.map((h) => h.name).join(', ') })}
                </Alert>
            )}
            <DataGrid rows={households} columns={cols} autoHeight disableRowSelectionOnClick getRowHeight={() => 'auto'}
                      sx={{ '& .MuiDataGrid-cell': { py: 1, display: 'flex', alignItems: 'center' } }}
                      localeText={{ noRowsLabel: t('households.empty') }} />
            {editing && (
                <HouseholdDialog
                    key={editing.key}
                    household={editing.household ?? { shareAddress: true, shareBank: false, members: [] }}
                    onClose={() => setEditing(null)}
                    onSave={async (input) => {
                        await (editing.household ? updateHousehold(editing.household, input) : createHousehold(input));
                        setEditing(null);
                        await reload();
                    }}
                    onReload={async () => !editing.household || openCurrent(editing.household.id)}
                />
            )}
        </Box>
    );
}

/** What the dialog shows of a member. */
type Choice = Pick<Member, 'id' | 'number' | 'firstName' | 'lastName'>;

function HouseholdDialog({ household, onClose, onSave, onReload }: {
    household: Partial<Household>;
    onClose: () => void;
    /** Rejects when saving failed; the dialog then stays open and shows the error. */
    onSave: (h: HouseholdInput) => Promise<void>;
    /**
     * Opens the dialog afresh with the current state. Returns false when the
     * household no longer exists; rejects when it cannot be loaded.
     */
    onReload: () => Promise<boolean>;
}) {
    const { t } = useTranslation();
    const { status } = useCollaboration();
    const roleName = useRoleName();
    // Saving or loading; the dialog stays open meanwhile to show an error.
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    // The household was changed since it was opened, so saving was refused.
    const [changed, setChanged] = useState(false);
    // Saving would replace the different IBANs of these members and waits for a
    // confirmation.
    const [replacing, setReplacing] = useState<MemberSummary[] | null>(null);
    const { members, loaded } = useMembers();
    const [name, setName] = useState(household.name ?? '');
    const [memberIds, setMemberIds] = useState<string[]>(household.members?.map((m) => m.id) ?? []);
    const [payerId, setPayerId] = useState(household.payer?.id ?? '');
    const [shareAddress, setShareAddress] = useState(household.shareAddress ?? false);
    const [shareBank, setShareBank] = useState(household.shareBank ?? false);

    // Without the right to change bank data, a household that shares it keeps
    // its payer and gets no new members, as the server checks (bankTakers).
    // Sharing can be switched off, and on again only as long as that holds.
    const mayChangeBank = useBankPermission() === 'write';
    const storedIds = household.members?.map((m) => m.id) ?? [];
    const locked = shareBank && !mayChangeBank;
    const asStored = household.shareBank === true && payerId === (household.payer?.id ?? '')
        && memberIds.every((id) => storedIds.includes(id));
    const maySwitchBank = mayChangeBank || shareBank || asStored;
    // In a collaboration the right account is not enough: only a device with the
    // role "board" may change both members and bank data.
    const inClub = !!status && status.mode !== 'local';
    const boardRole = { role: roleName('board') };

    const save = async (confirmedIbanMemberIds?: string[]) => {
        setBusy(true);
        setError(null);
        setChanged(false);
        setReplacing(null);
        try {
            await onSave({
                name: name.trim(), payerId: payerId || undefined, shareAddress, shareBank, memberIds, confirmedIbanMemberIds,
            });
        } catch (e) {
            const replaced = replacedIbanMembers(e);
            if (replaced) setReplacing(replaced);
            else if (isHouseholdChanged(e)) setChanged(true);
            else setError(t(saveErrorKey(e, inClub), boardRole));
        } finally {
            setBusy(false);
        }
    };

    const loadCurrent = async () => {
        setBusy(true);
        setError(null);
        try {
            if (!await onReload()) {
                setChanged(false);
                setError(t('households.gone'));
            }
        } catch {
            setError(t('households.loadFailed'));
        } finally {
            setBusy(false);
        }
    };

    const label = (m: Choice) => `${m.firstName} ${m.lastName} (${m.number})`;
    // The members of the household are known without the list, so they are
    // shown and can be chosen even when it could not be loaded.
    const stored = household.members ?? [];
    const options: Choice[] = members.length > 0 ? members : stored;
    const selected = memberIds.map((id) => [...options, ...stored].find((m) => m.id === id)).filter((m): m is Choice => !!m);

    return (
        <Dialog open onClose={() => { if (!busy) onClose(); }} fullWidth maxWidth="sm">
            <DialogTitle>{household.id ? t('households.edit') : t('households.add')}</DialogTitle>
            {/* Above the scrolling content, so that they are always seen. */}
            {changed && (
                <Alert severity="warning" sx={{ mx: 3, mb: 1, flexShrink: 0 }} action={
                    <Button color="inherit" size="small" disabled={busy} onClick={loadCurrent}>{t('households.changed.reload')}</Button>
                }>
                    {t('households.changed.nothingSaved')}{' '}{t('households.changed.reloadHint')}
                </Alert>
            )}
            {error && <Alert severity="error" sx={{ mx: 3, mb: 1, flexShrink: 0 }}>{error}</Alert>}
            <DialogContent>
                <Box display="flex" flexDirection="column" gap={2} mt={1}>
                    <TextField autoFocus required label={t('households.columns.name')} value={name} disabled={busy}
                               placeholder={t('households.namePlaceholder')} onChange={(e) => setName(e.target.value)} />
                    <LoadError loaded={loaded} message={t('memberPicker.loadFailed')} />
                    <Autocomplete multiple options={options} value={selected} disabled={busy} getOptionLabel={label}
                                  isOptionEqualToValue={(a, b) => a.id === b.id}
                                  getOptionDisabled={(m) => locked && (m.id === payerId || !storedIds.includes(m.id))}
                                  renderValue={(value, getItemProps) => value.map((m, index) => {
                                      const { key, onDelete, ...props } = getItemProps({ index });
                                      return <Chip key={key} label={label(m)} {...props}
                                                   onDelete={locked && m.id === payerId ? undefined : onDelete} />;
                                  })}
                                  onChange={(_e, v) => {
                                      const ids = v.map((m) => m.id);
                                      if (locked && payerId && !ids.includes(payerId)) ids.unshift(payerId);
                                      setMemberIds(ids);
                                      if (payerId && !ids.includes(payerId)) setPayerId('');
                                      if (!name.trim() && v.length > 0) setName(t('households.defaultName', { name: v[0].lastName }));
                                  }}
                                  renderInput={(p) => <TextField {...p} required label={t('households.columns.members')} />} />
                    <TextField select label={t('households.columns.payer')} value={payerId} disabled={busy || locked}
                               helperText={t('households.payerHelp')} onChange={(e) => setPayerId(e.target.value)}>
                        <MenuItem value="">{t('households.noPayer')}</MenuItem>
                        {selected.map((m) => <MenuItem key={m.id} value={m.id}>{label(m)}</MenuItem>)}
                    </TextField>
                    <Box>
                        <FormControlLabel control={<Switch checked={shareAddress} disabled={busy}
                                                           onChange={(e) => setShareAddress(e.target.checked)} />}
                                          label={t('households.shareAddress')} />
                        <FormControlLabel control={<Switch checked={shareBank} disabled={busy || !maySwitchBank}
                                                           onChange={(e) => setShareBank(e.target.checked)} />}
                                          label={t('households.shareBank')} />
                        {!mayChangeBank && !shareBank && (
                            <FormHelperText>
                                {inClub ? t('households.shareBankNeedsRightInClub', boardRole) : t('households.shareBankNeedsRight')}
                            </FormHelperText>
                        )}
                    </Box>
                    {locked && (
                        <Alert severity="warning">
                            {inClub ? t('households.shareBankLockedInClub', boardRole) : t('households.shareBankLocked')}
                        </Alert>
                    )}
                    {shareAddress && <Alert severity="info">{t('households.shareAddressHelp')}</Alert>}
                    {shareBank && <Alert severity="info">{t('households.shareHelp')}</Alert>}
                </Box>
            </DialogContent>
            <DialogActions>
                <Button disabled={busy} onClick={onClose}>{t('buttons.abort')}</Button>
                <Button variant="contained" disabled={busy || !name.trim() || memberIds.length === 0} onClick={() => save()}>
                    {t('buttons.save')}
                </Button>
            </DialogActions>
            {replacing && (
                <ReplaceIbansDialog members={replacing} onCancel={() => setReplacing(null)}
                                    onConfirm={() => save(replacing.map((m) => m.id))} />
            )}
        </Dialog>
    );
}
