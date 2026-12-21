package engine

// applyPurges is the gate for applying purges (docs/sync-protocol.md §15.3,
// ADR 0004 section 2.1). It is the one switch that turns application on.
//
// ADR 0004 drops the receiver-side check "the member has left" only because
// every purge is made visible on every device: the list of purged rows and
// the warning for admins (#371, #372, #373, #374). Until that has shipped,
// purges are not applied:
//
//   - A segment with a valid purge op waits, as a segment of a newer schema
//     does (§13.2 rule 10): it is neither applied nor quarantined, and the
//     stream resumes once an app with the gate open is installed.
//   - A snapshot that holds purge marks or pending purges is not used.
//
// Invalid purges (allowlist, form, set, no rw on admin) are refused as
// before: the stream is quarantined. Validation, the allowlist, the storage
// of marks, the refusal of local writes to erased values and the removal of
// traces stay active, so that lifting the gate changes nothing else.
//
// The PR that ships #371–#374 sets this to true. #375 and #376 must land
// before or together with it.
//
// It is a variable, not a constant, only so that the tests of this package
// can run application end to end; no production code assigns it.
var applyPurges = false

// PurgesApplied reports whether this app applies received purges
// (applyPurges). While it does not, a device in a club must not write purge
// ops either: every other device of the same version would stop at the
// segment that carries them, and with it at every later change of this
// device in that scope.
func PurgesApplied() bool { return applyPurges }
