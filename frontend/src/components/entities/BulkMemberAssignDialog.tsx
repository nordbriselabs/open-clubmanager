import {
    Alert,
    Box,
    Button,
    Checkbox,
    CircularProgress,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    InputAdornment,
    List,
    ListItem,
    ListItemButton,
    ListItemText,
    TextField,
    Typography,
} from "@mui/material";
import SearchIcon from "@mui/icons-material/Search";
import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { MemberSummary } from "../../api/types";
import { fetchMembers } from "../../api/members";
import { useLoad } from "../../hooks/useLoad";

type BulkMemberAssignDialogProps = {
    entityId: string;
    entityName: string;
    /** Must be stable: the dialog loads again when it changes. */
    fetchMembersFn: (id: string) => Promise<MemberSummary[]>;
    /** Replaces all assignments of the entry. */
    assignMembersFn: (id: string, memberIds: string[]) => Promise<void>;
    onClose: () => void;
};

/**
 * Assigns members to one entry. Saving replaces all its assignments, so it is
 * only possible once the current ones are loaded. Render it only while it is
 * open and with the entry's id as key: every opening then starts afresh.
 */
export function BulkMemberAssignDialog({
    entityId,
    entityName,
    fetchMembersFn,
    assignMembersFn,
    onClose,
}: BulkMemberAssignDialogProps) {
    const { t } = useTranslation();
    const [search, setSearch] = useState("");
    // The selection once the user changed it; until then the loaded one counts.
    const [editedIds, setEditedIds] = useState<Set<string> | null>(null);
    const [saving, setSaving] = useState(false);
    const [saveFailed, setSaveFailed] = useState(false);

    const load = useCallback(async () => {
        const [members, assigned] = await Promise.all([fetchMembers(), fetchMembersFn(entityId)]);
        return { members, assignedIds: new Set(assigned.map((m) => m.id)) };
    }, [entityId, fetchMembersFn]);
    const loaded = useLoad(load);
    const data = loaded.status === "ready" ? loaded.data : null;
    const selectedIds = data && (editedIds ?? data.assignedIds);

    const filteredMembers = useMemo(() => {
        const members = data?.members ?? [];
        const q = search.trim().toLowerCase();
        if (!q) return members;
        return members.filter(
            (m) =>
                m.firstName?.toLowerCase().includes(q) ||
                m.lastName?.toLowerCase().includes(q) ||
                String(m.number ?? "").includes(q)
        );
    }, [data, search]);

    const toggleMember = (id: string) => {
        if (!selectedIds) return;
        const next = new Set(selectedIds);
        if (!next.delete(id)) next.add(id);
        setEditedIds(next);
    };

    const handleSave = async () => {
        if (!selectedIds) return;
        setSaving(true);
        setSaveFailed(false);
        try {
            await assignMembersFn(entityId, Array.from(selectedIds));
            onClose();
        } catch {
            setSaveFailed(true);
        } finally {
            setSaving(false);
        }
    };

    return (
        <Dialog
            open
            // Stays open while saving, to show an error.
            onClose={() => { if (!saving) onClose(); }}
            maxWidth="sm"
            fullWidth
            slotProps={{
                paper: {
                    sx: {
                        borderRadius: 4,
                        boxShadow: (theme) => theme.custom.boxShadow,
                        transition: "background 0.3s",
                    },
                },
            }}
        >
            <DialogTitle>
                {t("entities.assignMembers.title", { entity: entityName })}
            </DialogTitle>
            {/* Above the scrolling content, so that it is always seen. */}
            {saveFailed && (
                <Alert severity="error" sx={{ mx: 3, mb: 1, flexShrink: 0 }}>
                    {t("entities.assignMembers.saveFailed")}
                </Alert>
            )}
            <DialogContent>
                <TextField
                    fullWidth
                    size="small"
                    placeholder={t("entities.assignMembers.search")}
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    sx={{ mb: 1 }}
                    slotProps={{
                        input: {
                            startAdornment: (
                                <InputAdornment position="start">
                                    <SearchIcon fontSize="small" />
                                </InputAdornment>
                            ),
                        },
                    }}
                />
                {loaded.status === "loading" ? (
                    <Box display="flex" justifyContent="center" py={3}>
                        <CircularProgress size={32} />
                    </Box>
                ) : loaded.status === "failed" ? (
                    <Alert
                        severity="error"
                        action={
                            <Button color="inherit" size="small" onClick={loaded.retry}>
                                {t("entities.assignMembers.retry")}
                            </Button>
                        }
                    >
                        {t("entities.assignMembers.loadFailed")}
                    </Alert>
                ) : filteredMembers.length === 0 ? (
                    <Typography color="text.secondary" py={2} textAlign="center">
                        {t("entities.assignMembers.noMembers")}
                    </Typography>
                ) : (
                    <List dense disablePadding sx={{ maxHeight: 400, overflowY: "auto" }}>
                        {filteredMembers.map((m) => (
                            <ListItem key={m.id} disablePadding>
                                <ListItemButton
                                    onClick={() => toggleMember(m.id)}
                                    disabled={saving}
                                    dense
                                >
                                    <Checkbox
                                        edge="start"
                                        checked={selectedIds?.has(m.id) ?? false}
                                        tabIndex={-1}
                                        disableRipple
                                        size="small"
                                    />
                                    <ListItemText
                                        primary={`${m.lastName}, ${m.firstName}`}
                                        secondary={m.number != null ? `#${m.number}` : undefined}
                                    />
                                </ListItemButton>
                            </ListItem>
                        ))}
                    </List>
                )}
                {selectedIds && (
                    <Typography variant="caption" color="text.secondary" mt={1} display="block">
                        {t("entities.assignMembers.selected", { count: selectedIds.size })}
                    </Typography>
                )}
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose} disabled={saving}>
                    {t("buttons.abort")}
                </Button>
                <Button
                    variant="contained"
                    onClick={handleSave}
                    disabled={saving || !selectedIds}
                >
                    {saving ? <CircularProgress size={18} /> : t("buttons.save")}
                </Button>
            </DialogActions>
        </Dialog>
    );
}
