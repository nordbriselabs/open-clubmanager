package hlc

import "testing"

// FuzzParse checks that every timestamp Parse accepts has exactly one
// encoding, the one String writes (issue #383). HLC values appear in segment
// and snapshot headers, ops and snapshot file names. Without -fuzz, go test
// runs only the seeds; to fuzz:
//
//	go test ./internal/sync/hlc/ -run NONE -fuzz FuzzParse -fuzztime 1m
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"019a00060000-0000", "ffffffffffff-ffff", "000000000000-0000", "019A00060000-0000",
		"019a00060000-000", "019a00060000_0000", "+19a00060000-0000", "",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ts, err := Parse(s)
		if err != nil {
			return
		}
		if got := ts.String(); got != s {
			t.Fatalf("Parse(%q) = %+v, which is written as %q", s, ts, got)
		}
	})
}
