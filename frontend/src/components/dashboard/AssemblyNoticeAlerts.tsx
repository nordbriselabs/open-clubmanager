import { useEffect, useState } from 'react';
import { Box, ButtonBase, Paper, Typography } from '@mui/material';
import WarningAmberOutlined from '@mui/icons-material/WarningAmberOutlined';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Assembly, fetchAssemblies, formatDeadline } from '../../api/assemblies';

/** Dashboard warning for general meetings whose period of notice can no longer be kept; hidden when none or not permitted. */
export default function AssemblyNoticeAlerts() {
    const { t, i18n } = useTranslation();
    const navigate = useNavigate();
    const [list, setList] = useState<Assembly[]>([]);

    useEffect(() => {
        fetchAssemblies()
            .then((all) => setList(all.filter((a) => a.noticeShort)))
            .catch(() => setList([]));
    }, []);

    if (list.length === 0) return null;

    return (
        <Box component="section" sx={{ mt: { xs: 4, sm: 5 } }}>
            <Typography variant="h6" component="h2" sx={{ mb: 1.5 }}>{t('assemblies.dashboard.title')}</Typography>
            <Paper variant="outlined" sx={{ borderRadius: 3.5, p: 1 }}>
                {list.map((a) => (
                    <ButtonBase key={a.eventId} onClick={() => navigate(`/assemblies?event=${encodeURIComponent(a.eventId)}`)}
                                sx={{ display: 'flex', width: '100%', justifyContent: 'flex-start', textAlign: 'left', alignItems: 'center', gap: 1.5, px: 1.5, py: 1, borderRadius: 2 }}>
                        <WarningAmberOutlined color="warning" fontSize="small" />
                        <Box sx={{ flexGrow: 1, minWidth: 0 }}>
                            <Typography sx={{ fontWeight: 600 }}>
                                {`${a.title} (${new Date(a.start).toLocaleDateString(i18n.language)})`}
                            </Typography>
                            <Typography variant="body2" color="text.secondary">
                                {t('assemblies.noticeShort', { count: a.noticeDays, deadline: formatDeadline(a, i18n.language) })}
                            </Typography>
                        </Box>
                    </ButtonBase>
                ))}
            </Paper>
        </Box>
    );
}
