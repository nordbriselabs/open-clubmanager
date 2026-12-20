package collab

import (
	"errors"
	"fmt"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

func TestJoinSyncErrors(t *testing.T) {
	if err := joinSyncErrors(nil, nil, nil); err != nil {
		t.Fatalf("no errors: %v", err)
	}
	disk := errors.New("disk full")
	if err := joinSyncErrors(nil, disk, nil); err != disk {
		t.Fatalf("one error: %v", err)
	}

	// The same message from several steps is shown once; every error stays
	// reachable for errors.Is and errors.As.
	jf := &club.JoinFailedError{}
	wrapped := fmt.Errorf("wrapped: %w", club.ErrSyncBlocked)
	err := joinSyncErrors(club.ErrSyncBlocked, disk, wrapped, club.ErrSyncBlocked, jf, nil)
	want := club.ErrSyncBlocked.Error() + "\n" + disk.Error() + "\n" + wrapped.Error() + "\n" + jf.Error()
	if err == nil || err.Error() != want {
		t.Fatalf("message %q, want %q", err, want)
	}
	if !errors.Is(err, club.ErrSyncBlocked) || !errors.Is(err, disk) {
		t.Fatalf("errors.Is lost an error: %v", err)
	}
	var got *club.JoinFailedError
	if !errors.As(err, &got) || got != jf {
		t.Fatalf("errors.As lost the join failure: %v", err)
	}

	// Two different errors with the same message: both stay reachable.
	other := errors.New(disk.Error())
	err = joinSyncErrors(disk, other)
	if err.Error() != disk.Error() || !errors.Is(err, disk) || !errors.Is(err, other) {
		t.Fatalf("same message, other error: %q", err)
	}
}
