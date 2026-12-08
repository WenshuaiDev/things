//go:build valkey_integration

package cache_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/cache"
	"github.com/WenshuaiDev/things/internal/infra/cache/valkey"
	"github.com/WenshuaiDev/things/internal/infra/filestore"
	"github.com/WenshuaiDev/things/internal/infra/filestore/local"
	"github.com/WenshuaiDev/things/internal/infra/postgres"
)

func openCache(t *testing.T, namespace string) *valkey.Store {
	t.Helper()
	s, err := valkey.Open(os.Getenv("THINGS_TEST_VALKEY_URL"), os.Getenv("THINGS_TEST_NAMESPACE")+"-"+namespace)
	must(t, err)
	t.Cleanup(s.Close)
	return s
}
func TestValkeyContract(t *testing.T) {
	a := openCache(t, "contract")
	b := openCache(t, "contract")
	checkCache(t, a, b, openCache(t, "contract"))
	other := openCache(t, "another")
	must(t, a.Put(t.Context(), "isolation", []byte("mine"), 0))
	value(t, other, "isolation", nil, false)
	live, err := b.Subscribe(t.Context(), "shutdown")
	must(t, err)
	b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err = live.Next(ctx); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("subscriber after client close: %v", err)
	}
	live.Close()
}

func openStorage(t *testing.T, root string) (*postgres.DB, *local.Store) {
	t.Helper()
	db, err := postgres.Open(t.Context(), postgres.Config{DSN: os.Getenv("THINGS_POSTGRES_DSN"), MaxOpen: 4})
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.SQL().ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS attachment_refs
		(id text PRIMARY KEY, object_key text NOT NULL, size bigint NOT NULL, digest text NOT NULL)`)
	must(t, err)
	_, err = db.SQL().ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS attachment_attempts
		(object_key text PRIMARY KEY, state text NOT NULL, changed_at timestamptz NOT NULL)`)
	must(t, err)
	s, err := local.Open(root)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return db, s
}

// This test module owns its references and recovery policy. Its business
// transaction uses the same public adapter as any module in the platform.
type attachmentRef struct {
	db          *postgres.DB
	id, failure string
}

func (r attachmentRef) Registered(ctx context.Context, o filestore.Object) (bool, error) {
	var found bool
	err := r.db.Session(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM attachment_refs
		WHERE id=? AND object_key=? AND size=? AND digest=?)`, r.id, o.Key, o.Size, o.SHA256).Scan(&found).Error
	return found, err
}
func (r attachmentRef) Register(ctx context.Context, o filestore.Object) error {
	err := r.db.WithinTx(ctx, func(tx context.Context) error {
		err := r.db.Session(tx).Exec(`INSERT INTO attachment_refs VALUES (?,?,?,?) ON CONFLICT (id) DO NOTHING`, r.id, o.Key, o.Size, o.SHA256).Error
		if err != nil {
			return err
		}
		if r.failure == "rollback" {
			return errors.New("injected registration rollback")
		}
		ok, err := r.Registered(tx, o)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("business reference conflict")
		}
		return nil
	})
	if err == nil && r.failure == "lost-reply" {
		return errors.New("injected lost commit reply")
	}
	return err
}

func TestFileRegistration(t *testing.T) {
	ctx := t.Context()
	db, store := openStorage(t, t.TempDir())
	const data = "0123456789"
	save := func(name, failure string) (filestore.Object, error) {
		return filestore.SealAndRegister(ctx, store, "cases/"+name, strings.NewReader(data), attachmentRef{db, name, failure})
	}
	failed, err := save("failed", "rollback")
	if err == nil || failed.SHA256 == "" {
		t.Fatalf("rollback = %+v,%v", failed, err)
	}
	ok, err := (attachmentRef{db, "failed", ""}).Registered(ctx, failed)
	if ok || err != nil {
		t.Fatalf("reference visible after rollback: %v,%v", ok, err)
	}
	published, err := save("live", "lost-reply")
	must(t, err)
	ok, err = (attachmentRef{db, "live", ""}).Registered(ctx, published)
	if !ok || err != nil {
		t.Fatalf("lost reply = %v,%v", ok, err)
	}
	// The same digest and business id at another key cannot confirm this attempt.
	other, err := filestore.SealAndRegister(ctx, store, "cases/other", strings.NewReader(data), attachmentRef{db, "live", ""})
	if err == nil || other.SHA256 != published.SHA256 || other.Key == published.Key {
		t.Fatalf("different reference treated as committed: %+v, %v", other, err)
	}
	for _, key := range []string{"repair", "uncertain", "previous-attempt"} {
		_, err := store.Put(ctx, "cases/"+key, strings.NewReader(data))
		must(t, err)
	}

	reader, writer := io.Pipe()
	written := make(chan error, 1)
	go func() {
		_, err := store.Put(ctx, "cases/writing", reader)
		reader.Close()
		written <- err
	}()
	_, err = writer.Write([]byte("partial"))
	must(t, err)
	defer func() {
		writer.CloseWithError(io.ErrUnexpectedEOF)
		<-written
	}()

	confirmed := time.Now().UTC()
	for key, state := range map[string]string{
		"failed": "abandoned", "live": "abandoned", "repair": "repair", "uncertain": "unknown",
		"recent": "abandoned", "writing": "abandoned", "previous-attempt": "abandoned",
	} {
		when := confirmed
		if key == "previous-attempt" {
			when = confirmed.Add(-time.Hour)
		}
		_, err = db.SQL().ExecContext(ctx, `INSERT INTO attachment_attempts VALUES ($1,$2,$3)`, "cases/"+key, state, when)
		must(t, err)
	}
	cutoff := time.Now().UTC()
	_, err = store.Put(ctx, "cases/recent", strings.NewReader(data))
	must(t, err)
	inspect := func(ctx context.Context, e filestore.Entry) (time.Time, error) {
		var since time.Time
		err := db.SQL().QueryRowContext(ctx, `SELECT changed_at FROM attachment_attempts a
			WHERE a.object_key=$1 AND a.state='abandoned' AND NOT EXISTS
			(SELECT 1 FROM attachment_refs r WHERE r.object_key=a.object_key)`, e.Key).Scan(&since)
		if errors.Is(err, sql.ErrNoRows) {
			return time.Time{}, nil
		}
		return since, err
	}
	items, err := filestore.Candidates(ctx, store, "cases/", cutoff, inspect)
	must(t, err)
	if len(items) != 1 || items[0].Key != failed.Key {
		t.Fatalf("cleanup candidates: %+v", items)
	}
	t.Logf("rollback left complete object %s (%d bytes); only eligible candidate: %s", failed.SHA256, failed.Size, items[0].Key)
	_, err = save("failed", "")
	must(t, err)
	items, err = filestore.Candidates(ctx, store, "cases/", cutoff, inspect)
	must(t, err)
	if len(items) != 0 {
		t.Fatalf("still a candidate after registration: %+v", items)
	}
	injected := errors.New("reference database unavailable")
	items, err = filestore.Candidates(ctx, store, "cases/", cutoff, func(context.Context, filestore.Entry) (time.Time, error) { return time.Time{}, injected })
	if !errors.Is(err, injected) || len(items) != 0 {
		t.Fatalf("unsafe candidates after lookup failure: %+v,%v", items, err)
	}
	r, err := store.ReadRange(ctx, published.Key, 3, 4)
	must(t, err)
	defer r.Close()
	body, err := io.ReadAll(r)
	must(t, err)
	if string(body) != "3456" {
		t.Fatal(string(body))
	}
}

func TestCacheLossDoesNotLoseFile(t *testing.T) {
	ctx := t.Context()
	dir := os.Getenv("THINGS_TEST_CHECKPOINTS")
	db, files := openStorage(t, filepath.Join(dir, "objects"))
	const logical = "recovery/sample"
	const payload = "measurement fixture\x00with original bytes"
	obj, err := filestore.SealAndRegister(ctx, files, logical, strings.NewReader(payload), attachmentRef{db, "recovery", ""})
	must(t, err)
	active := openCache(t, "recovery")
	load := func(client cache.Store) {
		t.Helper()
		var ref filestore.Object
		err := db.SQL().QueryRowContext(ctx, "SELECT object_key,size,digest FROM attachment_refs WHERE id='recovery'").Scan(&ref.Key, &ref.Size, &ref.SHA256)
		must(t, err)
		r, err := files.ReadRange(ctx, ref.Key, 0, ref.Size)
		must(t, err)
		body, err := io.ReadAll(r)
		r.Close()
		must(t, err)
		hash := fmt.Sprintf("%x", sha256.Sum256(body))
		if hash != ref.SHA256 || string(body) != payload || ref != obj {
			t.Fatal("durable reference or bytes changed")
		}
		must(t, client.Put(ctx, logical, []byte(hash), 0))
		value(t, client, logical, []byte(hash), true)
	}
	load(active)
	ok, err := active.Expire(ctx, logical, 50*time.Millisecond)
	must(t, err)
	if !ok {
		t.Fatal("absent before expiration")
	}
	eventually(t, func() bool {
		_, ok, err := active.Get(ctx, logical)
		must(t, err)
		return !ok
	})
	load(active)
	checkpoint := func(name string) { must(t, os.WriteFile(filepath.Join(dir, name), nil, 0600)) }
	await := func(name string) {
		t.Helper()
		end := time.Now().Add(90 * time.Second)
		for {
			_, err := os.Stat(filepath.Join(dir, name))
			if err == nil {
				return
			}
			if !errors.Is(err, os.ErrNotExist) || time.Now().After(end) {
				t.Fatalf("checkpoint %s: %v", name, err)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	checkpoint("prepared")
	await("offline")
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	_, found, err := active.Get(wait, logical)
	cancel()
	if err == nil || found {
		t.Fatalf("stopped backend reported %v,%v", found, err)
	}
	t.Logf("stopped backend read: %v", err)
	checkpoint("observed")
	await("rebuilt")
	cold := openCache(t, "recovery")
	value(t, cold, logical, nil, false)
	load(cold)
	t.Logf("empty replacement cache refilled from PostgreSQL and %d original file bytes, SHA-256 %s", obj.Size, obj.SHA256)
}
