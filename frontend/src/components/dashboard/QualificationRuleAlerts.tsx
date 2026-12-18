import { useEffect, useState } from 'react';
import { Box, ButtonBase, Paper, Typography } from '@mui/material';
import WarningAmberOutlined from '@mui/icons-material/WarningAmberOutlined';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { fetchQualificationRules, QualificationRule } from '../../api/qualifications';

const SHOWN = 5;

/** Dashboard warning for groups without a member holding a required valid qualification; hidden when none or not permitted. */
export default function QualificationRuleAlerts() {
    const { t } = useTranslation();
    const navigate = useNavigate();
    const [list, setList] = useState<QualificationRule[]>([]);

    useEffect(() => {
        fetchQualificationRules()
            .then((all) => setList(all.filter((r) => r.status !== 'met')))
            .catch(() => setList([]));
    }, []);

    if (list.length === 0) return null;

    return (
        <Box component="section" sx={{ mt: { xs: 4, sm: 5 } }}>
            <Typography variant="h6" component="h2" sx={{ mb: 1.5 }}>{t('qualifications.dashboard.rulesTitle')}</Typography>
            <Paper variant="outlined" sx={{ borderRadius: 3.5, p: 1 }}>
                {list.slice(0, SHOWN).map((r) => (
                    <Box key={r.id} sx={{ display: 'flex', alignItems: 'center', gap: 1.5, px: 1.5, py: 1 }}>
                        <WarningAmberOutlined color="error" fontSize="small" />
                        <Typography sx={{ flexGrow: 1, fontWeight: 600 }}>
                            {t(`qualifications.rules.unmet.${r.status}`, { group: r.group.name, type: r.type.name })}
                        </Typography>
                    </Box>
                ))}
                <ButtonBase onClick={() => navigate('/qualifications')} sx={{ px: 1.5, py: 1, color: 'primary.main', fontWeight: 600 }}>
                    {t('qualifications.dashboard.all', { count: list.length })}
                </ButtonBase>
            </Paper>
        </Box>
    );
}
