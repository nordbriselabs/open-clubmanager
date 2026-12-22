import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';

import de from './de.json';
import en from './en.json';
import fr from './fr.json';
import { userpreference } from '../lib/preferences';

const resources = {
    de: { translation: de },
    en: { translation: en },
    fr: { translation: fr },
};

/** The language saved in the settings; German if there is none or the app does not know it. */
function savedLanguage(): string {
    const saved = userpreference.get('1', 'language');
    return typeof saved === 'string' && Object.keys(resources).includes(saved) ? saved : 'de';
}

i18n
    .use(initReactI18next)
    .init({
        resources,
        lng: savedLanguage(),
        fallbackLng: 'en',
        interpolation: {
            escapeValue: false,
        },
    });

export default i18n;
