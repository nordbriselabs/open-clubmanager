import React from 'react';
import { Alert, Button } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { useAuth } from '../../context/AuthContext';
import WizardFrame from './WizardFrame';

/** Shows children to administrators, and to other accounts why the server refuses what the page does. */
export default function AdminAccountOnly({ children }: { children: React.ReactElement }) {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { appRole } = useAuth();
    if (appRole === 'ADMIN') return children;
    return (
        <WizardFrame title={t('collaboration.title')}>
            <Alert severity="info" action={
                <Button color="inherit" onClick={() => navigate('/collaboration')}>{t('collaboration.join.toSettings')}</Button>
            }>
                {t('collaboration.errors.ADMIN_ACCOUNT_REQUIRED')}
            </Alert>
        </WizardFrame>
    );
}
