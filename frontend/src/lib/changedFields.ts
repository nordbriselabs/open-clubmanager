/**
 * The fields of form that differ from loaded, the row an edit dialog started
 * with. Only these are sent: any other field may have changed since the row was
 * loaded, for example by a sync, and would be set back to the old value.
 *
 * A cleared field is part of the result with the value the form gives it, null
 * for optional dates and numbers. A field without a value counts as unchanged
 * whether it is missing, null or ''. The fields in days are compared by their
 * calendar day, which is all the dialogs show of them.
 */
export function changedFields<T extends object>(loaded: T, form: T, days: readonly (keyof T)[] = []): Partial<T> {
    const changed: Partial<T> = {};
    for (const field of Object.keys(form) as (keyof T)[]) {
        const comparable = (row: T) => {
            const value = row[field] ?? '';
            return days.includes(field) ? String(value).slice(0, 10) : value;
        };
        if (comparable(loaded) !== comparable(form)) changed[field] = form[field];
    }
    return changed;
}
