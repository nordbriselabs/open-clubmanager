import {
    Box,
    Button,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    IconButton,
    ListItem,
    ListItemText,
    TextField,
    Tooltip,
} from "@mui/material";
import { Edit, Delete, PeopleAlt } from "@mui/icons-material";
import React, { useState } from "react";
import { useTranslation } from "react-i18next";
import { MemberSummary } from "../../api/types";
import { BulkMemberAssignDialog } from "./BulkMemberAssignDialog";

export type Entity = {
    id: string;
    name: string;
};

type EntityListEntryProps<T extends Entity> = {
    item: T;
    /** Without edit rights the entry shows no actions. */
    canEdit?: boolean;
    onEdit: (item: T) => void;
    onDelete: (item: T) => void;
    labels?: {
        name?: string;
    };
    fetchMembersFn?: (id: string) => Promise<MemberSummary[]>;
    assignMembersFn?: (id: string, memberIds: string[]) => Promise<void>;
};

type RenameDialogProps = {
    /** The name in the list; the dialog starts with it each time it is opened. */
    entityName: string;
    label: string;
    onClose: () => void;
    /** Only called when the name was changed. */
    onSave: (name: string) => void;
};

function RenameDialog({ entityName, label, onClose, onSave }: RenameDialogProps) {
    const { t } = useTranslation();
    // What the dialog showed when it was opened, also if the list is loaded again.
    const [openedWith] = useState(entityName);
    const [name, setName] = useState(entityName);

    const handleSave = () => {
        if (name !== openedWith) onSave(name);
        onClose();
    };

    return (
        <Dialog open onClose={onClose} maxWidth="sm" fullWidth>
            <DialogTitle>{t("entities.edit")}</DialogTitle>
            <DialogContent>
                <TextField
                    fullWidth
                    label={label}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                />
            </DialogContent>
            <DialogActions>
                <Button onClick={onClose}>{t("buttons.abort")}</Button>
                <Button variant="contained" onClick={handleSave}>
                    {t("buttons.save")}
                </Button>
            </DialogActions>
        </Dialog>
    );
}

export function EntityListEntry<T extends Entity>({
    item,
    canEdit = true,
    onEdit,
    onDelete,
    labels = {},
    fetchMembersFn,
    assignMembersFn,
}: EntityListEntryProps<T>) {
    const { t } = useTranslation();
    const [editOpen, setEditOpen] = useState(false);
    const [assignOpen, setAssignOpen] = useState(false);

    const showMembersButton = fetchMembersFn != null && assignMembersFn != null;

    return (
        <>
            <ListItem
                divider
                secondaryAction={canEdit && (
                    <Box>
                        {showMembersButton && (
                            <Tooltip title={t("entities.assignMembers.tooltip")}>
                                <IconButton
                                    edge="end"
                                    onClick={() => setAssignOpen(true)}
                                    aria-label="assign members"
                                    sx={{ mr: 0.5 }}
                                >
                                    <PeopleAlt />
                                </IconButton>
                            </Tooltip>
                        )}
                        <IconButton edge="end" onClick={() => setEditOpen(true)} aria-label="edit">
                            <Edit />
                        </IconButton>
                        <IconButton edge="end" onClick={() => onDelete(item)} aria-label="delete" sx={{ ml: 1 }}>
                            <Delete />
                        </IconButton>
                    </Box>
                )}
                sx={{
                    borderRadius: 2,
                    mb: 1,
                    boxShadow: (theme) => theme.custom.boxShadow,
                    border: (theme) => theme.custom.border,
                    transition: "background 0.3s, box-shadow 0.3s",
                }}
            >
                <ListItemText
                    primary={item.name}
                    slotProps={{
                        primary: {
                            fontWeight: 500,
                        },
                    }}
                />
            </ListItem>

            {editOpen && (
                <RenameDialog
                    entityName={item.name}
                    label={labels.name ?? t("entities.groups.dialogs.name")}
                    onClose={() => setEditOpen(false)}
                    onSave={(name) => onEdit({ ...item, name })}
                />
            )}

            {assignOpen && showMembersButton && (
                <BulkMemberAssignDialog
                    key={item.id}
                    entityId={item.id}
                    entityName={item.name}
                    fetchMembersFn={fetchMembersFn}
                    assignMembersFn={assignMembersFn}
                    onClose={() => setAssignOpen(false)}
                />
            )}
        </>
    );
}

