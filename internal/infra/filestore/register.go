package filestore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"
)

// Registration addresses one caller-owned business reference. Registered
// checks that exact reference, key, digest and size on the authoritative store.
type Registration interface {
	Register(context.Context, Object) error
	Registered(context.Context, Object) (bool, error)
}

// SealAndRegister returns the sealed object's identity even if registration
// fails. A lost commit response is resolved only by observing the intended
// reference. Callers must make registration idempotent for their business key.
func SealAndRegister(ctx context.Context, store Store, key string, src io.Reader, refs Registration) (Object, error) {
	if refs == nil {
		return Object{}, fs.ErrInvalid
	}
	obj, err := store.Put(ctx, key, src)
	if err != nil {
		return Object{}, err
	}
	if err = refs.Register(ctx, obj); err != nil {
		found, lookupErr := refs.Registered(ctx, obj)
		if lookupErr != nil || !found {
			return obj, errors.Join(err, lookupErr)
		}
	}
	return obj, nil
}

// AbandonedSince queries the owner of the prefix. Return the time at which
// abandonment was confirmed, or zero for any valid reference, active writer,
// uncertain outcome or pending archive repair. A lookup failure aborts the scan.
type AbandonedSince func(context.Context, Entry) (time.Time, error)

// Candidates lists sealed objects for which both publication and confirmed
// abandonment precede cutoff. The result is advisory: deletion requires a
// claim shared with registration and a fresh reference check by the scheduler.
func Candidates(ctx context.Context, store Store, prefix string, cutoff time.Time, inspect AbandonedSince) ([]Entry, error) {
	if cutoff.IsZero() || cutoff.After(time.Now()) || inspect == nil {
		return nil, fs.ErrInvalid
	}
	var result []Entry
	err := store.List(ctx, prefix, func(e Entry) error {
		if e.SealedAt.IsZero() || !e.SealedAt.Before(cutoff) {
			return nil
		}
		since, err := inspect(ctx, e)
		if err != nil {
			return err
		}
		// An older incarnation of a reused key may have its own abandoned attempt.
		if !since.Before(e.SealedAt) && since.Before(cutoff) {
			result = append(result, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
