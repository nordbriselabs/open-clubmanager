import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
    Alert,
    Box,
    Button,
    CircularProgress,
    FormControl,
    FormControlLabel,
    FormLabel,
    Paper,
    Radio,
    RadioGroup,
    Stack,
    Switch,
    TextField,
    Typography,
} from '@mui/material';
import PrintOutlinedIcon from '@mui/icons-material/PrintOutlined';
import ArrowBackIcon from '@mui/icons-material/ArrowBack';
import PictureAsPdfOutlinedIcon from '@mui/icons-material/PictureAsPdfOutlined';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { isAxiosError } from 'axios';
import PageHeader from '../../components/common/PageHeader';
import { useAuth } from '../../context/AuthContext';
import { useNotification } from '../../context/NotificationContext';
import {
    deletePrintTemplateLogo,
    downloadPrintTemplateSample,
    getPrintTemplate,
    getPrintTemplateLogo,
    LOGO_ACCEPT,
    LOGO_ERROR_CODES,
    LOGO_MAX_BYTES,
    PRINT_CLUB_NAME_MAX_LENGTH,
    PRINT_FONTS,
    PRINT_FOOTER_MAX_LENGTH,
    PrintFont,
    PrintTemplate,
    PrintTemplateField,
    savePrintTemplate,
    uploadPrintTemplateLogo,
} from '../../api/printTemplate';

/** Accent colour offered when the user switches the accent on. */
const DEFAULT_ACCENT = '#1f4e79';

type FieldProblem = { code: string; limit?: number };
type FieldProblems = Partial<Record<PrintTemplateField, FieldProblem>>;

/** The field problems of a 400 VALIDATION_FAILED answer, or undefined for other errors. */
function serverFieldProblems(e: unknown): FieldProblems | undefined {
    if (!isAxiosError(e) || e.response?.status !== 400 || e.response.data?.code !== 'VALIDATION_FAILED') return undefined;
    const problems: FieldProblems = {};
    for (const f of (e.response.data.fields ?? []) as { field: string; code: string; limit?: number }[]) {
        problems[f.field as PrintTemplateField] = { code: f.code, limit: f.limit };
    }
    return problems;
}

/** The error code of a failed request, read from a JSON or a blob answer. */
async function errorCode(e: unknown): Promise<string | undefined> {
    if (!isAxiosError(e)) return undefined;
    const data: unknown = e.response?.data;
    if (data instanceof Blob) {
        try {
            const parsed = JSON.parse(await data.text());
            return typeof parsed?.code === 'string' ? parsed.code : undefined;
        } catch {
            return undefined;
        }
    }
    const code = (data as { code?: unknown } | undefined)?.code;
    return typeof code === 'string' ? code : undefined;
}

/** Reads the logo as a data: URL; the app's CSP allows data: images, not blob:. */
function toDataUrl(blob: Blob): Promise<string> {
    // The server always serves image/png; the type is set here again so that
    // nothing else is ever interpreted.
    const png = new Blob([blob], { type: 'image/png' });
    return new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => (typeof reader.result === 'string' ? resolve(reader.result) : reject(new Error('no data URL')));
        reader.onerror = () => reject(reader.error ?? new Error('read failed'));
        reader.readAsDataURL(png);
    });
}

/**
 * Settings page for the print template of the open database (ADR 0007):
 * logo, club name, accent colour, font, footer and page numbers of the PDFs.
 * Every role may look at it; only administrators may change it (the server
 * checks this too).
 */
export default function PrintTemplateSettings() {
    const { t, i18n } = useTranslation();
    const navigate = useNavigate();
    const { addNotification } = useNotification();
    const { appRole } = useAuth();
    const editable = appRole === 'ADMIN';

    const [template, setTemplate] = useState<PrintTemplate | null>(null);
    // Error state holds codes, translated when rendered, so that loading does
    // not depend on the language and a language switch keeps unsaved input.
    const [loadError, setLoadError] = useState<'LOGO_BUSY' | 'failed' | null>(null);
    const [clubName, setClubName] = useState('');
    const [footer, setFooter] = useState('');
    const [accentColor, setAccentColor] = useState<string | null>(null);
    const [font, setFont] = useState<PrintFont>('helvetica');
    const [pageNumbers, setPageNumbers] = useState(false);
    const [problems, setProblems] = useState<FieldProblems>({});
    const [saving, setSaving] = useState(false);
    const [sampleBusy, setSampleBusy] = useState(false);

    const [logoUrl, setLogoUrl] = useState<string | null>(null);
    const [logoBusy, setLogoBusy] = useState(false);
    /** Error code of the last logo action; '' stands for an unknown error. */
    const [logoError, setLogoError] = useState<string | null>(null);
    const fileInputRef = useRef<HTMLInputElement>(null);
    // Ignores logo answers that arrive after a newer one or after the page was left.
    const logoRequest = useRef(0);

    const logoErrorMessage = (code: string) => {
        return (LOGO_ERROR_CODES as readonly string[]).includes(code)
            ? t(`printTemplate.logo.errors.${code}`, { maxMb: LOGO_MAX_BYTES / (1024 * 1024) })
            : t('printTemplate.logo.errors.unknown');
    };

    /** Loads the logo for the preview, or clears it when there is none. */
    const showLogo = useCallback(async (status: PrintTemplate['logoStatus']) => {
        const request = ++logoRequest.current;
        if (status !== 'ok') {
            setLogoUrl(null);
            return;
        }
        try {
            const blob = await getPrintTemplateLogo();
            const url = blob ? await toDataUrl(blob) : null;
            if (request === logoRequest.current) setLogoUrl(url);
        } catch (e) {
            if (request !== logoRequest.current) return;
            setLogoUrl(null);
            setLogoError((await errorCode(e)) ?? '');
        }
    }, []);

    // Drops the preview when the page is left.
    useEffect(() => () => {
        logoRequest.current += 1;
    }, []);

    const applyFields = (tpl: PrintTemplate) => {
        setClubName(tpl.clubName);
        setFooter(tpl.footer);
        setAccentColor(tpl.accentColor);
        setFont(tpl.font);
        setPageNumbers(tpl.pageNumbers);
    };

    const load = useCallback(async () => {
        setLoadError(null);
        try {
            const tpl = await getPrintTemplate();
            setTemplate(tpl);
            applyFields(tpl);
            void showLogo(tpl.logoStatus);
        } catch (e) {
            setLoadError((await errorCode(e)) === 'LOGO_BUSY' ? 'LOGO_BUSY' : 'failed');
        }
    }, [showLogo]);

    // Loads once on mount; load is stable, so a language switch does not
    // reload and discard unsaved input.
    useEffect(() => {
        void load();
    }, [load]);

    const save = async () => {
        setSaving(true);
        setProblems({});
        try {
            const tpl = await savePrintTemplate({ clubName, footer, accentColor, font, pageNumbers });
            setTemplate(tpl);
            applyFields(tpl);
            addNotification(t('printTemplate.saved'));
        } catch (e) {
            const fieldProblems = serverFieldProblems(e);
            const code = fieldProblems ? undefined : await errorCode(e);
            if (fieldProblems) {
                setProblems(fieldProblems);
                addNotification(t('printTemplate.saveInvalid'));
            } else if (code === 'FORBIDDEN') {
                addNotification(t('printTemplate.adminOnly'));
            } else if (code === 'LOGO_BUSY') {
                // The server answers LOGO_BUSY only when reloading the template
                // after it was saved, so the input is stored; show the stored state.
                addNotification(t('printTemplate.logo.errors.LOGO_BUSY'));
                void load();
            } else {
                addNotification(t('printTemplate.saveFailed'));
            }
        } finally {
            setSaving(false);
        }
    };

    /** Keeps the unsaved fields of the form; only the logo part of the answer is taken. */
    const applyLogoAnswer = (tpl: PrintTemplate) => {
        setTemplate((current) => current
            ? { ...current, logoStatus: tpl.logoStatus, logoWidth: tpl.logoWidth, logoHeight: tpl.logoHeight, saved: tpl.saved }
            : tpl);
        void showLogo(tpl.logoStatus);
    };

    /** Takes the logo part of the stored template again, keeping unsaved fields. */
    const refreshLogo = async () => {
        try {
            applyLogoAnswer(await getPrintTemplate());
        } catch {
            // The error shown already asks to try again.
        }
    };

    const handleLogoFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
        const file = e.target.files?.[0];
        // Reset so that the same file can be chosen again after an error.
        if (fileInputRef.current) fileInputRef.current.value = '';
        if (!file) return;
        setLogoError(null);
        if (file.size > LOGO_MAX_BYTES) {
            // Refused here to spare the upload; the server checks it too.
            setLogoError('LOGO_TOO_LARGE');
            return;
        }
        setLogoBusy(true);
        try {
            applyLogoAnswer(await uploadPrintTemplateLogo(file));
            addNotification(t('printTemplate.logo.uploaded'));
        } catch (err) {
            const code = (await errorCode(err)) ?? '';
            setLogoError(code);
            // LOGO_BUSY may also come after the logo was stored, while the
            // template is reloaded; show what is stored now.
            if (code === 'LOGO_BUSY') await refreshLogo();
        } finally {
            setLogoBusy(false);
        }
    };

    const removeLogo = async () => {
        setLogoError(null);
        setLogoBusy(true);
        try {
            applyLogoAnswer(await deletePrintTemplateLogo());
            addNotification(t('printTemplate.logo.removed'));
        } catch (err) {
            setLogoError((await errorCode(err)) ?? '');
        } finally {
            setLogoBusy(false);
        }
    };

    /** Opens the sample page with the saved template, saved like a report. */
    const openSample = async () => {
        setSampleBusy(true);
        try {
            await downloadPrintTemplateSample(i18n.language);
        } catch (e) {
            addNotification((await errorCode(e)) === 'LOGO_BUSY'
                ? t('printTemplate.logo.errors.LOGO_BUSY')
                : t('printTemplate.sample.failed'));
        } finally {
            setSampleBusy(false);
        }
    };

    const helper = (field: PrintTemplateField, fallback?: string) => {
        const p = problems[field];
        if (!p) return fallback;
        return t(`printTemplate.problems.${p.code === 'too_long' ? 'tooLong' : p.code === 'required' ? 'required' : 'invalid'}`, { limit: p.limit });
    };

    const header = (
        <PageHeader
            title={t('printTemplate.title')}
            subtitle={t('printTemplate.subtitle')}
            icon={<PrintOutlinedIcon fontSize="small" />}
            actions={
                <Button startIcon={<ArrowBackIcon />} onClick={() => navigate('/settings')}>
                    {t('printTemplate.back')}
                </Button>
            }
        />
    );

    if (!template) {
        return (
            <Box sx={{ p: 4 }}>
                {header}
                {loadError
                    ? <Alert severity="error" action={<Button color="inherit" onClick={() => void load()}>{t('printTemplate.retry')}</Button>}>
                        {loadError === 'LOGO_BUSY' ? t('printTemplate.logo.errors.LOGO_BUSY') : t('printTemplate.loadFailed')}
                    </Alert>
                    : <CircularProgress />}
            </Box>
        );
    }

    const hasLogo = template.logoStatus !== 'none';
    // The sample page shows the saved template; unsaved input is not in it.
    const unsaved = clubName !== template.clubName || footer !== template.footer || accentColor !== template.accentColor
        || font !== template.font || pageNumbers !== template.pageNumbers;

    return (
        <Box sx={{ p: 4 }}>
            {header}

            <Stack spacing={2} sx={{ mb: 2 }}>
                {!editable && <Alert severity="info">{t('printTemplate.adminOnly')}</Alert>}
                {!template.saved && <Alert severity="info">{t('printTemplate.notSaved')}</Alert>}
                {template.invalidFields.length > 0 && (
                    <Alert severity="warning">
                        {t('printTemplate.invalidFields', {
                            fields: template.invalidFields.map((f) => t(`printTemplate.fields.${f}`)).join(', '),
                        })}
                    </Alert>
                )}
            </Stack>

            {/* ── Logo ───────────────────────────────────────────────────── */}
            <Typography variant="h6" sx={{ mb: 1 }}>{t('printTemplate.logo.title')}</Typography>
            <Paper sx={{ p: 3 }}>
                <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                    {t('printTemplate.logo.description', { maxMb: LOGO_MAX_BYTES / (1024 * 1024) })}
                </Typography>
                <Box sx={{ display: 'flex', alignItems: 'center', gap: 3, flexWrap: 'wrap' }}>
                    <Box
                        sx={{
                            width: 200, height: 80, display: 'flex', alignItems: 'center', justifyContent: 'center',
                            border: 1, borderColor: 'divider', borderRadius: 1, bgcolor: '#fff', overflow: 'hidden',
                        }}
                    >
                        {logoUrl
                            ? <img src={logoUrl} alt={t('printTemplate.logo.alt')} style={{ maxWidth: '100%', maxHeight: '100%' }} />
                            : <Typography variant="caption" color="text.secondary">
                                {template.logoStatus === 'invalid' ? t('printTemplate.logo.invalidShort') : t('printTemplate.logo.none')}
                            </Typography>}
                    </Box>
                    {template.logoStatus === 'ok' && template.logoWidth && template.logoHeight && (
                        <Typography variant="body2" color="text.secondary">
                            {t('printTemplate.logo.size', { width: template.logoWidth, height: template.logoHeight })}
                        </Typography>
                    )}
                </Box>
                {template.logoStatus === 'invalid' && (
                    <Alert severity="warning" sx={{ mt: 2 }}>{t('printTemplate.logo.invalid')}</Alert>
                )}
                {logoError !== null && <Alert severity="error" sx={{ mt: 2 }} onClose={() => setLogoError(null)}>{logoErrorMessage(logoError)}</Alert>}
                {editable && (
                    <Box sx={{ mt: 2, display: 'flex', gap: 2, flexWrap: 'wrap' }}>
                        <input
                            ref={fileInputRef}
                            type="file"
                            accept={LOGO_ACCEPT}
                            style={{ display: 'none' }}
                            onChange={handleLogoFile}
                            aria-label={t('printTemplate.logo.choose')}
                        />
                        <Button
                            variant="outlined"
                            onClick={() => fileInputRef.current?.click()}
                            disabled={logoBusy}
                            startIcon={logoBusy ? <CircularProgress size={16} /> : undefined}
                        >
                            {hasLogo ? t('printTemplate.logo.replace') : t('printTemplate.logo.choose')}
                        </Button>
                        {hasLogo && (
                            <Button color="error" onClick={removeLogo} disabled={logoBusy}>
                                {t('printTemplate.logo.remove')}
                            </Button>
                        )}
                    </Box>
                )}
            </Paper>

            {/* ── Texts and look ────────────────────────────────────────── */}
            <Typography variant="h6" sx={{ mt: 4, mb: 1 }}>{t('printTemplate.layout')}</Typography>
            <Paper sx={{ p: 3 }}>
                <Stack spacing={3}>
                    <TextField
                        fullWidth
                        label={t('printTemplate.fields.clubName')}
                        value={clubName}
                        onChange={(e) => setClubName(e.target.value)}
                        disabled={!editable}
                        error={!!problems.clubName}
                        helperText={helper('clubName', t('printTemplate.clubNameHelp'))}
                        slotProps={{ htmlInput: { maxLength: PRINT_CLUB_NAME_MAX_LENGTH } }}
                    />
                    <TextField
                        fullWidth
                        label={t('printTemplate.fields.footer')}
                        value={footer}
                        onChange={(e) => setFooter(e.target.value)}
                        disabled={!editable}
                        error={!!problems.footer}
                        helperText={helper('footer', t('printTemplate.footerHelp'))}
                        slotProps={{ htmlInput: { maxLength: PRINT_FOOTER_MAX_LENGTH } }}
                    />

                    <Box>
                        <FormControlLabel
                            control={
                                <Switch
                                    checked={accentColor !== null}
                                    onChange={(e) => setAccentColor(e.target.checked ? (template.accentColor ?? DEFAULT_ACCENT) : null)}
                                    disabled={!editable}
                                />
                            }
                            label={t('printTemplate.accentEnabled')}
                        />
                        {accentColor !== null && (
                            <Box sx={{ display: 'flex', alignItems: 'center', gap: 2, mt: 1 }}>
                                <TextField
                                    type="color"
                                    label={t('printTemplate.fields.accentColor')}
                                    value={accentColor}
                                    onChange={(e) => setAccentColor(e.target.value.toLowerCase())}
                                    disabled={!editable}
                                    error={!!problems.accentColor}
                                    sx={{ width: 160 }}
                                />
                                <Typography variant="body2" sx={{ fontFamily: 'monospace' }}>{accentColor}</Typography>
                            </Box>
                        )}
                        <Typography variant="body2" color={problems.accentColor ? 'error' : 'text.secondary'} sx={{ mt: 1 }}>
                            {helper('accentColor', t('printTemplate.accentHelp'))}
                        </Typography>
                    </Box>

                    <FormControl disabled={!editable}>
                        <FormLabel id="print-template-font">{t('printTemplate.fields.font')}</FormLabel>
                        <RadioGroup
                            row
                            aria-labelledby="print-template-font"
                            value={font}
                            onChange={(e) => setFont(e.target.value as PrintFont)}
                        >
                            {PRINT_FONTS.map((f) => (
                                <FormControlLabel
                                    key={f}
                                    value={f}
                                    control={<Radio />}
                                    label={<span style={{ fontFamily: f === 'times' ? 'Times New Roman, Times, serif' : 'Helvetica, Arial, sans-serif' }}>{t(`printTemplate.fonts.${f}`)}</span>}
                                />
                            ))}
                        </RadioGroup>
                    </FormControl>

                    {/* Wrapped so that Stack's spacing keeps the label's own negative margin. */}
                    <Box>
                        <FormControlLabel
                            control={<Switch checked={pageNumbers} onChange={(e) => setPageNumbers(e.target.checked)} disabled={!editable} />}
                            label={t('printTemplate.fields.pageNumbers')}
                        />
                    </Box>
                </Stack>
            </Paper>

            {editable && (
                <Button
                    variant="contained"
                    sx={{ mt: 2 }}
                    onClick={save}
                    disabled={saving}
                    startIcon={saving ? <CircularProgress size={16} /> : undefined}
                >
                    {t('buttons.save')}
                </Button>
            )}

            {/* ── Sample page ───────────────────────────────────────────── */}
            <Typography variant="h6" sx={{ mt: 4, mb: 1 }}>{t('printTemplate.sample.title')}</Typography>
            <Paper sx={{ p: 3 }}>
                <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                    {t('printTemplate.sample.description')}
                </Typography>
                {unsaved && <Alert severity="info" sx={{ mb: 2 }}>{t('printTemplate.sample.unsaved')}</Alert>}
                <Button
                    variant="outlined"
                    onClick={openSample}
                    disabled={sampleBusy}
                    startIcon={sampleBusy ? <CircularProgress size={16} /> : <PictureAsPdfOutlinedIcon />}
                >
                    {t('printTemplate.sample.button')}
                </Button>
            </Paper>
        </Box>
    );
}
