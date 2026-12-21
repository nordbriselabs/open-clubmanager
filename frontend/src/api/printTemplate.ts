import api from './api';
import { saveReportFile } from './reports';

/**
 * Print template of the open club database (ADR 0007): logo, club name,
 * accent colour, font, footer and page numbers of the PDFs. It is stored in
 * the database, not synchronised; only ADMIN may change it.
 */

export type PrintFont = 'helvetica' | 'times';
export const PRINT_FONTS: PrintFont[] = ['helvetica', 'times'];

export type LogoStatus = 'none' | 'ok' | 'invalid';

export type PrintTemplateField = 'clubName' | 'footer' | 'accentColor' | 'font' | 'pageNumbers';

export interface PrintTemplate {
    clubName: string;
    accentColor: string | null;
    font: PrintFont;
    footer: string;
    pageNumbers: boolean;
    logoStatus: LogoStatus;
    logoWidth: number | null;
    logoHeight: number | null;
    /** False while this database has no template; the values are the defaults. */
    saved: boolean;
    /** Stored values that failed their checks and are left out of PDFs. */
    invalidFields: PrintTemplateField[];
    updatedAt: string | null;
}

export interface PrintTemplateInput {
    clubName: string;
    accentColor: string | null;
    font: PrintFont;
    footer: string;
    pageNumbers: boolean;
}

/** Limits checked by the server too (ADR 0007 section 2). */
export const PRINT_CLUB_NAME_MAX_LENGTH = 120;
export const PRINT_FOOTER_MAX_LENGTH = 200;
/** Largest logo file the server accepts (1 MiB). */
export const LOGO_MAX_BYTES = 1024 * 1024;
/** File types offered in the file picker; the server checks the content. */
export const LOGO_ACCEPT = 'image/png,image/jpeg,.png,.jpg,.jpeg';

/** Error codes of the logo endpoints that have their own message. */
export const LOGO_ERROR_CODES = [
    'LOGO_TOO_LARGE', 'LOGO_UNSUPPORTED_FORMAT', 'LOGO_TOO_MANY_PIXELS', 'LOGO_INVALID', 'LOGO_BUSY', 'FORBIDDEN',
] as const;

export async function getPrintTemplate(): Promise<PrintTemplate> {
    const res = await api.get<PrintTemplate>('/print-template');
    return res.data;
}

export async function savePrintTemplate(input: PrintTemplateInput): Promise<PrintTemplate> {
    const res = await api.put<PrintTemplate>('/print-template', input);
    return res.data;
}

/**
 * The stored logo as a blob, or null when there is none or it is invalid
 * (404). The caller reads it as a data:image/png URL for an <img> only
 * (ADR 0007 section 8).
 */
export async function getPrintTemplateLogo(): Promise<Blob | null> {
    const res = await api.get<Blob>('/print-template/logo', {
        responseType: 'blob',
        validateStatus: (status) => status === 200 || status === 404,
    });
    return res.status === 200 ? res.data : null;
}

/** Uploads a PNG or JPEG file as raw body; the server re-encodes it. */
export async function uploadPrintTemplateLogo(file: File): Promise<PrintTemplate> {
    const res = await api.put<PrintTemplate>('/print-template/logo', file, {
        headers: { 'Content-Type': 'application/octet-stream' },
    });
    return res.data;
}

export async function deletePrintTemplateLogo(): Promise<PrintTemplate> {
    const res = await api.delete<PrintTemplate>('/print-template/logo');
    return res.data;
}

/**
 * Downloads a sample page with the saved template as PDF, in the app's
 * language, and saves it the same way as the reports. It holds only
 * placeholder text.
 */
export async function downloadPrintTemplateSample(lang: string): Promise<void> {
    const res = await api.get('/print-template/sample.pdf', { responseType: 'blob', headers: { 'Accept-Language': lang } });
    saveReportFile(res.data, 'print-template-sample', 'pdf');
}
