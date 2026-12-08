package postgres

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoleConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connection")
	if err := os.WriteFile(path, []byte("postgres://localhost/db\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("THINGS_POSTGRES_DSN_FILE", path)
	t.Setenv("THINGS_POSTGRES_DSN", "")
	t.Setenv("THINGS_POSTGRES_API_MAX_OPEN", "4")
	config, err := ConfigFor("api")
	if err != nil || config.MaxOpen != 4 || config.DSN != "postgres://localhost/db" {
		t.Fatalf("config %+v: %v", config, err)
	}
	for _, role := range []string{"api", "worker", "pipeline", "migrate"} {
		t.Setenv("THINGS_POSTGRES_"+strings.ToUpper(role)+"_MAX_OPEN", "0")
		if _, err := ConfigFor(role); err == nil {
			t.Errorf("accepted zero limit for %s", role)
		}
	}
	if _, err := ConfigFor("gateway"); err == nil {
		t.Fatal("gateway obtained database configuration")
	}
}
