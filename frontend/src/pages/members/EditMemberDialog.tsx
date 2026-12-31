import {
    Accordion, AccordionDetails, Alert, Box,
    AccordionSummary,
    Autocomplete,
    Button,
    Chip,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    Grid,
    MenuItem,
    TextField,
    Typography,
} from "@mui/material";
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import {useTranslation} from "react-i18next";
import React, {useEffect, useRef, useState} from "react";
import {Member, MemberSummary, Role, Group, ClubSection, Gender, genders, isGender, canEditData, canEditFinance} from "../../api/types";
import {fetchRoles} from "../../api/roles";
import {fetchGroups} from "../../api/groups";
import {fetchSections} from "../../api/sections";
import {fetchMember, isMemberChanged, replacedIbanMembers} from "../../api/members";
import {ReplaceIbansDialog} from "../../components/common/ReplaceIbansDialog";
import dayjs from "dayjs";
import "dayjs/locale/de";
import "dayjs/locale/fr";
import {DatePicker, LocalizationProvider} from "@mui/x-date-pickers";
import {AdapterDayjs} from "@mui/x-date-pickers/AdapterDayjs";
import {deDE, enUS, frFR} from "@mui/x-date-pickers/locales";
import {calendarDate} from "../../lib/calendarDate";
import {withoutBankData} from "../../api/memberBank";
import {withoutContactData} from "../../api/memberContact";
import {useBankPermission} from "../../hooks/useBankPermission";
import {useCollaboration, usePermission} from "../../context/CollaborationContext";
import {useRoleName} from "../../components/collaboration/common";
import {ContactHiddenHint} from "./ContactHiddenHint";
import {FamilySection, PayerExitWarning, useMemberHousehold} from "./FamilySection";
import {useAuth} from "../../context/AuthContext";
import {fetchSepaMandate, saveSepaMandate} from "../../api/sepa";
import {assignmentValue, FeeModel, fetchFeeAssignment, fetchFeeModels, saveFeeAssignment, toAssignment} from "../../api/feeModels";
import {FeeAssignmentSelect} from "../finance/FeeModels";
import {isAxiosError} from "axios";
import {FieldProblem, FieldProblems, keepsOldMandateDate, problemText, serverFieldProblems, validateMember} from "./memberValidation";

// Date picker texts (and with the dayjs locale the field format, e.g.
// DD.MM.YYYY) follow the UI language.
const pickerLocaleText = {
    de: deDE.components.MuiLocalizationProvider.defaultProps.localeText,
    en: enUS.components.MuiLocalizationProvider.defaultProps.localeText,
    fr: frFR.components.MuiLocalizationProvider.defaultProps.localeText,
};

function pickerLanguage(language: string | undefined): keyof typeof pickerLocaleText {
    const lang = (language ?? "de").slice(0, 2);
    return lang in pickerLocaleText ? lang as keyof typeof pickerLocaleText : "en";
}

// The accordion panel that shows a field, to open it when the field has a problem.
const panelOf: Partial<Record<keyof Member, string>> = {
    street: 'address', postalCode: 'address', city: 'address', state: 'address',
    accountHolder: 'bank', iban: 'bank', bic: 'bank', bankName: 'bank', sepaMandateDate: 'bank',
    entryDate: 'membership', exitDate: 'membership',
};

type Props = {
    member: Member;
    onClose: () => void;
    /**
     * Rejects when saving failed; the dialog then shows the error.
     * confirmedIbanMemberIds see updateMember.
     */
    onSave: (updated: Member, confirmedIbanMemberIds?: string[]) => Promise<void> | void;
    isNew?: boolean;
    /** Opens another member, for the links to family members. */
    onOpenMember?: (id: string) => void;
    /**
     * Opens the member again with its current state, for when it was changed in
     * the meantime. Rejects when it cannot be loaded.
     */
    onReload?: () => Promise<void>;
};

export function EditMemberDialog({member, onClose, onSave, isNew, onOpenMember, onReload}: Props) {
    const {t, i18n} = useTranslation();
    const language = pickerLanguage(i18n.language);
    // A gender synced from another device may be a value this version does not
    // know. The field shows "not stated". If the device may change master data,
    // a hint says so and saving sends "not stated"; otherwise saving sends the
    // stored value unchanged, which the server accepts.
    const unknownGender = member.gender != null && !isGender(member.gender);
    const [formData, setFormData] = useState<Member>({...member});
    const [saveError, setSaveError] = useState<string | null>(null);
    const [saving, setSaving] = useState(false);
    // The member was changed since it was opened, so saving was refused.
    // The text says what had been saved before that, see savedApart.
    const [changed, setChanged] = useState<false | 'nothingSaved' | 'mandateRefSaved' | 'feeModelSaved' | 'bothSaved'>(false);
    // What is saved on its own, before the member, and was saved since the
    // dialog was opened, also by an earlier attempt.
    const savedApart = useRef({mandateRef: false, feeModel: false});
    // Saving would replace the different IBANs of these household members and
    // waits for a confirmation.
    const [replacing, setReplacing] = useState<MemberSummary[] | null>(null);
    // The confirmation was cancelled after something had been saved apart.
    const [cancelled, setCancelled] = useState<false | 'mandateRefSaved' | 'feeModelSaved' | 'bothSaved'>(false);
    const [expandedPanel, setExpandedPanel] = useState<string | false>('personal');
    // Problems the server reported for the last save (400 VALIDATION_FAILED);
    // a field's entry is dropped as soon as it is edited.
    const [serverProblems, setServerProblems] = useState<FieldProblems>({});
    // Empty required fields are only marked after the first save attempt.
    const [submitted, setSubmitted] = useState(false);

    // In a collaboration club the device's role decides which member data is
    // shown and editable (UX F10): hidden areas are not rendered at all,
    // read-only areas are disabled. Logins without edit rights (canEditData)
    // see everything read-only.
    const {appRole} = useAuth();
    const editable = canEditData(appRole);
    const core = usePermission('membersCore');
    const contactPermission = usePermission('membersContact');
    // A member that came without contact or bank data stays without these fields
    // even if the rights change while the dialog is open: they would look empty
    // although there may be stored values. Bank data also needs the right account.
    const contact = member.contactDataHidden ? 'none' : contactPermission;
    const bankPermission = useBankPermission();
    const bank = member.bankDataHidden ? 'none' : bankPermission;
    const coreRO = !editable || core !== 'write';
    const contactRO = !editable || contact !== 'write';
    const bankRO = !editable || bank !== 'write';
    const canSave = !coreRO || !contactRO || !bankRO;
    const clientProblems = validateMember(formData, {
        core: !coreRO, contact: contact !== 'none' && !contactRO, bank: bank !== 'none' && !bankRO,
    });
    const problemOf = (key: keyof Member): FieldProblem | undefined => {
        const own = clientProblems[key];
        const live = own && own.code !== 'required' && own.code !== 'not_positive';
        return serverProblems[key] ?? (submitted || live ? own : undefined);
    };
    // error/helperText props for the input of a field.
    const check = (key: keyof Member) => {
        const problem = problemOf(key);
        return {error: !!problem, helperText: problem ? problemText(t, key, problem) : undefined};
    };
    // Only a hint: the date can be right, e.g. after a corrected typo in the IBAN.
    const oldMandateDate = !isNew && !bankRO && keepsOldMandateDate(member, formData);
    const mandateDateCheck = check("sepaMandateDate");
    const showProblems = (problems: FieldProblems) => {
        const first = Object.keys(problems)[0] as keyof Member | undefined;
        if (first) setExpandedPanel(panelOf[first] ?? 'personal');
        setSaveError(t("members.validation.summary"));
    };
    const {status} = useCollaboration();
    const roleName = useRoleName();
    const [allRoles, setAllRoles] = useState<Role[]>([]);
    const [allGroups, setAllGroups] = useState<Group[]>([]);
    const [allSections, setAllSections] = useState<ClubSection[]>([]);
    const household = useMemberHousehold(isNew ? '' : member.id);
    // The mandate reference has its own endpoint, so it can only be set on
    // members that already exist.
    const [mandateRef, setMandateRef] = useState<{ loaded?: string; value: string; error?: string }>({value: ''});
    // Likewise the fee model, which belongs to the finances: only roles that
    // manage finances change it.
    const finance = usePermission('finance');
    const feeRO = !canEditFinance(appRole) || finance !== 'write';
    const [feeModels, setFeeModels] = useState<FeeModel[]>([]);
    const [feeModel, setFeeModel] = useState<{ loaded?: string; value: string; error?: string }>({value: 'auto'});

    useEffect(() => {
        fetchRoles().then(setAllRoles);
        fetchGroups().then(setAllGroups);
        fetchSections().then(setAllSections);
    }, []);

    useEffect(() => {
        if (isNew || bank === 'none') return;
        fetchSepaMandate(member.id)
            .then((ref) => setMandateRef({loaded: ref ?? '', value: ref ?? ''}))
            .catch(() => undefined);
    }, [isNew, bank, member.id]);

    useEffect(() => {
        if (isNew || finance === 'none') return;
        Promise.all([fetchFeeModels(), fetchFeeAssignment(member.id)])
            .then(([models, assignment]) => {
                setFeeModels(models);
                const value = assignmentValue(assignment);
                setFeeModel({loaded: value, value});
            })
            .catch(() => undefined);
    }, [isNew, finance, member.id]);

    const feeModelEdited = !feeRO && feeModel.loaded !== undefined && feeModel.value !== feeModel.loaded;
    const mandateRefEdited = !bankRO && mandateRef.loaded !== undefined && mandateRef.value.trim() !== mandateRef.loaded;

    const saveFeeModel = async (): Promise<boolean> => {
        if (!feeModelEdited) return true;
        try {
            await saveFeeAssignment(member.id, toAssignment(feeModel.value));
            savedApart.current.feeModel = true;
            setFeeModel((prev) => ({...prev, loaded: feeModel.value}));
            return true;
        } catch {
            setFeeModel((prev) => ({...prev, error: t("members.feeModel.saveFailed")}));
            setExpandedPanel('membership');
            return false;
        }
    };

    const saveMandateRef = async (): Promise<boolean> => {
        if (!mandateRefEdited) return true;
        try {
            await saveSepaMandate(member.id, mandateRef.value.trim());
            savedApart.current.mandateRef = true;
            setMandateRef((prev) => ({...prev, loaded: mandateRef.value.trim()}));
            return true;
        } catch (e) {
            const code = isAxiosError(e) ? e.response?.data?.code : undefined;
            setMandateRef((prev) => ({...prev, error: t(code === 'MANDATE_REFERENCE_TAKEN'
                ? "members.mandateReference.taken" : "members.mandateReference.invalid")}));
            setExpandedPanel('bank');
            return false;
        }
    };

    const saveErrorMessage = (e: unknown): string => {
        if (isAxiosError(e)) {
            if (e.response?.status === 409) return t("members.saveErrors.duplicate");
            if (e.response?.data?.code === 'BANK_DATA_FORBIDDEN') return t("members.saveErrors.bankData");
            const message = e.response?.data?.error ?? e.message;
            return t("members.saveErrors.generic", {message});
        }
        return t("members.saveErrors.generic", {message: e instanceof Error ? e.message : String(e)});
    };

    // The text for what was saved apart; undefined for nothing.
    const savedApartKey = () => {
        const {mandateRef: ref, feeModel: fee} = savedApart.current;
        return ref && fee ? 'bothSaved' : ref ? 'mandateRefSaved' : fee ? 'feeModelSaved' : undefined;
    };
    const showChanged = () => setChanged(savedApartKey() ?? 'nothingSaved');

    const cancelReplacing = () => {
        setReplacing(null);
        setCancelled(savedApartKey() ?? false);
    };

    const save = async (confirmedIbanMemberIds?: string[]) => {
        setSaveError(null);
        setChanged(false);
        setReplacing(null);
        setCancelled(false);
        setSubmitted(true);
        if (Object.keys(clientProblems).length > 0) {
            showProblems(clientProblems);
            return;
        }
        // The mandate reference and the fee model are saved on their own, before
        // the member. Checked here first, so that they do not stay saved when the
        // member is refused.
        const savesMore = mandateRefEdited || feeModelEdited;
        setSaving(true);
        try {
            if (savesMore && (await fetchMember(member.id)).versionToken !== member.versionToken) {
                showChanged();
                return;
            }
            if (!await saveMandateRef()) return;
            if (!await saveFeeModel()) return;
            const payload = {
                ...formData,
                // An unknown gender the user left as it is becomes
                // "not stated" only where master data is writable.
                gender: unknownGender && !coreRO && formData.gender === member.gender
                    ? null : formData.gender,
                roleIds: formData.roles?.map(r => r.id),
                groupIds: formData.groups?.map(g => g.id),
                sectionIds: formData.sections?.map(s => s.id),
                entryDate: formData.entryDate || undefined,
                exitDate: formData.exitDate || undefined,
                birthday: formData.birthday || undefined,
                sepaMandateDate: formData.sepaMandateDate || undefined,
            };
            const readable = contact === 'none' ? withoutContactData(payload) : payload;
            await onSave((bank === 'none' ? withoutBankData(readable) : readable) as Member, confirmedIbanMemberIds);
        } catch (e) {
            const problems = serverFieldProblems(e);
            const replaced = replacedIbanMembers(e);
            if (problems) {
                setServerProblems(problems);
                showProblems(problems);
            } else if (replaced) {
                setReplacing(replaced);
            } else if (isMemberChanged(e)) {
                showChanged();
            } else {
                setSaveError(saveErrorMessage(e));
            }
        } finally {
            setSaving(false);
        }
    };

    const reload = async () => {
        setSaveError(null);
        try {
            await onReload?.();
        } catch {
            setSaveError(t("members.loadFailed"));
        }
    };

    const handleAccordionChange = (panel: string) => (_: React.SyntheticEvent, isExpanded: boolean) => {
        setExpandedPanel(isExpanded ? panel : false);
    };

    const handleChange = (key: keyof Member, value: unknown) => {
        setFormData((prev) => ({...prev, [key]: value}));
        setServerProblems((prev) => {
            const next = {...prev};
            delete next[key];
            return next;
        });
    };

    // The picker's day as it is sent to the API; undefined without a day.
    const sentDate = (date: dayjs.Dayjs | null) => calendarDate(date?.format("YYYY-MM-DD")) ?? undefined;
    // Reads the calendar day back; parsing the full UTC timestamp would show the previous day west of UTC.
    const pickedDay = (value?: string | Date) =>
        value ? dayjs(typeof value === "string" ? value.slice(0, 10) : value) : null;

    return (
        <LocalizationProvider dateAdapter={AdapterDayjs} adapterLocale={language}
                              localeText={pickerLocaleText[language]}>
            <Dialog open onClose={onClose} maxWidth="md" fullWidth>
                <DialogTitle>
                    {isNew ? t("members.dialogs.create.title") : t("members.dialogs.edit.title")}
                </DialogTitle>

                {/* Above the scrolling content, so that it is seen from everywhere in the form. */}
                {changed && (
                    <Alert severity="warning" sx={{mx: 3, mb: 1, flexShrink: 0}} action={
                        <Button color="inherit" size="small" onClick={reload}>{t("members.changed.reload")}</Button>
                    }>
                        {t(`members.changed.${changed}`)}{' '}
                        {t("members.changed.reloadHint")}
                    </Alert>
                )}
                {cancelled && (
                    <Alert severity="info" sx={{mx: 3, mb: 1, flexShrink: 0}} onClose={() => setCancelled(false)}>
                        {t(`members.replaceCancelled.${cancelled}`)}
                    </Alert>
                )}

                <DialogContent>
                    {saveError && <Alert severity="error" sx={{mb: 2}} onClose={() => setSaveError(null)}>{saveError}</Alert>}
                    <ContactHiddenHint/>
                    <Accordion defaultExpanded expanded={expandedPanel === 'personal'} onChange={handleAccordionChange('personal')}>
                        <AccordionSummary expandIcon={<ExpandMoreIcon/>}>
                            <Typography>{t("members.dialogs.sections.personal")}</Typography>
                        </AccordionSummary>
                        <AccordionDetails>
                            <Grid container spacing={2}>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth required type="number"
                                                                        label={t("members.table.header.number")}
                                                                        value={formData.number ?? ''}
                                                                        slotProps={{htmlInput: {min: 1, step: 1}}}
                                                                        {...check("number")}
                                                                        onChange={(e) => handleChange("number", e.target.value === '' ? undefined : Number(e.target.value))} disabled={coreRO}/></Grid>
                                {contact !== 'none' && <Grid size={{xs: 12, sm: 6}}><TextField fullWidth required
                                                                        label={t("members.table.header.email")}
                                                                        value={formData.email ?? ''}
                                                                        {...check("email")}
                                                                        onChange={(e) => handleChange("email", e.target.value)} disabled={contactRO}/></Grid>}
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth required
                                                                        label={t("members.table.header.firstName")}
                                                                        value={formData.firstName ?? ''}
                                                                        {...check("firstName")}
                                                                        onChange={(e) => handleChange("firstName", e.target.value)} disabled={coreRO}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth required
                                                                        label={t("members.table.header.lastName")}
                                                                        value={formData.lastName ?? ''}
                                                                        {...check("lastName")}
                                                                        onChange={(e) => handleChange("lastName", e.target.value)} disabled={coreRO}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}>
                                    <DatePicker sx={{xs: 12, sm: 6}}
                                                label={t("members.table.header.birthday")}
                                                value={pickedDay(formData.birthday)}
                                                onChange={(date) => handleChange("birthday", sentDate(date))}
                                                slotProps={{textField: check("birthday")}}
                                                disabled={coreRO}
                                    />
                                </Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth select
                                                                        label={t("members.table.header.gender")}
                                                                        value={isGender(formData.gender) ? formData.gender : ''}
                                                                        {...check("gender")}
                                                                        {...(unknownGender && !coreRO && !problemOf("gender") && !isGender(formData.gender)
                                                                            ? {helperText: t("members.gender.unknownHint")} : {})}
                                                                        onChange={(e) => handleChange("gender", e.target.value === '' ? null : e.target.value as Gender)}
                                                                        disabled={coreRO}>
                                    <MenuItem value="">{t("members.gender.none")}</MenuItem>
                                    {genders.map((g) => <MenuItem key={g} value={g}>{t(`members.gender.${g}`)}</MenuItem>)}
                                </TextField></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.comment")}
                                                                        value={formData.comment ?? ''}
                                                                        {...check("comment")}
                                                                        onChange={(e) => handleChange("comment", e.target.value)} disabled={coreRO}/></Grid>
                                {contact !== 'none' && <>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.phone")}
                                                                        value={formData.phone ?? ''}
                                                                        {...check("phone")}
                                                                        onChange={(e) => handleChange("phone", e.target.value)} disabled={contactRO}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.phoneMobile")}
                                                                        value={formData.phoneMobile ?? ''}
                                                                        {...check("phoneMobile")}
                                                                        onChange={(e) => handleChange("phoneMobile", e.target.value)} disabled={contactRO}/></Grid>
                                </>}
                            </Grid>
                        </AccordionDetails>
                    </Accordion>

                    {contact !== 'none' && <Accordion expanded={expandedPanel === 'address'} onChange={handleAccordionChange('address')}>
                        <AccordionSummary expandIcon={<ExpandMoreIcon/>} >
                            <Typography>{t("members.dialogs.sections.address")}</Typography>
                        </AccordionSummary>
                        <AccordionDetails>
                            <Box component="fieldset" disabled={contactRO} sx={{border: 0, p: 0, m: 0, minWidth: 0}}>
                            <Grid container spacing={2}>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.street")}
                                                                        value={formData.street ?? ''}
                                                                        {...check("street")}
                                                                        onChange={(e) => handleChange("street", e.target.value)}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.postalCode")}
                                                                        value={formData.postalCode ?? ''}
                                                                        {...check("postalCode")}
                                                                        onChange={(e) => handleChange("postalCode", e.target.value)}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth label={t("members.table.header.city")}
                                                                        value={formData.city ?? ''}
                                                                        {...check("city")}
                                                                        onChange={(e) => handleChange("city", e.target.value)}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.state")}
                                                                        value={formData.state ?? ''}
                                                                        {...check("state")}
                                                                        onChange={(e) => handleChange("state", e.target.value)}/></Grid>
                            </Grid>
                        </Box>
                        </AccordionDetails>
                    </Accordion>}

                    {bank !== 'none' && <Accordion expanded={expandedPanel === 'bank'} onChange={handleAccordionChange('bank')}>
                        <AccordionSummary expandIcon={<ExpandMoreIcon/>}>
                            <Typography>{t("members.dialogs.sections.bank")}</Typography>
                        </AccordionSummary>
                        <AccordionDetails>
                            {bank !== 'write' && <Typography variant="body2" color="text.secondary" sx={{mb: 1}}>{t("collaboration.readOnly", {role: roleName(status?.role)})}</Typography>}
                            <Box component="fieldset" disabled={bankRO} sx={{border: 0, p: 0, m: 0, minWidth: 0}}>
                            <Grid container spacing={2}>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.accountHolder")}
                                                                        value={formData.accountHolder ?? ''}
                                                                        {...check("accountHolder")}
                                                                        onChange={(e) => handleChange("accountHolder", e.target.value)}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth label={t("members.table.header.iban")}
                                                                        value={formData.iban ?? ''}
                                                                        {...check("iban")}
                                                                        onChange={(e) => handleChange("iban", e.target.value)}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth label={t("members.table.header.bic")}
                                                                        value={formData.bic ?? ''}
                                                                        {...check("bic")}
                                                                        onChange={(e) => handleChange("bic", e.target.value)}/></Grid>
                                <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.table.header.bankName")}
                                                                        value={formData.bankName ?? ''}
                                                                        {...check("bankName")}
                                                                        onChange={(e) => handleChange("bankName", e.target.value)}/></Grid>

                                <Grid size={{xs: 12, sm: 6}}>
                                    <DatePicker
                                        label={t("members.table.header.sepaMandateDate")}
                                        value={pickedDay(formData.sepaMandateDate)}
                                        onChange={(date) => handleChange("sepaMandateDate", sentDate(date))}
                                        slotProps={{textField: {
                                            ...mandateDateCheck,
                                            helperText: mandateDateCheck.helperText
                                                ?? (oldMandateDate ? t("members.oldMandateDate.field") : undefined),
                                        }}}
                                    />
                                </Grid>
                                {!isNew && <Grid size={{xs: 12, sm: 6}}><TextField fullWidth
                                                                        label={t("members.mandateReference.label")}
                                                                        value={mandateRef.value}
                                                                        error={!!mandateRef.error}
                                                                        helperText={mandateRef.error ?? t("members.mandateReference.help")}
                                                                        slotProps={{htmlInput: {maxLength: 35}}}
                                                                        onChange={(e) => setMandateRef((prev) => ({...prev, value: e.target.value, error: undefined}))}/></Grid>}
                            </Grid>
                        </Box>
                        </AccordionDetails>
                    </Accordion>}


                    <Accordion expanded={expandedPanel === 'membership'} onChange={handleAccordionChange('membership')}>
                        <AccordionSummary expandIcon={<ExpandMoreIcon/>}>
                            <Typography>{t("members.dialogs.sections.membership")}</Typography>
                        </AccordionSummary>
                        <AccordionDetails>
                            <Box component="fieldset" disabled={coreRO} sx={{border: 0, p: 0, m: 0, minWidth: 0}}>
                            <Grid container spacing={2}>
                                <DatePicker
                                    label={t("members.table.header.entryDate")}
                                    value={pickedDay(formData.entryDate)}
                                    onChange={(date) => handleChange("entryDate", sentDate(date))}
                                        slotProps={{textField: check("entryDate")}}
                                />
                                <DatePicker
                                    label={t("members.table.header.exitDate")}
                                    value={pickedDay(formData.exitDate)}
                                    onChange={(date) => handleChange("exitDate", sentDate(date))}
                                        slotProps={{textField: check("exitDate")}}
                                />
                            </Grid>
                        </Box>
                            {!isNew && feeModel.loaded !== undefined && (
                                <Box sx={{mt: 2, maxWidth: 360}}>
                                    <FeeAssignmentSelect models={feeModels} value={feeModel.value} disabled={feeRO}
                                                         label={t("members.feeModel.label")}
                                                         onChange={(value) => setFeeModel((prev) => ({...prev, value, error: undefined}))}/>
                                    <Typography variant="caption" color={feeModel.error ? "error" : "text.secondary"}>
                                        {feeModel.error ?? t("members.feeModel.help")}
                                    </Typography>
                                </Box>
                            )}
                            <PayerExitWarning memberId={member.id} exitDate={formData.exitDate} household={household}/>
                        </AccordionDetails>
                    </Accordion>

                    {!isNew && (core !== 'none' || contact !== 'none') && (
                        <Accordion expanded={expandedPanel === 'family'} onChange={handleAccordionChange('family')}>
                            <AccordionSummary expandIcon={<ExpandMoreIcon/>}>
                                <Typography>{t("members.dialogs.sections.family")}</Typography>
                            </AccordionSummary>
                            <AccordionDetails>
                                <FamilySection member={formData} household={household} onOpenMember={onOpenMember}/>
                            </AccordionDetails>
                        </Accordion>
                    )}


                    <Accordion expanded={expandedPanel === 'entities'} onChange={handleAccordionChange('entities')}>
                        <AccordionSummary expandIcon={<ExpandMoreIcon/>}>
                            <Typography>{t("members.dialogs.sections.entities")}</Typography>
                        </AccordionSummary>
                        <AccordionDetails>
                            <Box component="fieldset" disabled={coreRO} sx={{border: 0, p: 0, m: 0, minWidth: 0}}>
                            <Grid container spacing={2} sx={{mt: 3}}>
                                <Grid size={{xs: 12, sm: 6}}>
                                    <Autocomplete
                                        multiple
                                        options={allRoles}
                                        getOptionLabel={(option) => option.name}
                                        value={formData.roles}
                                        onChange={(_, value) => handleChange("roles", value)}
                                        renderInput={(params) => (
                                            <TextField {...params} label={t("members.table.header.roles")}/>
                                        )}
                                        renderValue={(value, getTagProps) =>
                                            value.map((option, index) => (
                                                <Chip label={option.name} {...getTagProps({index})} key={option.id}/>
                                            ))
                                        }
                                    />
                                </Grid>
                                <Grid size={{xs: 12, sm: 6}}>
                                    <Autocomplete
                                        multiple
                                        options={allGroups}
                                        getOptionLabel={(option) => option.name}
                                        value={formData.groups}
                                        onChange={(_, value) => handleChange("groups", value)}
                                        renderInput={(params) => (
                                            <TextField {...params} label={t("members.table.header.groups")}/>
                                        )}
                                        renderValue={(value, getTagProps) =>
                                            value.map((option, index) => (
                                                <Chip label={option.name} {...getTagProps({index})} key={option.id}/>
                                            ))
                                        }
                                    />
                                </Grid>
                                <Grid size={{xs: 12, sm: 6}}>
                                    <Autocomplete
                                        multiple
                                        options={allSections}
                                        getOptionLabel={(option) => option.name}
                                        value={formData.sections}
                                        onChange={(_, value) => handleChange("sections", value)}
                                        renderInput={(params) => (
                                            <TextField {...params} label={t("members.table.header.sections")}/>
                                        )}
                                        renderValue={(value, getTagProps) =>
                                            value.map((option, index) => (
                                                <Chip label={option.name} {...getTagProps({index})} key={option.id}/>
                                            ))
                                        }
                                    />
                                </Grid>
                            </Grid>
                        </Box>
                        </AccordionDetails>
                    </Accordion>

                </DialogContent>

                {/* Next to the save button, so that it is seen with any section open. */}
                {oldMandateDate && (
                    <Alert severity="warning" sx={{mx: 3, mt: 1, flexShrink: 0}}>
                        {t("members.oldMandateDate.dialog")}{' '}
                        {t("members.oldMandateDate.payer")}
                    </Alert>
                )}
                <DialogActions>
                    <Button onClick={onClose}>{t("buttons.abort")}</Button>
                    <Button
                        variant="contained"
                        disabled={!canSave || saving}
                        onClick={() => save()}
                    >
                        {t("buttons.save")}
                    </Button>
                </DialogActions>
            </Dialog>
            {replacing && (
                <ReplaceIbansDialog members={replacing} onCancel={cancelReplacing}
                                    onConfirm={() => save(replacing.map((m) => m.id))}/>
            )}
        </LocalizationProvider>
    );
}
