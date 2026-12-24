import {Button, CircularProgress, IconButton, InputAdornment, TextField, Typography} from "@mui/material";
import Box from "@mui/material/Box";
import {useTranslation} from "react-i18next";
import MemberTable from "./MemberTable";
import {Member, canEditData} from "../../api/types";
import {useAuth} from "../../context/AuthContext";
import {usePermission} from "../../context/CollaborationContext";
import {Add, Clear, MailOutline, ManageAccounts} from "@mui/icons-material";
import {useCallback, useEffect, useRef, useState} from "react";
import {Link as RouterLink, useSearchParams} from "react-router-dom";
import {EditMemberDialog} from "./EditMemberDialog";
import {createMember, deleteMembers, fetchMembers, isMemberData} from "../../api/members";
import {withoutBankData} from "../../api/memberBank";
import {useBankPermission} from "../../hooks/useBankPermission";
import {useNotification} from "../../context/NotificationContext";
import PageHeader from "../../components/common/PageHeader";

export function createEmptyMember(number = 1): Member {
    return {
        id: "",
        email: "",
        number,
        firstName: "",
        lastName: "",
        birthday: undefined,
        phone: "",
        phoneMobile: "",
        comment: "",
        entryDate: undefined,
        exitDate: undefined,
        street: "",
        postalCode: "",
        city: "",
        state: "",
        accountHolder: "",
        iban: "",
        bic: "",
        bankName: "",
        sepaMandateDate: undefined,
        roles: [],
        groups: [],
        sections: []
    };
}


export default function Members() {
    const {t} = useTranslation();
    const [members, setMembers] = useState<Member[]>([]);
    const [loading, setLoading] = useState<boolean>(true);
    const [error, setError] = useState<string | null>(null);
    const [search, setSearch] = useState("");
    const [newMemberDialogOpen, setNewMemberDialogOpen] = useState(false);
    const { addNotification } = useNotification();
    const [params, setParams] = useSearchParams();
    const [openMemberId, setOpenMemberId] = useState<string | null>(null);
    const {appRole} = useAuth();
    const corePermission = usePermission('membersCore');
    const contactPermission = usePermission('membersContact');
    const canBank = useBankPermission() !== 'none';
    const canEdit = canEditData(appRole) && corePermission === 'write';
    // Same check as the mail page: the list needs core and contact data.
    const canMail = corePermission !== 'none' && contactPermission !== 'none';

    // Deep links: ?new=1 opens the dialog, ?q= prefills the search (command
    // palette), ?edit=<id> opens a member (household page).
    useEffect(() => {
        const q = params.get("q");
        const wantsNew = params.get("new") === "1";
        const edit = params.get("edit");
        if (q !== null) setSearch(q);
        if (wantsNew && canEdit) setNewMemberDialogOpen(true);
        if (edit) setOpenMemberId(edit);
        if (q !== null || wantsNew || edit) setParams({}, {replace: true});
    }, [params, setParams, canEdit]);



    const clearOpenMember = useCallback(() => setOpenMemberId(null), []);

    // Members loaded before the login lost the right to bank data still have it.
    const shown = canBank ? members : members.map(withoutBankData);
    const filtered = shown.filter((member) =>
        Object.entries(member ?? {}).some(([key, value]) => {
            if (!isMemberData(key)) return false;
            if (Array.isArray(value)) {
                return value.some((v) =>
                    typeof v.name === "string" &&
                    v.name.toLowerCase().includes(search.trim().toLowerCase())
                );
            }
            return String(value ?? "").toLowerCase().includes(search.trim().toLowerCase());
        })
    );

    const handleMemberUpdated = (updated: Member) => {
        // Match by id: members without an e-mail would otherwise all match.
        setMembers(prev => prev.some(m => m.id === updated.id)
            ? prev.map(m => m.id === updated.id ? updated : m)
            : [...prev, updated]);
    };

    const handleMemberDeleted = (deleted: Member[]) => {
        for(const m of deleted) {
            setMembers((prevMembers) =>
                prevMembers.filter((member) => member.id !== m.id)
            );
        }
    }

    // Loads the list. When it is loaded again before the answer is there, only
    // the last answer counts.
    const lastLoad = useRef(0);
    const load = useCallback(async (onError: (e: unknown) => void) => {
        const id = ++lastLoad.current;
        try {
            const list = await fetchMembers();
            if (id !== lastLoad.current) return;
            setMembers(list);
        } catch (e) {
            if (id !== lastLoad.current) return;
            onError(e);
        }
        setLoading(false);
    }, []);

    // Loads again when the login gets or loses the right to bank data: the
    // server answers with or without it.
    useEffect(() => {
        load((e) => setError(e instanceof Error ? e.message : String(e)));
    }, [canBank, load]);

    // A save can change other members too: a household shares address and bank
    // details.
    const reloadAfterSave = () => {
        load(() => addNotification(t("members.reloadFailed")));
    };

    // Automatic member deletion, by logins that may delete members
    useEffect(() => {
        if (!canEdit) return;
        const now = new Date();

        setMembers((prev) => {
            const stillActive: Member[] = [];

            for (const member of prev) {
                const expired =
                    member.exitDate && new Date(member.exitDate) < now;

                if (expired) {
                    deleteMembers([member]).then( ()=> {
                        addNotification(
                            `${member.firstName} ${member.lastName} ${t('members.automatedDeletionNotice')}`
                        );
                    });

                } else {
                    stillActive.push(member);
                }
            }

            return stillActive;
        });
    }, [t, addNotification, members.length, canEdit]);

    // Errors propagate to the dialog, which shows them.
    const handleMemberCreated = async (member: Member) => {
        const created = await createMember(member);
        handleMemberUpdated(created);
        setNewMemberDialogOpen(false);
        reloadAfterSave();
    };

    const nextMemberNumber = members.reduce((max, m) => Math.max(max, m.number ?? 0), 0) + 1;

    if (loading) return <CircularProgress/>;
    if (error) return <Typography color="error">{error}</Typography>;

    return (
        <Box p={3}>
            <PageHeader
                title={t("members.title")}
                icon={<ManageAccounts fontSize="small" />}
                actions={<>
                    {canMail && (
                        <Button variant="outlined" startIcon={<MailOutline/>} component={RouterLink} to="/members/mail">
                            {t("members.mail.open")}
                        </Button>
                    )}
                    {canEdit && (
                        <Button variant="contained" startIcon={<Add/>} onClick={() => setNewMemberDialogOpen(true)}>
                            {t("members.create")}
                        </Button>
                    )}
                </>}
            />
            <Box display="flex" justifyContent="flex-start" alignItems="center" mb={2}>
                <TextField
                    label={t("members.search")}
                    variant="outlined"
                    size="small"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    slotProps={{
                        input: {
                            endAdornment: search && (
                                <InputAdornment position="end">
                                    <IconButton
                                        onClick={() => setSearch("")}
                                        aria-label="clear"
                                        size="small"
                                    >
                                        <Clear fontSize="small"/>
                                    </IconButton>
                                </InputAdornment>
                            ),
                        }
                    }}
                />
            </Box>
            <MemberTable members={filtered} onMemberUpdated={handleMemberUpdated} onMembersDeleted={handleMemberDeleted}
                         onSaved={reloadAfterSave}
                         openMemberId={openMemberId} onOpened={clearOpenMember}/>
            {newMemberDialogOpen && (
                <EditMemberDialog
                    member={createEmptyMember(nextMemberNumber)}
                    isNew
                    onClose={() => setNewMemberDialogOpen(false)}
                    onSave={handleMemberCreated}
                />
            )}
        </Box>

    )
}
