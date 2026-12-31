import { FocusEvent, InvalidEvent, KeyboardEvent, useState } from 'react';
import { TextField, TextFieldProps } from '@mui/material';
import { useTranslation } from 'react-i18next';

type InputElement = HTMLInputElement | HTMLTextAreaElement;

/**
 * A date or number field that says so when its entry cannot be read. The
 * browser reports such an entry ("31.02.", "12e") with the value '', like an
 * empty field, so the dialog also has to ask entriesReadable() before it saves.
 */
export default function CheckedTextField({ error, helperText, slotProps, ...props }: TextFieldProps) {
    const { t } = useTranslation();
    const [flagged, setFlagged] = useState(false);
    // A field with a value (0 is one) was read, also when the calendar popup filled it.
    const unreadable = flagged && (props.value ?? '') === '';
    const check = (e: FocusEvent<InputElement> | InvalidEvent<InputElement>) => setFlagged(e.currentTarget.validity.badInput);
    // While typing, a message only goes away. A half-typed date is no mistake yet.
    const clear = (e: KeyboardEvent<InputElement>) => {
        if (!e.currentTarget.validity.badInput) setFlagged(false);
    };

    const passed = slotProps?.htmlInput;
    return (
        <TextField
            {...props}
            error={unreadable || error}
            helperText={unreadable ? t('inputs.unreadable') : helperText}
            slotProps={{
                ...slotProps,
                // The checks run in addition to what the caller passed.
                htmlInput: (ownerState) => {
                    const own = typeof passed === 'function' ? passed(ownerState) : passed;
                    return {
                        ...own,
                        onBlur: (e: FocusEvent<HTMLInputElement>) => { check(e); own?.onBlur?.(e); },
                        onInvalid: (e: InvalidEvent<HTMLInputElement>) => { check(e); own?.onInvalid?.(e); },
                        onKeyUp: (e: KeyboardEvent<HTMLInputElement>) => { clear(e); own?.onKeyUp?.(e); },
                    };
                },
            }}
        />
    );
}
