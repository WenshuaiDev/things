//go:build postgres_integration && !things_required

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/platform"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	"github.com/WenshuaiDev/things/internal/modules/example/testapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func init() {
	testEditions["example"] = func() []module.Descriptor { return exampleAssembly(func(string) {}) }
	testEditions["conflicting-upgrade"] = func() []module.Descriptor { return upgradeEdition("1") }
	testEditions["compatible-upgrade"] = func() []module.Descriptor { return upgradeEdition("2") }
}

func upgradeEdition(contributionVersion string) []module.Descriptor {
	modules := exampleAssembly(func(string) {})
	for i := range modules {
		d := &modules[i]
		switch d.ID {
		case "data-link":
			const first = "migrations/0001_schema.sql"
			content, err := fs.ReadFile(d.Migrations, first)
			if err != nil {
				panic(err)
			}
			d.Migrations = fstest.MapFS{
				first:                        {Data: content},
				"migrations/0002_marker.sql": {Data: []byte("CREATE TABLE data_link.upgrade_marker(id integer PRIMARY KEY);")},
			}
			d.Version = "2"
		case "example":
			d.Version = "2"
			d.Contributions[0].Title = "Changed"
			d.Contributions[0].Version = contributionVersion
		}
	}
	return modules
}

func queryRelease(t *testing.T, dsn string) registry.Report {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Getenv("THINGS_TEST_PLATFORM"), "registry", "--slot", "ui.menu")
	cmd.Env = append(os.Environ(), "THINGS_POSTGRES_DSN="+dsn)
	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("release registry: %v %s", err, b)
	}
	var result registry.Report
	if err := json.Unmarshal(b, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRegistryUpgrade(t *testing.T) {
	dsn := os.Getenv("THINGS_TEST_UPGRADE_DSN")
	db := openTestDB(t, dsn)
	pool := db.SQL()
	// Bootstrap exactly the published M1.2 schema, with its original history row.
	base := platform.Descriptor()
	const name = "migrations/0001_migration_history.sql"
	b, err := fs.ReadFile(base.Migrations, name)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != "9e1c57d869ab4cc7c1fbfb0b75bbd7bd7aae403f96181da97efb15ffc6dcba74" {
		t.Fatal("changed published bootstrap SQL")
	}
	old, err := migrate.New(migrate.Module{ID: base.ID, Schema: base.Schema, Files: fstest.MapFS{name: {Data: b}}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := old.Apply(t.Context(), pool); err != nil || n != 1 {
		t.Fatalf("old schema applied=%d: %v", n, err)
	}
	runCLI(t, command(t, dsn, "", "upgrade", "--check"), 1, "platform-base current=1 expected=2", "0002_module_registry.sql")
	runCLI(t, command(t, dsn, "", "upgrade"), 0, "applied=5", "platform-base=2")
	runCLI(t, command(t, dsn, "", "upgrade"), 0, "applied=0")
	runCLI(t, command(t, dsn, "", "upgrade", "--check"), 0, "schema matches")
	const history = "SELECT count(*) FROM platform.migration_history"
	if number(t, pool, history) != 6 || number(t, pool, "SELECT count(*) FROM platform.registry_versions") != 5 {
		t.Fatal("incomplete release installation")
	}
	report := queryRelease(t, dsn)
	var ids []string
	for _, s := range report.Modules {
		ids = append(ids, s.ID)
		if !s.Required || s.Authorized || s.Active || !s.DependenciesMet || !s.EnvironmentReady || !slices.Equal(s.Missing, []string{"license:" + s.ID}) {
			t.Fatalf("degraded release state %+v", s)
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"basic-alarm", "data-link", "platform-base", "program-stats", "project-registry"}) || !report.Degraded || len(report.Contributions) != 0 {
		t.Fatalf("release report %+v", report)
	}
	for _, mode := range []string{"complete", "deadline"} {
		t.Run("drain-"+mode, func(t *testing.T) { checkActiveShutdown(t, dsn, mode) })
	}

	// TestMain selects the extra module at link time in the test executable.
	// The default production license decision is still denial.
	runCLI(t, command(t, dsn, "example", "with-example"), 0, "applied=1", "example=1")
	runCLI(t, command(t, dsn, "example", "with-example", "--check"), 0, "example=1")
	if number(t, pool, "SELECT count(*) FROM pg_namespace WHERE nspname='example'") != 1 || number(t, pool, history) != 7 {
		t.Fatal("unlicensed module migration missing")
	}
	if number(t, pool, "SELECT count(*) FROM platform.registry_versions WHERE kind='contribution' AND id='example.labels' AND definition->>'slot'='ui.menu'") != 1 {
		t.Fatal("built-in contribution not stored")
	}
	var handled atomic.Int32
	modules := exampleAssembly(func(value string) {
		if value != "North" {
			t.Error(value)
		}
		handled.Add(1)
	})
	t.Run("schema-ownership", func(t *testing.T) { checkSchemaOwnership(t, pool, modules) })
	assembly := mustAssemble(t, modules)
	index, err := assembly.Open(t.Context(), db, registry.Conditions{})
	if err != nil {
		t.Fatal(err)
	}
	checkConditions(t, index, &handled)
	if number(t, pool, history) != 7 {
		t.Fatal("license change ran a migration")
	}
	// A restart selects the binary's declarations even when history contains more versions.
	if current := queryRelease(t, dsn); len(current.Modules) != 5 || len(current.Contributions) != 0 {
		t.Fatalf("test module leaked into release: %+v", current)
	}
	before := number(t, pool, "SELECT count(*) FROM platform.registry_versions")
	if err := assembly.Install(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if number(t, pool, "SELECT count(*) FROM platform.registry_versions") != before {
		t.Fatal("non-idempotent registration")
	}
	checkPackagedServer(t, dsn, func() {
		for range 2 {
			runCLI(t, command(t, dsn, "conflicting-upgrade", "upgrade-conflict"), 1,
				"applied=0", "contribution example.labels@1: immutable registration conflict")
		}
		if number(t, pool, history) != 7 || number(t, pool, "SELECT count(*) FROM platform.registry_versions") != before ||
			number(t, pool, "SELECT count(*) WHERE to_regclass('data_link.upgrade_marker') IS NOT NULL") != 0 {
			t.Fatal("conflicting upgrade changed SQL, migration history or registry")
		}
		runCLI(t, command(t, dsn, "example", "prior-edition", "--check"), 0, "schema matches")
	})

	// The module revision is new but tries to overwrite the existing contribution revision.
	// No part of the attempted publication may remain in the registry.
	e := &modules[len(modules)-1]
	e.Version = "2"
	e.Contributions[0].Title = "Changed"
	candidate := mustAssemble(t, modules)
	if err := candidate.Install(t.Context(), db); err == nil || !strings.Contains(err.Error(), "contribution example.labels@1: immutable registration conflict") {
		t.Fatalf("conflicting version: %v", err)
	}
	if number(t, pool, "SELECT count(*) FROM platform.registry_versions") != before {
		t.Fatal("partial registration after conflict")
	}
	e.Contributions[0].Version = "2"
	candidate = mustAssemble(t, modules)
	if err := candidate.Install(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if number(t, pool, "SELECT count(*) FROM platform.registry_versions WHERE kind='contribution' AND id='example.labels'") != 2 {
		t.Fatal("version history lost")
	}
	// The original compiled declarations are reconstructed independently of the new edition.
	prior := mustAssemble(t, exampleAssembly(func(string) {}))
	priorIndex, err := prior.Open(t.Context(), db, registry.Conditions{ValidLicense: true, Granted: map[string]bool{"example": true}, Ready: map[string]bool{"example-runner": true, "catalog-runtime": true}})
	if err != nil {
		t.Fatal(err)
	}
	items := priorIndex.Report("ui.menu").Contributions
	if len(items) != 1 || items[0].Title != "Labels" || items[0].Version != "1" {
		t.Fatalf("prior contribution changed: %+v", items)
	}
	// Pause the first publisher after its SQL commits. A second installer
	// must still be waiting for that publisher's session-level lock.
	barrier, err := pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Rollback()
	if _, err := barrier.ExecContext(t.Context(), "LOCK TABLE platform.registry_entries IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	var holder int
	if err := barrier.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&holder); err != nil {
		t.Fatal(err)
	}
	first := startCLI(t, command(t, dsn, "compatible-upgrade", "upgrade-corrected"))
	publisher := blockedBy(t, pool, "upgrade-corrected", holder)
	second := startCLI(t, command(t, dsn, "compatible-upgrade", "upgrade-retry"))
	blockedBy(t, pool, "upgrade-retry", publisher)
	if number(t, pool, history) != 8 {
		t.Fatal("publication barrier must be after the new SQL commit")
	}
	if err := barrier.Commit(); err != nil {
		t.Fatal(err)
	}
	first.finish(t, "applied=1")
	second.finish(t, "applied=0")
	runCLI(t, command(t, dsn, "compatible-upgrade", "upgrade-corrected", "--check"), 0, "schema matches")
	if number(t, pool, history) != 8 || number(t, pool, "SELECT count(*) WHERE to_regclass('data_link.upgrade_marker') IS NOT NULL") != 1 {
		t.Fatal("corrected upgrade did not commit its SQL and history")
	}
}

// Inspect the installed PostgreSQL constraints, including those added by optional SQL.
func checkSchemaOwnership(t *testing.T, pool *sql.DB, modules []module.Descriptor) {
	t.Helper()
	var required, optional []string
	for _, m := range modules {
		if m.Required {
			required = append(required, m.Schema)
		} else {
			optional = append(optional, m.Schema)
		}
	}
	tx, err := pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const query = `SELECT format('%I.%I -> %I.%I', sn.nspname, s.relname, tn.nspname, d.relname)
		FROM pg_catalog.pg_constraint c
		JOIN pg_catalog.pg_class s ON s.oid = c.conrelid
		JOIN pg_catalog.pg_namespace sn ON sn.oid = s.relnamespace
		JOIN pg_catalog.pg_class d ON d.oid = c.confrelid
		JOIN pg_catalog.pg_namespace tn ON tn.oid = d.relnamespace
		WHERE c.contype = 'f' AND sn.nspname::text = ANY($1::text[]) AND tn.nspname::text = ANY($2::text[])
		ORDER BY 1 LIMIT 1`
	assertKey := func(want string) {
		t.Helper()
		var got string
		err := tx.QueryRowContext(t.Context(), query, required, optional).Scan(&got)
		if want == "" && err == sql.ErrNoRows {
			return
		}
		if err != nil || got != want || want == "" {
			t.Fatalf("kernel foreign key into optional schema: %q (want %q): %v", got, want, err)
		}
	}
	assertKey("")
	const comment = "Core catalog for example records"
	execComment := "COMMENT ON SCHEMA platform IS '" + comment + "'"
	if _, err := tx.ExecContext(t.Context(), execComment); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := tx.QueryRowContext(t.Context(), "SELECT obj_description('platform'::regnamespace, 'pg_namespace')").Scan(&stored); err != nil || stored != comment {
		t.Fatalf("schema comment = %q: %v", stored, err)
	}
	// Both directions are exercised in this transaction, then rolled back.
	if _, err := tx.ExecContext(t.Context(), `CREATE TABLE example.ownership_probe (
		id integer PRIMARY KEY, kind text, entry_id text,
		FOREIGN KEY (kind, entry_id) REFERENCES platform.registry_entries(kind, id))`); err != nil {
		t.Fatal(err)
	}
	assertKey("")
	if _, err := tx.ExecContext(t.Context(), `CREATE TABLE platform.ownership_probe (id integer REFERENCES example.ownership_probe(id))`); err != nil {
		t.Fatal(err)
	}
	assertKey("platform.ownership_probe -> example.ownership_probe")
}

func checkPackagedServer(t *testing.T, dsn string, during func()) {
	t.Helper()
	// Each PostgreSQL suite runs in its own disposable tool container.
	const baseURL = "http://127.0.0.1:18201"
	cmd := exec.CommandContext(t.Context(), os.Getenv("THINGS_TEST_PLATFORM"), "server", "--http-addr", "127.0.0.1:18201", "--grpc-addr", "127.0.0.1:19201", "--internal-addr", "127.0.0.1:18202")
	cmd.Env = append(os.Environ(), "THINGS_POSTGRES_DSN="+dsn, "THINGS_PROBE_INTERVAL=50ms")
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("server: %v\n%s", err, log.String())
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	for {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:18202/readyz", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
			if res.StatusCode != 503 {
				t.Fatal(res.Status)
			}
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(20 * time.Millisecond)
	}
	request(t, baseURL+"/api/ui/v1/platform/version", "GET", 200)
	during()
	// Observe the running edition again after its next schema/readiness probe.
	time.Sleep(150 * time.Millisecond)
	request(t, "http://127.0.0.1:18202/readyz", "GET", 200)
	request(t, baseURL+"/api/ui/v1/platform/version", "GET", 200)
	request(t, baseURL+"/test/v1/labels/P01", "GET", 404)
	conn, err := grpc.NewClient("127.0.0.1:19201", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = testapi.NewExampleServiceClient(conn).Lookup(ctx, &testapi.LabelRequest{Code: "P01"})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("packaged example gRPC: %v", err)
	}
}
