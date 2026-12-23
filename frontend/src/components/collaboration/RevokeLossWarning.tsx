import React from 'react';
import { Alert, Box, Button, Typography } from '@mui/material';
import { useTranslation } from 'react-i18next';
import { Area, AREAS, ClubDevice, ClubRole, SCOPE_AREAS } from '../../api/collaboration';
import { useRoleName } from './common';

// Section "Was the role already reduced earlier?" of the user guide (German and English only).
const GUIDE = {
    de: 'https://nordbriselabs.github.io/open-clubmanager/zusammenarbeit/personen-geraete/#wurde-die-rolle-fruher-schon-verkleinert',
    en: 'https://nordbriselabs.github.io/open-clubmanager/en/zusammenarbeit/personen-geraete/#was-the-role-already-reduced-earlier',
};

/** Names of data areas as the API lists them; one this app does not know shows its id. */
export function useScopeNames(): (scopes: string[]) => string {
    const { t } = useTranslation();
    return (scopes) => scopes.map((s) => (SCOPE_AREAS[s] ? t(`collaboration.areas.${SCOPE_AREAS[s]}`) : s)).join(', ');
}

const writeAreas = (role?: ClubRole): Area[] => AREAS.filter((a) => role?.permissions[a] === 'write');

/** The areas a device can change now or could change earlier (`lostScopes`); undefined for one this app does not know. */
const everWritten = (device: ClubDevice, lostScopes: string[], roles: ClubRole[]): (Area | undefined)[] =>
    [...writeAreas(roles.find((r) => r.id === device.role)), ...lostScopes.map((s) => SCOPE_AREAS[s])];

/** The roles that let a device change all it can change now and all it could change earlier (`lostScopes`). */
export function coveringRoles(device: ClubDevice, lostScopes: string[], roles: ClubRole[]): ClubRole[] {
    const needed = everWritten(device, lostScopes, roles);
    return roles.filter((r) => needed.every((a) => a && r.permissions[a] === 'write'));
}

/**
 * The covering role with as few further rights as possible: the device gets the keys for all the role may see.
 * A role that manages the club is the last choice. Undefined if there is none.
 */
function coveringRole(device: ClubDevice, lostScopes: string[], roles: ClubRole[]): ClubRole | undefined {
    const cost = (r: ClubRole) => writeAreas(r).length + (r.permissions.admin === 'write' ? AREAS.length : 0);
    return coveringRoles(device, lostScopes, roles).sort((a, b) => cost(a) - cost(b))[0];
}

/** Removing the device loses its earlier changes in `lostScopes`: what that means and how to keep them. */
export default function RevokeLossWarning(props: {
    device: ClubDevice;
    deviceLabel: string;
    lostScopes: string[];
    roles: ClubRole[];
    onRestoreRole: (role: ClubRole) => void;
}) {
    const { device, deviceLabel, lostScopes, roles, onRestoreRole } = props;
    const { t, i18n } = useTranslation();
    const roleName = useRoleName();
    const scopeNames = useScopeNames();
    const role = coveringRole(device, lostScopes, roles);
    const admin = role?.permissions.admin === 'write';
    // What it prepared for the role does not count (ADR 0011), but its former rights did until now.
    const written = everWritten(device, lostScopes, roles);
    const text = {
        device: deviceLabel, name: device.person, role: roleName(role?.id), areas: scopeNames(lostScopes),
        writes: AREAS.filter((a) => written.includes(a)).map((a) => t(`collaboration.areas.${a}`)).join(', '),
    };
    const steps = ['lastSync', 'folder', 'sync', admin ? 'roleAdmin' : 'role', 'remove', ...(admin ? ['kit'] : []), 'check', 'share'];

    return (
        <>
            <Alert severity="error">
                <Typography variant="body2" sx={{ fontWeight: 600 }}>{t('collaboration.loss.what', text)}</Typography>
                <Typography variant="body2" sx={{ mt: 0.5 }}>{t('collaboration.loss.unsure', text)}</Typography>
            </Alert>
            <Alert severity="warning">
                {role && (
                    <>
                        <Typography variant="body2" sx={{ fontWeight: 600 }}>{t('collaboration.loss.safeTitle')}</Typography>
                        <Box component="ol" sx={{ m: 0, mt: 0.5, pl: 3 }}>
                            {steps.map((s) => <li key={s}><Typography variant="body2">{t(`collaboration.loss.step.${s}`, text)}</Typography></li>)}
                        </Box>
                    </>
                )}
                {/* Without the list of roles nothing can be said about them. */}
                {!role && roles.length > 0 && <Typography variant="body2">{t('collaboration.loss.noRole', text)}</Typography>}
                <Box sx={{ display: 'flex', gap: 1, flexWrap: 'wrap', mt: 1 }}>
                    {role && <Button size="small" variant="outlined" color="inherit" onClick={() => onRestoreRole(role)}>{t('collaboration.loss.toRole')}</Button>}
                    <Button size="small" color="inherit" href={i18n.language.startsWith('de') ? GUIDE.de : GUIDE.en} target="_blank" rel="noreferrer">
                        {t('collaboration.loss.guide')}
                    </Button>
                </Box>
            </Alert>
        </>
    );
}
