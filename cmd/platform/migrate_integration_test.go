//go:build postgres_integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/postgres"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/platform"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

//go:embed testdata/*/migrations/*.sql
var fixtures embed.FS

const firstScript = "migrations/0001_entries.sql"

func fixtureModules(edition string) ([]module.Descriptor, error) {
	catalog, _ := fs.Sub(fixtures, "testdata/catalog")
	periods, _ := fs.Sub(fixtures, "testdata/periods")
	old, err := fs.ReadFile(catalog, firstScript)
	if err != nil {
		return nil, err
	}
	switch edition {
	case "initial":
		catalog = fstest.MapFS{firstScript: {Data: old}}
	case "changed":
		next, err := fs.ReadFile(catalog, "migrations/0002_add_note.sql")
		if err != nil {
			return nil, err
		}
		catalog = fstest.MapFS{firstScript: {Data: append(old, []byte("\n-- changed\n")...)}, "migrations/0002_add_note.sql": {Data: next}}
	case "current":
	case "early-commit":
		catalog = fstest.MapFS{
			firstScript:                    {Data: old},
			"migrations/0002_add_note.sql": {Data: []byte("ALTER TABLE fixture_catalog.entries ADD COLUMN note text; COMMIT;")},
		}
	default:
		return nil, fmt.Errorf("unknown fixture edition %q", edition)
	}
	return []module.Descriptor{
		platform.Descriptor(),
		{ID: "fixture-catalog", Version: "1", Schema: "fixture_catalog", Migrations: catalog, Dependencies: []string{module.BaseID}},
		{ID: "fixture-periods", Version: "1", Schema: "fixture_periods", Migrations: periods, Dependencies: []string{module.BaseID}},
	}, nil
}

// Child processes invoke the real CLI dispatcher. The release binary has no test modules.
func TestMain(m *testing.M) {
	if edition := os.Getenv("THINGS_TEST_ASSEMBLY"); edition != "" {
		if edition == "drain" {
			os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, drainAssembly(), registry.Conditions{}))
		}
		if edition == "example" {
			os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, exampleAssembly(func(string) {}), registry.Conditions{}))
		}
		modules, err := fixtureModules(edition)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, modules, registry.Conditions{}))
	}
	os.Exit(m.Run())
}

func openTestDB(t *testing.T, dsn string) *postgres.DB {
	t.Helper()
	db, err := postgres.Open(t.Context(), postgres.Config{DSN: dsn, MaxOpen: 6})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func command(t *testing.T, dsn, edition, app string, args ...string) *exec.Cmd {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	q := u.Query()
	q.Set("application_name", app)
	u.RawQuery = q.Encode()
	binary := os.Getenv("THINGS_TEST_PLATFORM")
	if edition != "" {
		binary, err = os.Executable()
		if err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"migrate"}, args...)...)
	cmd.Env = append(os.Environ(), "THINGS_POSTGRES_DSN="+u.String(), "THINGS_TEST_ASSEMBLY="+edition)
	return cmd
}

func runCLI(t *testing.T, cmd *exec.Cmd, code int, fragments ...string) {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
		t.Fatalf("CLI exit: %v, want %d\n%s", err, code, out)
	}
	for _, fragment := range fragments {
		if !bytes.Contains(out, []byte(fragment)) {
			t.Fatalf("CLI output %q missing %q", out, fragment)
		}
	}
	t.Log(strings.TrimSpace(string(out)))
}

func number(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func execSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// Observe the database's actual blocking relationship before releasing a barrier.
func blockedBy(t *testing.T, db *sql.DB, name string, holder int) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	for {
		var pid int
		err := db.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
			WHERE application_name=$1 AND $2=ANY(pg_blocking_pids(pid))`, name, holder).Scan(&pid)
		if err == nil {
			return pid
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("waiting for %s to block on pid %d: %v", name, holder, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func holdBarrier(t *testing.T, db *sql.DB, key int) (int, func()) {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := conn.QueryRowContext(t.Context(), "SELECT pg_backend_pid() FROM pg_advisory_lock($1)", key).Scan(&pid); err != nil {
		conn.Close()
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		defer conn.Close()
		if _, err := conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", key); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(release)
	return pid, release
}

type process struct {
	cmd    *exec.Cmd
	log    bytes.Buffer
	waited bool
}

func startCLI(t *testing.T, cmd *exec.Cmd) *process {
	t.Helper()
	p := &process{cmd: cmd}
	cmd.Stdout = &p.log
	cmd.Stderr = &p.log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !p.waited {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	return p
}

func (p *process) finish(t *testing.T, want string) {
	t.Helper()
	err := p.cmd.Wait()
	p.waited = true
	if err != nil || !strings.Contains(p.log.String(), want) {
		t.Fatalf("CLI: %v, output %q, want %s", err, p.log.String(), want)
	}
	t.Log(strings.TrimSpace(p.log.String()))
}

func TestPostgresAcceptance(t *testing.T) {
	dsn := os.Getenv("THINGS_POSTGRES_DSN")
	db := openTestDB(t, dsn)
	pool := db.SQL()
	const history = "SELECT count(*) FROM platform.migration_history"
	const note = "SELECT count(*) FROM information_schema.columns WHERE table_schema='fixture_catalog' AND table_name='entries' AND column_name='note'"
	const stored = "SELECT count(*) FROM fixture_catalog.entries WHERE code='retained'"
	t.Run("release-on-empty-database", func(t *testing.T) {
		release := os.Getenv("THINGS_TEST_RELEASE_DSN")
		observer := openTestDB(t, release)
		runCLI(t, command(t, release, "", "release", "--check"), 1, "module platform-base current=0 expected=2", "0001_migration_history.sql")
		if n := number(t, observer.SQL(), "SELECT count(*) FROM pg_namespace WHERE nspname='platform'"); n != 0 {
			t.Fatal("check modified empty database")
		}
		runCLI(t, command(t, release, "", "release"), 0, "applied=6")
		runCLI(t, command(t, release, "", "release"), 0, "applied=0")
		execSQL(t, observer.SQL(), "GRANT USAGE ON SCHEMA platform TO things_check")
		execSQL(t, observer.SQL(), "GRANT SELECT ON platform.migration_history,platform.registry_entries,platform.registry_versions TO things_check")
		runCLI(t, command(t, os.Getenv("THINGS_TEST_CHECK_DSN"), "", "read-only", "--check"), 0, "schema matches: platform-base=2")
		if number(t, observer.SQL(), history) != 6 {
			t.Fatal("release included test migrations")
		}
		if number(t, observer.SQL(), "SELECT count(*) FROM pg_namespace WHERE nspname IN ('fixture_catalog','fixture_periods','example')") != 0 {
			t.Fatal("release created test schemas")
		}
	})
	t.Run("concurrent-initialization", func(t *testing.T) {
		owner, release := holdBarrier(t, pool, 13021001)
		first := startCLI(t, command(t, dsn, "initial", "first-migrator"))
		firstPID := blockedBy(t, pool, "first-migrator", owner)
		second := startCLI(t, command(t, dsn, "initial", "second-migrator"))
		secondPID := blockedBy(t, pool, "second-migrator", firstPID)
		t.Logf("PostgreSQL reports second pid %d waits for first pid %d", secondPID, firstPID)
		release()
		first.finish(t, "applied=4")
		second.finish(t, "applied=0")
	})
	if t.Failed() {
		t.FailNow()
	}
	execSQL(t, pool, "INSERT INTO fixture_catalog.entries(code) VALUES ('retained')")
	t.Run("history-and-reentry", func(t *testing.T) {
		if number(t, pool, history) != 4 || number(t, pool, "SELECT count(*) FROM pg_namespace WHERE nspname IN ('fixture_catalog','fixture_periods')") != 2 {
			t.Fatal("unexpected schemas or history")
		}
		modules, err := fixtureModules("initial")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range modules {
			files, err := fs.ReadDir(m.Migrations, "migrations")
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				body, err := fs.ReadFile(m.Migrations, "migrations/"+f.Name())
				if err != nil {
					t.Fatal(err)
				}
				v, _, _ := strings.Cut(f.Name(), "_")
				version, err := strconv.Atoi(v)
				if err != nil {
					t.Fatal(err)
				}
				if number(t, pool, `SELECT count(*) FROM platform.migration_history WHERE module_id=$1 AND version=$4 AND script_name=$2 AND sha256=$3 AND applied_at IS NOT NULL`, m.ID, f.Name(), fmt.Sprintf("%x", sha256.Sum256(body)), version) != 1 {
					t.Fatalf("wrong ledger entry for %s", m.ID)
				}
			}
		}
		runCLI(t, command(t, dsn, "initial", "check", "--check"), 0, "fixture-catalog=1, fixture-periods=1")
		runCLI(t, command(t, dsn, "initial", "reentry"), 0, "applied=0")
		if number(t, pool, history) != 4 || number(t, pool, stored) != 1 {
			t.Fatal("reentry changed data")
		}
	})
	t.Run("read-only-version-and-digest-check", func(t *testing.T) {
		runCLI(t, command(t, dsn, "current", "check", "--check"), 1, "fixture-catalog current=1 expected=2", "missing 0002_add_note.sql")
		original, _ := fixtures.ReadFile("testdata/catalog/" + firstScript)
		h1 := fmt.Sprintf("sha256=%x", sha256.Sum256(original))
		h2 := fmt.Sprintf("sha256=%x", sha256.Sum256(append(original, []byte("\n-- changed\n")...)))
		for _, args := range [][]string{{"--check"}, nil} {
			runCLI(t, command(t, dsn, "changed", "changed", args...), 1, "fixture-catalog", "0001_entries.sql", h1, h2)
		}
		if number(t, pool, note) != 0 || number(t, pool, history) != 4 {
			t.Fatal("a rejected edition changed the database")
		}
		execSQL(t, pool, "ALTER SCHEMA fixture_periods RENAME TO missing_periods")
		defer execSQL(t, pool, "ALTER SCHEMA missing_periods RENAME TO fixture_periods")
		runCLI(t, command(t, dsn, "current", "missing-schema", "--check"), 1, "fixture-periods", "fixture_periods", "present=false")
		runCLI(t, command(t, dsn, "current", "missing-schema"), 1, "applied=0", "fixture_periods", "present=false")
		if number(t, pool, note) != 0 {
			t.Fatal("upgrade began before all installed schemas were checked")
		}
	})
	t.Run("killed-in-flight-migration", func(t *testing.T) {
		owner, release := holdBarrier(t, pool, 13021002)
		p := startCLI(t, command(t, dsn, "current", "interrupted"))
		pid := blockedBy(t, pool, "interrupted", owner)
		if err := p.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		err := p.cmd.Wait()
		p.waited = true
		if err == nil {
			t.Fatal("interrupted process succeeded")
		}
		release()
		// Reacquiring the real migration lock in the next CLI proves it was released.
		// Wait for the disconnected PostgreSQL session to finish cancelling its open transaction.
		deadline := time.Now().Add(10 * time.Second)
		for number(t, pool, "SELECT count(*) FROM pg_stat_activity WHERE pid=$1", pid) != 0 {
			if time.Now().After(deadline) {
				t.Fatal("interrupted session still connected")
			}
			time.Sleep(20 * time.Millisecond)
		}
		if number(t, pool, note) != 0 || number(t, pool, history) != 4 {
			t.Fatal("interrupted DDL or history was committed")
		}
	})
	t.Run("failed-script-and-forward-upgrade", func(t *testing.T) {
		runCLI(t, command(t, dsn, "early-commit", "broken-script"), 1, "0002_add_note.sql")
		if number(t, pool, note) != 0 || number(t, pool, history) != 4 {
			t.Fatal("script committed DDL separately from its history")
		}
		execSQL(t, pool, "INSERT INTO fixture_catalog.entries(code) VALUES ('migration-0002')")
		runCLI(t, command(t, dsn, "current", "failure"), 1, "0002_add_note.sql", "23505")
		if number(t, pool, note) != 0 || number(t, pool, history) != 4 {
			t.Fatal("failed DDL or history was committed")
		}
		execSQL(t, pool, "DELETE FROM fixture_catalog.entries WHERE code='migration-0002'")
		runCLI(t, command(t, dsn, "current", "resume"), 0, "applied=1")
		runCLI(t, command(t, dsn, "current", "resume"), 0, "applied=0")
		runCLI(t, command(t, dsn, "current", "check", "--check"), 0, "fixture-catalog=2")
		runCLI(t, command(t, dsn, "initial", "older"), 1, "fixture-catalog current=2 expected=1", "unexpected applied version 2")
		if number(t, pool, note) != 1 || number(t, pool, history) != 5 || number(t, pool, stored) != 1 {
			t.Fatal("incorrect upgraded state")
		}
	})
	t.Run("transactions", func(t *testing.T) {
		insert := func(ctx context.Context, code string) error {
			return db.Session(ctx).Table("fixture_catalog.entries").Create(map[string]any{"code": code}).Error
		}
		observer := openTestDB(t, dsn)
		read := func() ([]string, error) {
			var codes []string
			err := observer.Session(t.Context()).Table("fixture_catalog.entries").Where("code LIKE ?", "tx-%").Order("code").Pluck("code", &codes).Error
			return codes, err
		}
		checkTransactionContract(t, db, insert, read)
	})
	t.Run("data-types-and-periods", func(t *testing.T) { checkBusinessTypes(t, db, dsn) })
	t.Run("role-pool-limits", func(t *testing.T) {
		for role, limit := range map[string]int{"api": 2, "pipeline": 3, "worker": 4} {
			t.Setenv("THINGS_POSTGRES_"+strings.ToUpper(role)+"_MAX_OPEN", fmt.Sprint(limit))
			cfg, err := postgres.ConfigFor(role)
			if err != nil {
				t.Fatal(err)
			}
			roleDB, err := postgres.Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			got := roleDB.SQL().Stats().MaxOpenConnections
			roleDB.Close()
			if got != limit {
				t.Fatalf("role %s: max open connections %d, want %d", role, got, limit)
			}
		}
	})
}
