package store

import "time"

// dateInput is a date of an input with its JSON name for error messages.
type dateInput struct {
	field string
	value *time.Time
}

// checkDates returns a ValidationError for the dates readTime would not
// accept: a time with an offset can be valid JSON and still lie outside the
// years 0 to 9999 in UTC, as which it is stored.
func checkDates(dates ...dateInput) error {
	var invalid []FieldError
	for _, d := range dates {
		if d.value != nil && !readableYear(d.value.UTC()) {
			invalid = append(invalid, FieldError{Field: d.field, Code: CodeInvalid})
		}
	}
	if len(invalid) > 0 {
		return &ValidationError{Fields: invalid}
	}
	return nil
}

// dropStandIn removes the mandatory date column col from an update when value
// is the year 1, which parseTime delivers for a stored date it cannot read.
// Coming back with a save it is not a new date, so the stored one stays, also
// when another device has sent a readable one in the meantime.
func dropStandIn(set row, col string, value time.Time) {
	if value.IsZero() {
		delete(set, col)
	}
}

// keepStoredDates applies keepUnreadableDates to the optional date columns
// cols in set, an update of the live row of table whose column key equals id.
func keepStoredDates(w *writer, table, key, id string, set row, cols ...string) error {
	stored, err := liveRow(w, table, key, id, cols...)
	if err != nil {
		return err
	}
	keepUnreadableDates(set, stored, cols...)
	return nil
}
