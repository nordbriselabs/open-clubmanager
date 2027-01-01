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

// get is Transport.Get with its errors marked, but for transport.ErrNotExist.
func (e *Engine) get(ctx context.Context, path string) ([]byte, error) {
	raw, err := e.Tr.Get(ctx, path)
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		err = readError{err}
	}
	return raw, err
}

// getLimited is get for a file no larger than a segment or a snapshot can be. A larger one
// is not read in full: transport.ErrTooLarge, which is not marked either.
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
