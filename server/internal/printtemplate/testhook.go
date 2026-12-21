package printtemplate

import "time"

// SetWaitLimitForTesting shortens the bound a caller waits for the logo slot
// and returns a function that restores it. Only tests of other packages call
// it (e.g. to see LOGO_BUSY at the HTTP level without waiting ten seconds),
// before any goroutine of the test uses the slot; production code never
// changes the bound.
func SetWaitLimitForTesting(d time.Duration) (restore func()) {
	old := logoWaitLimit
	logoWaitLimit = d
	return func() { logoWaitLimit = old }
}
