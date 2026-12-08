package migrate

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestManifest(t *testing.T) {
	module := Module{ID: "module", Schema: "module", Files: fstest.MapFS{
		"migrations/2_step.sql":  {Data: []byte("SELECT 2")},
		"migrations/10_step.sql": {Data: []byte("SELECT 10")},
	}}
	p, err := New(module)
	if err != nil || p.Versions() != "module=10" || p.modules[0].scripts[0].version != 2 {
		t.Fatalf("plan %v, error %v", p, err)
	}
	if _, err := New(module, module); err == nil {
		t.Fatal("duplicate module accepted")
	}
	for _, tc := range []struct{ name, body, reason string }{
		{"002_duplicate.sql", "SELECT 1", "duplicate migration version"},
		{"0_invalid.sql", "SELECT 1", "invalid migration version"},
		{"latest.sql", "SELECT 1", "invalid migration filename"},
		{"3_empty.sql", "", "empty SQL"},
	} {
		files := fstest.MapFS{"migrations/2_step.sql": {Data: []byte("SELECT 2")}, "migrations/" + tc.name: {Data: []byte(tc.body)}}
		if _, err := New(Module{ID: "module", Schema: "module", Files: files}); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.reason)
		}
	}
}
