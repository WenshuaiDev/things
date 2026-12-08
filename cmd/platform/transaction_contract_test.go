package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/WenshuaiDev/things/internal/infra"
	"github.com/WenshuaiDev/things/internal/infra/memtx"
)

// Both adapters exercise exactly the same use case. The observer reads committed state.
func checkTransactionContract(t *testing.T, tx infra.Transactor, insert func(context.Context, string) error, read func() ([]string, error)) {
	t.Helper()
	writePair := func(first, second string) error {
		return tx.WithinTx(t.Context(), func(ctx context.Context) error {
			if err := insert(ctx, first); err != nil {
				return err
			}
			return insert(ctx, second)
		})
	}
	if err := writePair("tx-a", "tx-b"); err != nil {
		t.Fatal(err)
	}
	if err := writePair("tx-c", "tx-a"); err == nil {
		t.Fatal("duplicate second write succeeded")
	}
	keys, err := read()
	if err != nil || !slices.Equal(keys, []string{"tx-a", "tx-b"}) {
		t.Fatalf("committed rows = %v, error = %v", keys, err)
	}
}

func TestMemoryTransactionContract(t *testing.T) {
	store := memtx.New(map[string]bool{}, maps.Clone[map[string]bool])
	insert := func(ctx context.Context, code string) error {
		return store.Access(ctx, func(state *map[string]bool) error {
			if (*state)[code] {
				return errors.New("duplicate code")
			}
			(*state)[code] = true
			return nil
		})
	}
	read := func() ([]string, error) {
		var keys []string
		err := store.Access(t.Context(), func(state *map[string]bool) error {
			keys = slices.Sorted(maps.Keys(*state))
			return nil
		})
		return keys, err
	}
	checkTransactionContract(t, store, insert, read)
}
