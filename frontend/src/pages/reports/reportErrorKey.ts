import { isAxiosError } from 'axios';

// reportErrorKey maps the server's answer to a message; the server checks the
// role and the data areas again, so a 403 can happen despite the UI.
export function reportErrorKey(e: unknown): string {
    const status = isAxiosError(e) ? e.response?.status : undefined;
    switch (status) {
        case 403: return 'reports.forbidden';
        case 400: return 'reports.badRequest';
        default: return 'reports.exportFailed';
    }
}
