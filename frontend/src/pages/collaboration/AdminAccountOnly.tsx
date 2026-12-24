import React from 'react';
import { Alert, Button } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { useCollaboration } from '../../context/CollaborationContext';
import { useIsAdminAccount, useLockedText } from '../../hooks/useCollaborationAccess';
import WizardFrame from './WizardFrame';

/**
 * Shows children to administrators, and to other accounts why the server refuses what the page does. While the device
 * keys are locked it refuses it to administrators too: then the page says who has to log in first.
 */
export default function AdminAccountOnly({ children }: { children: React.ReactElement }) {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const { status } = useCollaboration();
    const adminAccount = useIsAdminAccount();
    const lockedText = useLockedText();
    if (adminAccount && !status?.locked) return children;
    return (
        <WizardFrame title={t('collaboration.title')}>
            <Alert severity={adminAccount ? 'warning' : 'info'} action={
                <Button color="inherit" onClick={() => navigate('/collaboration')}>{t('collaboration.join.toSettings')}</Button>
            }>
                {adminAccount ? lockedText : t('collaboration.errors.ADMIN_ACCOUNT_REQUIRED')}
            </Alert>
        </WizardFrame>
    );
}
