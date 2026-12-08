package filestore_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/WenshuaiDev/things/internal/infra/filestore"
	"github.com/WenshuaiDev/things/internal/infra/filestore/local"
	"github.com/WenshuaiDev/things/internal/infra/filestore/memory"
)

func openLocal(t *testing.T, root string) *local.Store {
	t.Helper()
	s, err := local.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func put(t *testing.T, s filestore.Store, key, content string) filestore.Object {
	t.Helper()
	obj, err := s.Put(t.Context(), key, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	want := filestore.Object{Key: key, Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
	if obj != want {
		t.Fatalf("sealed = %+v; want %+v", obj, want)
	}
	return obj
}

func read(t *testing.T, s filestore.Store, key string, offset, length int64) string {
	t.Helper()
	r, err := s.ReadRange(t.Context(), key, offset, length)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func keys(t *testing.T, s filestore.Store, prefix string) []string {
	t.Helper()
	var got []string
	err := s.List(t.Context(), prefix, func(e filestore.Entry) error {
		if e.SealedAt.IsZero() {
			t.Fatalf("missing seal time for %q", e.Key)
		}
		got = append(got, e.Key)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	return got
}

// Reuse this suite with independent handles to each G9 backend.
func checkObjects(t *testing.T, writer, reader filestore.Store) {
	ctx := t.Context()
	t.Run("case-sensitive-keys", func(t *testing.T) {
		put(t, writer, "samples/A", "upper")
		put(t, writer, "samples/a", "lower")
		if got := keys(t, reader, "samples/"); !slices.Equal(got, []string{"samples/A", "samples/a"}) {
			t.Fatal(got)
		}
		if read(t, reader, "samples/A", 0, 5) != "upper" || read(t, reader, "samples/a", 0, 5) != "lower" {
			t.Fatal("case-distinct keys returned the wrong contents")
		}
		if err := writer.Delete(ctx, "samples/a"); err != nil {
			t.Fatal(err)
		}
		if got := keys(t, reader, "samples/"); !slices.Equal(got, []string{"samples/A"}) {
			t.Fatal(got)
		}
		if got := read(t, reader, "samples/A", 0, 5); got != "upper" {
			t.Fatal(got)
		}
		if _, err := reader.ReadRange(ctx, "samples/a", 0, 0); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("deleted lowercase key: %v", err)
		}
	})
	const data = "0123456789"
	key := "archive/segment"
	put(t, writer, key, data)
	put(t, reader, key, data)
	put(t, writer, "archive", "")
	put(t, writer, "archive/second", "two")
	put(t, writer, ".metadata/版本", "one")
	if got := read(t, reader, ".metadata/版本", 0, 3); got != "one" {
		t.Fatal(got)
	}
	if got := read(t, reader, key, 3, 4); got != "3456" {
		t.Fatalf("range = %q", got)
	}
	if got := read(t, reader, key, 10, 0); got != "" {
		t.Fatal(got)
	}
	if got := read(t, reader, "archive", 0, 0); got != "" {
		t.Fatal(got)
	}
	for _, r := range [][2]int64{{-1, 1}, {0, -1}, {10, 1}, {11, 0}, {1, math.MaxInt64}} {
		if _, err := reader.ReadRange(ctx, key, r[0], r[1]); !errors.Is(err, filestore.ErrRange) {
			t.Fatalf("range %v: %v", r, err)
		}
	}
	if got := keys(t, reader, "archive/se"); !slices.Equal(got, []string{"archive/second", "archive/segment"}) {
		t.Fatal(got)
	}
	if got := keys(t, reader, "archive"); len(got) != 3 {
		t.Fatal(got)
	}
	if _, err := writer.Put(ctx, key, strings.NewReader("changed")); !errors.Is(err, filestore.ErrConflict) {
		t.Fatal(err)
	}
	if got := read(t, reader, key, 0, 10); got != data {
		t.Fatal(got)
	}
	for _, name := range []string{".", "../escape", "/absolute", "a//b", "a/.partial", "a\\b", "nul\x00key"} {
		if _, err := writer.Put(ctx, name, strings.NewReader("x")); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	injected := errors.New("stop walking")
	if err := reader.List(ctx, "archive/", func(filestore.Entry) error { return injected }); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	for range 2 {
		if err := writer.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reader.ReadRange(ctx, key, 0, 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if got := keys(t, reader, "archive/"); !slices.Equal(got, []string{"archive/second"}) {
		t.Fatal(got)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	type result struct {
		body string
		err  error
	}
	out := make(chan result, 2)
	for i, store := range []filestore.Store{writer, reader} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			body := fmt.Sprintf("writer%d", i)
			_, err := store.Put(ctx, "race", strings.NewReader(body))
			out <- result{body, err}
		}()
	}
	close(start)
	wg.Wait()
	close(out)
	var winners, conflicts int
	for r := range out {
		switch {
		case r.err == nil:
			winners++
			if got := read(t, reader, "race", 0, int64(len(r.body))); got != r.body {
				t.Fatal(got)
			}
		case errors.Is(r.err, filestore.ErrConflict):
			conflicts++
		default:
			t.Fatal(r.err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("winners=%d conflicts=%d", winners, conflicts)
	}
}

func TestObjects(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		s := memory.New()
		checkObjects(t, s, s)
	})
	t.Run("directory", func(t *testing.T) {
		root := t.TempDir()
		checkObjects(t, openLocal(t, root), openLocal(t, root))
	})
}

type registerFuncs struct {
	save   func(context.Context, filestore.Object) error
	exists func(context.Context, filestore.Object) (bool, error)
}

func (r registerFuncs) Register(ctx context.Context, o filestore.Object) error { return r.save(ctx, o) }
func (r registerFuncs) Registered(ctx context.Context, o filestore.Object) (bool, error) {
	return r.exists(ctx, o)
}

type failedSource struct{}

func (failedSource) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestWriteFailurePrecedesRegistration(t *testing.T) {
	s := openLocal(t, t.TempDir())
	r := registerFuncs{save: func(context.Context, filestore.Object) error {
		t.Fatal("registered failed write")
		return nil
	}}
	if _, err := filestore.SealAndRegister(t.Context(), s, "failed", failedSource{}, r); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if got := keys(t, s, ""); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestUncertainRegistrationKeepsSealedObject(t *testing.T) {
	s := openLocal(t, t.TempDir())
	saveErr := errors.New("commit response lost")
	checkErr := errors.New("reference owner offline")
	ref := registerFuncs{
		save:   func(context.Context, filestore.Object) error { return saveErr },
		exists: func(context.Context, filestore.Object) (bool, error) { return false, checkErr },
	}
	obj, err := filestore.SealAndRegister(t.Context(), s, "uncertain", strings.NewReader("bytes"), ref)
	if !errors.Is(err, saveErr) || !errors.Is(err, checkErr) || obj.Key != "uncertain" {
		t.Fatalf("uncertain registration returned %+v, %v", obj, err)
	}
	if got := read(t, s, obj.Key, 0, obj.Size); got != "bytes" {
		t.Fatal(got)
	}
}
