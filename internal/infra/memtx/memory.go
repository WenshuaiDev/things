// Package memtx supplies a copy-on-write transaction store for in-memory repository tests.
package memtx

import (
	"context"
	"sync"
)

type Store[S any] struct {
	mu    sync.Mutex
	state S
	clone func(S) S
}

// New takes ownership of an independent snapshot. Clone must also copy mutable members.
func New[S any](initial S, clone func(S) S) *Store[S] {
	return &Store[S]{state: clone(initial), clone: clone}
}

type key[S any] struct{ store *Store[S] }

func (s *Store[S]) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	if ctx.Value(key[S]{s}) != nil {
		return fn(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	next := s.clone(s.state)
	if err := fn(context.WithValue(ctx, key[S]{s}, &next)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.state = next
	return nil
}

// Access lets an adapter read or write its state for the duration of fn.
func (s *Store[S]) Access(ctx context.Context, fn func(*S) error) error {
	if state, ok := ctx.Value(key[S]{s}).(*S); ok {
		return fn(state)
	}
	return s.WithinTx(ctx, func(tx context.Context) error {
		return fn(tx.Value(key[S]{s}).(*S))
	})
}
