import { Alert, Button } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { Loaded } from '../../hooks/useLoad';

/** Says that data of useLoad could not be loaded and offers to try again; shows nothing otherwise. */
export default function LoadError({ loaded, message }: { loaded: Loaded<unknown>; message: string }) {
    const { t } = useTranslation();
    if (loaded.status !== 'failed') return null;
    return (
        <Alert severity="error" action={
            <Button color="inherit" size="small" sx={{ whiteSpace: 'nowrap' }} onClick={loaded.retry}>{t('buttons.retry')}</Button>
        }>
            {message}
        </Alert>
    );
}
