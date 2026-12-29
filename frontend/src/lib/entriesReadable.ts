/**
 * Whether the browser can read every entry below root. It is asked when saving
 * and not kept in state: React fires no onChange while the value stays ''.
 * The first unreadable field gets the focus and shows its message, see
 * CheckedTextField.
 */
export function entriesReadable(root: HTMLElement | null): boolean {
    const unreadable = Array.from(root?.querySelectorAll('input') ?? []).filter((input) => input.validity.badInput);
    // Fires "invalid" on the field.
    unreadable.forEach((input) => input.checkValidity());
    unreadable[0]?.focus();
    return unreadable.length === 0;
}
