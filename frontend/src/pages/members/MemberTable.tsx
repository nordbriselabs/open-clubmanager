import {Backdrop, Box, CircularProgress, IconButton, Tooltip, Typography} from "@mui/material";
import {useTranslation} from "react-i18next";
import React, {useCallback, useEffect, useMemo, useRef, useState} from "react";
import {ClubSection, Group, Member, Role, canEditData} from "../../api/types";
import {useAuth} from "../../context/AuthContext";
import {usePermission} from "../../context/CollaborationContext";
import {Delete, FileDownload, FileUpload} from "@mui/icons-material";
import DataExportButton from "./DataExportButton";
import {EditMemberDialog} from "./EditMemberDialog";
import EditIcon from '@mui/icons-material/Edit';
import {createMember, deleteMembers, fetchMember, fetchMembers, isMemberChanged, isMemberData, replacedIbanMembers, updateMember} from "../../api/members";
import {fetchRoles, createRole} from "../../api/roles";
import {fetchGroups, createGroup} from "../../api/groups";
import {fetchSections, createSection} from "../../api/sections";
import {useUserPreference} from "../../hooks/useUserPreference";
import {DateRenderer, DefaultRenderer, GenderRenderer, MemberContainingNamedArtifactRenderer} from "./renderer";
import {DeletingMemberDialog} from "./DeletingMemberDialog";
import {ExportMembersDialog} from "./ExportMembersDialog";
import ImportMembersWizard, {ImportMatchField} from "./ImportMembersWizard";
import {useTheme} from '@mui/material/styles';
import {
    DataGrid,
    GridColDef,
    GridColumnVisibilityModel,
    GridRowSelectionModel,
    type GridRenderCellParams,
} from "@mui/x-data-grid";
import {selectedFromModel} from "./selection";
import {isAxiosError} from "axios";
import {useNotification} from "../../context/NotificationContext";
import {importGender, keepsOldMandateDate, problemText, serverFieldProblems} from "./memberValidation";


type MemberTableProps = {
    members: Member[];
    onMemberUpdated: (newMember: Member) => void;
    onMembersDeleted: (deletedMember: Member[]) => void;
    /** Called after members were saved, which can change other members too. */
    onSaved: () => void;
    /** Opens the edit dialog of this member (deep link), then calls onOpened. */
    openMemberId?: string | null;
    onOpened?: () => void;
};

/** The fields shown as columns: those of the first member, without the marks for the app. */
const columnKeys = (members: Member[]) =>
    (Object.keys(members[0] ?? {}) as (keyof Member)[]).filter(isMemberData);

function getImportMatchValue(member: Partial<Member>, matchField: ImportMatchField): string | null {
    const value = member[matchField];

    if (typeof value === 'string') {
        const trimmed = value.trim();
        return trimmed ? trimmed.toLowerCase() : null;
    }

    if (typeof value === 'number') {
        return String(value);
    }

    return null;
}

export default function MemberTable({members, onMemberUpdated, onMembersDeleted, onSaved, openMemberId, onOpened}: MemberTableProps) {
    const {t} = useTranslation();
    const {appRole} = useAuth();
    const canEdit = canEditData(appRole) && usePermission('membersCore') === 'write';
    // Every opening has its own number, so that opening the same member again
    // starts a new dialog with its current state.
    const [editing, setEditing] = useState<{ member: Member; opening: number } | null>(null);
    const lastOpening = useRef(0);
    const [exportOpened, setExportOpened] = useState<boolean>(false);
    const [deletingMembers, setDeletingMembers] = useState<Member[] | null>(null);
    const [selectedMembers, setSelectedMembers] = useState<Member[] | null>(null);
    const {getPreference, setPreference} = useUserPreference();
    const {addNotification} = useNotification();
    const [importWizardOpen, setImportWizardOpen] = useState(false);
    const [importInProgress, setImportInProgress] = useState(false);
    const [importProgress, setImportProgress] = useState(0);
    const [columnVisibility, setColumnVisibility] = useState<GridColumnVisibilityModel>({});

    const keys = useMemo(() => columnKeys(members), [members]);
    const theme = useTheme();

    // Opens a member with its current state: the list can be out of date, e.g.
    // after a synchronization. Rejects when it cannot be loaded.
    const loadAndOpen = useCallback(async (id: string) => {
        const opening = ++lastOpening.current;
        const member = await fetchMember(id);
        if (opening === lastOpening.current) setEditing({member, opening});
    }, []);

    const openMember = useCallback((id: string) => {
        loadAndOpen(id).catch(() => addNotification(t("members.loadFailed")));
    }, [loadAndOpen, addNotification, t]);

    const closeDialog = (opening: number) => {
        lastOpening.current++; // drops a member that is still being loaded
        setEditing((current) => current?.opening === opening ? null : current);
    };

    useEffect(() => {
        if (!openMemberId) return;
        openMember(openMemberId);
        onOpened?.();
    }, [openMemberId, openMember, onOpened]);

    const columnDefs: GridColDef[] = useMemo(() => {
        const getCellRenderer = (key: keyof Member) => {
            switch (key) {
                case "entryDate":
                case "exitDate":
                case "birthday":
                    return DateRenderer;
                case "gender":
                    return GenderRenderer;
                case "roles":
                case "groups":
                case "sections":
                    return MemberContainingNamedArtifactRenderer;
                default:
                    return DefaultRenderer;
            }
        };

        return keys.map((key) => ({
            field: key,
            headerName: t("members.table.header." + key),
            flex: 1,
            minWidth: 150,
            sortable: true,
            renderCell: (params: GridRenderCellParams) => {
                const Renderer = getCellRenderer(key);
                return <Renderer value={params.value} row={params.row} />;
            }
        }));
    }, [keys, t]);


    useEffect(() => {
        if (!keys.length) return;
        getPreference("memberTableColumns").then((stored) => {
            // The internal UUID is hidden by default but can be shown via the column menu.
            const shownByDefault = new Set<keyof Member>(keys.filter((k) => k !== "id").slice(0, 10));
            const fallback = Object.fromEntries(keys.map((k) => [k, shownByDefault.has(k)]));
            const merged = { ...fallback, ...(stored || {}) };
            setColumnVisibility(merged);
        });
    }, [getPreference, keys]);

    const handleSelectionChanged = (selectionModel: GridRowSelectionModel) => {
        const selected = selectedFromModel(members, selectionModel);

        setSelectedMembers(selected.length ? selected : null);
    };

    const handleColumnToggle = (visibilityModel: GridColumnVisibilityModel) => {
        setColumnVisibility(visibilityModel);
        setPreference("memberTableColumns", visibilityModel);
    };

    const handleEditMember = () => {
        if (selectedMembers?.length === 1) {
            openMember(selectedMembers[0].id);
        }
    }

    const handleDeleteMembers = () => {
        setDeletingMembers(selectedMembers);
    }

    const handleExport = () => {
        setExportOpened(true);
    }

    const handleSaveEdit = async (updated: Member, opening: number, confirmedIbanMemberIds?: string[]) => {
        const updatedMember = await updateMember(updated, confirmedIbanMemberIds);
        onMemberUpdated(updatedMember);
        closeDialog(opening);
        onSaved();
    };

    async function resolveEntityIds<T extends { id: string; name: string }>(
        value: T[] | string | undefined,
        existingList: T[],
        createFn: (data: { name: string }) => Promise<T>
    ): Promise<string[]> {
        if (value === undefined || value === null) return [];

        if (typeof value === 'string') {
            const names = value.split(',').map((s) => s.trim()).filter(Boolean);
            const ids: string[] = [];
            for (const name of names) {
                const found = existingList.find((e) => e.name === name);
                if (found) {
                    ids.push(found.id);
                } else {
                    const created = await createFn({ name });
                    ids.push(created.id);
                    existingList.push(created);
                }
            }
            return ids;
        }

        if (Array.isArray(value)) {
            return value.map((e) => e.id);
        }

        return [];
    }

    const importErrorReason = (e: unknown): string => {
        const problems = serverFieldProblems(e);
        if (problems) {
            return Object.entries(problems).map(([field, problem]) => `${field}: ${problemText(t, field, problem!)}`).join("; ");
        }
        if (isMemberChanged(e)) return t("members.saveErrors.changedImport");
        // The names stay out: the message remains in the notifications.
        if (replacedIbanMembers(e)) return t("members.saveErrors.replacesIbansImport");
        if (isAxiosError(e)) {
            if (e.response?.status === 409) return t("members.saveErrors.duplicate");
            if (e.response?.data?.code === "BANK_DATA_FORBIDDEN") return t("members.saveErrors.bankData");
            return e.response?.data?.error ?? e.message;
        }
        return e instanceof Error ? e.message : String(e);
    };

    async function upsertImportedMembers(imported: Member[], matchField: ImportMatchField) {
        // The list on the page can be filtered by the search, or loaded while
        // the e-mail addresses were hidden. Existing members would then not be
        // recognized and added again.
        let current: Member[];
        try {
            current = await fetchMembers();
            if (matchField === "email" && current.some((member) => member.contactDataHidden)) {
                throw new Error(t("members.dialogs.import.emailHidden"));
            }
        } catch (e) {
            addNotification(t("members.dialogs.import.aborted", {reason: importErrorReason(e)}));
            return;
        }
        const existingMap = new Map(
            current
                .map((member) => {
                    const key = getImportMatchValue(member, matchField);
                    return key ? [key, member] as const : null;
                })
                .filter((entry): entry is readonly [string, Member] => entry !== null)
        );
        setImportInProgress(true);
        let i = 0;
        const max = imported.length;

        const [allRoles, allGroups, allSections] = await Promise.all([
            fetchRoles(),
            fetchGroups(),
            fetchSections(),
        ]);

        const rolesList = [...allRoles] as { id: string; name: string }[];
        const groupsList = [...allGroups] as { id: string; name: string }[];
        const sectionsList = [...allSections] as { id: string; name: string }[];

        // A row the server refuses (e.g. an invalid IBAN, #193) is skipped and
        // reported; the other rows are still imported.
        const failures: string[] = [];
        // Rows that were saved with a new IBAN and the previous mandate date.
        const oldMandateDates: number[] = [];
        for (const row of imported) {
            const matchValue = getImportMatchValue(row, matchField);
            const progress = Math.round((i / max) * 100);
            setImportProgress(progress);
            i++;
            try {
                // The file may spell the gender w/m/d, f/m/d or as a word (#292).
                const member = {...row};
                if (row.gender !== undefined) {
                    const gender = importGender(row.gender);
                    if (gender === undefined) {
                        throw new Error(`${t("members.table.header.gender")}: ${problemText(t, "gender", {code: "invalid"})}`);
                    }
                    member.gender = gender;
                }
                const roleIds = await resolveEntityIds(
                    member.roles as unknown as { id: string; name: string }[] | string | undefined,
                    rolesList,
                    (data) => createRole(data as unknown as Omit<Role, 'id'>)
                );
                const groupIds = await resolveEntityIds(
                    member.groups as unknown as { id: string; name: string }[] | string | undefined,
                    groupsList,
                    (data) => createGroup(data as unknown as Omit<Group, 'id'>)
                );
                const sectionIds = await resolveEntityIds(
                    member.sections as unknown as { id: string; name: string }[] | string | undefined,
                    sectionsList,
                    (data) => createSection(data as unknown as Omit<ClubSection, 'id'>)
                );

                if (matchValue && existingMap.has(matchValue)) {
                    // Columns that are not mapped keep the value the member has
                    // now, not the one of the list or of an earlier row: a
                    // household shares address and bank details.
                    const beforeImport = existingMap.get(matchValue)!;
                    const existing = await fetchMember(beforeImport.id);
                    if (getImportMatchValue(existing, matchField) !== matchValue) {
                        throw new Error(t("members.saveErrors.changedImport"));
                    }
                    // When a field is not mapped (undefined), preserve the existing associations
                    const mergedRoleIds = member.roles !== undefined ? roleIds : (existing.roles?.map(r => r.id) || []);
                    const mergedGroupIds = member.groups !== undefined ? groupIds : (existing.groups?.map(g => g.id) || []);
                    const mergedSectionIds = member.sections !== undefined ? sectionIds : (existing.sections?.map(s => s.id) || []);
                    const updated = {
                        ...existing,
                        ...member,
                        id: existing.id,
                        roleIds: mergedRoleIds,
                        groupIds: mergedGroupIds,
                        sectionIds: mergedSectionIds,
                    };
                    const saved = await updateMember(updated as Member);
                    // Not compared with existing: an earlier row may have given
                    // the new IBAN to this member of the same household.
                    if (keepsOldMandateDate(beforeImport, saved)) oldMandateDates.push(i + 1);
                    existingMap.set(matchValue, saved);
                    onMemberUpdated(saved);
                } else {
                    const payload = { ...member, roleIds, groupIds, sectionIds };
                    const saved = await createMember(payload as unknown as Omit<Member, 'id'>);
                    if (matchValue) {
                        existingMap.set(matchValue, saved);
                    }
                    onMemberUpdated(saved);
                }
            } catch (e) {
                failures.push(t("members.dialogs.import.errorRow", {row: i + 1, reason: importErrorReason(e)}));
            }
        }
        setImportProgress(100);
        setImportInProgress(false);
        onSaved();
        if (failures.length > 0) {
            addNotification(t("members.dialogs.import.errors", {count: failures.length, total: max, rows: failures.join(", ")}));
        }
        if (oldMandateDates.length > 0) {
            addNotification(`${t("members.oldMandateDate.import", {rows: oldMandateDates.join(", ")})} ${t("members.oldMandateDate.payer")}`);
        }
    }

    const agGridThemeClass =
        theme.palette.mode === 'dark'
            ? 'ag-theme-clubmanager-dark'
            : 'ag-theme-clubmanager-light';

    return (
        <Box sx={{height: "calc(100vh - 300px)", width: "100%"}}>


            <Box display="flex" justifyContent="space-between" alignItems="center" mb={1}>
                <Typography variant="body1">{t("members.table.description")}</Typography>

                <Box display="flex" justifyContent="end">
                    <Tooltip title={t("tooltips.edit")}>
                        <IconButton onClick={handleEditMember} disabled={selectedMembers?.length !== 1} color={"primary"}>
                            <EditIcon/>
                        </IconButton>
                    </Tooltip>
                    {canEdit && <Tooltip title={t("tooltips.delete")}>
                        <IconButton onClick={handleDeleteMembers} disabled={!selectedMembers?.length} color="primary">
                            <Delete/>
                        </IconButton>
                    </Tooltip>}
                    <DataExportButton member={selectedMembers?.length === 1 ? selectedMembers[0] : null}/>
                    <Tooltip title={t("tooltips.export")}>
                        <IconButton onClick={handleExport} color={"primary"}>
                            <FileDownload/>
                        </IconButton>
                    </Tooltip>
                    {canEdit && <Tooltip title={t("tooltips.import")}>
                        <IconButton onClick={() => setImportWizardOpen(true)} color={"primary"}>
                            <FileUpload/>
                        </IconButton>
                    </Tooltip>}

                    {importWizardOpen && (
                        <ImportMembersWizard
                            onClose={() => setImportWizardOpen(false)}
                            onImport={async (imported: Member[], matchField: ImportMatchField) => {
                                setImportWizardOpen(false);
                                await upsertImportedMembers(imported, matchField);
                            }}
                        />
                    )}
                </Box>
            </Box>
            <Box sx={{height: "calc(100vh - 300px)", width: "100%", overflowX: "auto"}}>
                <div style={{minWidth: "1000px", height: "100%"}} className={agGridThemeClass}>

                    <DataGrid
                        autoHeight
                        rows={members}
                        columns={columnDefs.map((col) => ({
                            ...col,
                            sortable: true,
                            filterable: true,
                            minWidth: 150,
                        }))}
                        columnVisibilityModel={columnVisibility}
                        pageSizeOptions={[5, 10, 25]}
                        onRowSelectionModelChange={(selectionModel: GridRowSelectionModel) => {
                            handleSelectionChanged(selectionModel);
                        }}
                        onColumnVisibilityModelChange={(visibilityModel: GridColumnVisibilityModel) => {
                            handleColumnToggle(visibilityModel)
                        }}
                        // "Select all" must give an `include` model of the visible rows. An
                        // `exclude` model made without a filter keeps filtered-out rows selected
                        // when a filter is applied later, so Delete would hit them too.
                        disableRowSelectionExcludeModel
                        checkboxSelection />

                </div>
            </Box>
            {editing && (
                <EditMemberDialog
                    key={editing.opening}
                    member={editing.member}
                    onOpenMember={openMember}
                    onReload={() => loadAndOpen(editing.member.id)}
                    onClose={() => closeDialog(editing.opening)}
                    onSave={(updated, confirmed) => handleSaveEdit(updated, editing.opening, confirmed)}
                />
            )}
            {deletingMembers && (
                <DeletingMemberDialog
                    members={deletingMembers!}
                    onClose={() => setDeletingMembers(null)}
                    onDelete={(deleted: Member[]) => {
                        deleteMembers(deleted!).then(() => {
                            onMembersDeleted(deleted!);
                            setDeletingMembers(null)
                        })
                    }}/>
            )}
            {exportOpened && (
                <ExportMembersDialog members={members} onClose={() => setExportOpened(false)}/>
            )}
            <Backdrop
                sx={{
                    color: '#fff',
                    zIndex: (theme) => theme.zIndex.drawer + 1
                }}
                open={importInProgress}
            >
                <Box textAlign="center">
                    <CircularProgress color="inherit"/>
                    <Typography sx={{mt: 2}}>{t("members.table.importInProgress")} ({importProgress}%)</Typography>
                </Box>
            </Backdrop>
        </Box>
    );
}
