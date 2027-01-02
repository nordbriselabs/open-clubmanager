package engine

import (
	"context"
	"errors"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// readError marks an error of the folder: a file that is there, or a listing, could
// not be read now, for example because access to a network drive is denied. Its text
// and what errors.Is and errors.As find in it stay the same. Most callers stop at it
// like at any other error; the check of old bases goes on (baserecheck.go). It has to
// tell it from an error of the database, which says nothing about the folder.
type readError struct{ error }

func (e readError) Unwrap() error { return e.error }

// oversized is what get returns for a file larger than any segment or snapshot. It is
// neither, and no honest device names its hash, so every check takes it for a damaged file.
const oversized = "file larger than a segment or snapshot can be"

// get reads a segment or snapshot with its errors marked, but for transport.ErrNotExist.
// Anybody who may write to the folder can put a file of any size there. One larger than
// segment.MaxFile is not read in full, and is no error, which could end the sync: it
// counts as damaged (oversized).
func (e *Engine) get(ctx context.Context, path string) ([]byte, error) {
	raw, err := e.getLimited(ctx, path)
	if errors.Is(err, transport.ErrTooLarge) {
		return []byte(oversized), nil
	}
	return raw, err
}

// getLimited is get for callers that tell a file that is too large from a damaged one: it
// returns transport.ErrTooLarge, which is not marked either.
func (e *Engine) getLimited(ctx context.Context, path string) ([]byte, error) {
	raw, err := e.Tr.GetLimited(ctx, path, segment.MaxFile)
	if err != nil && !errors.Is(err, transport.ErrNotExist) && !errors.Is(err, transport.ErrTooLarge) {
		err = readError{err}
	}
	return raw, err
}

// list is Transport.List with its errors marked.
func (e *Engine) list(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	files, err := e.Tr.List(ctx, prefix)
	if err != nil {
		err = readError{err}
	}
	return files, err
}

// unreadable reports whether err only says that the folder could not be read now. If
// ctx has ended, that is the reason, and the sync has to end too.
func unreadable(ctx context.Context, err error) bool {
	var failed readError
	return ctx.Err() == nil && errors.As(err, &failed)
}
