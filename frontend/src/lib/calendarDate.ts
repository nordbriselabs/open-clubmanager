/**
 * The API value of a calendar day picked in a dialog (YYYY-MM-DD): UTC midnight
 * of that day, or null without a day. The API refuses the bare day, and
 * toISOString() on local midnight would send the previous day for Berlin.
 */
export const calendarDate = (day?: string | null): string | null => (day ? `${day}T00:00:00.000Z` : null);
