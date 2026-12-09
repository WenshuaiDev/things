package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

func TestRoleConfiguration(t *testing.T) {
	configFile := filepath.Join(t.TempDir(), "startup.yml")
	if err := os.WriteFile(configFile, []byte("roles: pipeline\ninternal_addr: '127.0.0.1:8001'\nprobe_interval: 750ms\npostgres_dsn_file: '/unused-file'\nvalkey_url: 'valkey://unused'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte("valkey://runtime\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("THINGS_CONFIG", configFile)
	t.Setenv("THINGS_ROLES", "worker")
	t.Setenv("THINGS_INTERNAL_ADDR", "127.0.0.1:8002")
	t.Setenv("THINGS_POSTGRES_DSN", "postgresql://user:pass$word@localhost/things")
	t.Setenv("THINGS_VALKEY_URL_FILE", secretFile)
	o, err := parseStart("server", []string{"--roles", "api,pipeline", "--internal-addr", "127.0.0.1:8003"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.standalone || !slices.Equal(o.roles, []string{"api", "pipeline"}) || o.internalAddr != "127.0.0.1:8003" || o.interval != 750*time.Millisecond {
		t.Fatal("flags or file setting lost")
	}
	for key, want := range map[string]string{"postgres_dsn": os.Getenv("THINGS_POSTGRES_DSN"), "valkey_url": "valkey://runtime"} {
		if got, err := o.settings.secret(key); err != nil || got != want {
			t.Fatalf("wrong credential source for %s: %v", key, err)
		}
	}
	o, err = parseStart("server", nil, io.Discard)
	if err != nil || !slices.Equal(o.roles, []string{"worker"}) || o.internalAddr != "127.0.0.1:8002" {
		t.Fatalf("environment precedence: %v", err)
	}
	t.Setenv("THINGS_POSTGRES_DSN_FILE", secretFile)
	o, err = parseStart("server", nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.settings.secret("postgres_dsn"); err == nil {
		t.Fatal("conflicting credentials in the same source accepted")
	}
}

func TestExplicitRoleValidation(t *testing.T) {
	t.Setenv("THINGS_ROLES", "worker")
	if _, err := parseStart("gateway", nil, io.Discard); err == nil {
		t.Fatal("a gateway configuration selected a core role")
	}
	for _, selected := range []string{"", "api,api", "gateway", "other"} {
		if _, err := parseStart("server", []string{"--roles", selected}, io.Discard); err == nil {
			t.Errorf("accepted roles %q", selected)
		}
	}
	for _, name := range []string{"THINGS_CONFIG", "THINGS_POSTGRES_DSN", "THINGS_POSTGRES_DSN_FILE", "THINGS_ROLES"} {
		value, present := os.LookupEnv(name)
		os.Unsetenv(name)
		t.Cleanup(func() {
			if present {
				os.Setenv(name, value)
			} else {
				os.Unsetenv(name)
			}
		})
	}
	legacy, err := parseStart("server", []string{"--http-addr", "localhost:0"}, io.Discard)
	if err != nil || !legacy.standalone {
		t.Fatalf("version-only compatibility: %v", err)
	}
	explicit, err := parseStart("server", []string{"--roles", "api"}, io.Discard)
	if err != nil || explicit.standalone {
		t.Fatalf("explicit core startup: %v", err)
	}
	if err := newRole("api", slog.Default()).configure(explicit, nil, registry.Conditions{}); err == nil || !strings.Contains(err.Error(), "THINGS_POSTGRES_DSN") {
		t.Fatalf("explicit core requires a database: %v", err)
	}
}
