package checkpoint

import (
	"encoding/binary"
	"errors"
	"testing"
)

// TestParseFrameLimits checks the body_len limits at their edges: the frame
// layer accepts exactly MaxBody and MaxDoneBody and nothing above.
func TestParseFrameLimits(t *testing.T) {
	for _, c := range []struct {
		magic string
		max   uint32
	}{{Magic, MaxBody}, {DoneMagic, MaxDoneBody}} {
		for _, n := range []uint32{1, c.max, c.max + 1} {
			raw := make([]byte, prefixLen+int(n)+sigLen)
			copy(raw, c.magic)
			binary.BigEndian.PutUint32(raw[4:8], n)
			f, err := parseFrame(raw, c.magic, c.max)
			if n > c.max {
				if !errors.Is(err, ErrFraming) {
					t.Errorf("%s body_len %d: %v", c.magic, n, err)
				}
				continue
			}
			if err != nil || len(f.body) != int(n) || len(f.sig) != sigLen || len(f.signed) != prefixLen+int(n) {
				t.Errorf("%s body_len %d: %v", c.magic, n, err)
			}
		}
	}
	if MaxDoneSize > MaxDoneFileSize || MaxPlaintext > MaxFileSize {
		t.Fatal("frame limits exceed the file size limits")
	}
}
