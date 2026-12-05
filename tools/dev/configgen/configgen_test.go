package configgen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, root, rel, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, "services.yaml", "apiserver: [log, http]\nworker: [log, job, greeter]\nweb: []\n")
	writeFile(t, root, "base/common/log.yaml", "log:\n  level: info\n  format: console\n")
	writeFile(t, root, "base/common/http.yaml", "http:\n  addr: 0.0.0.0:8000\n  timeout: 1s\n")
	writeFile(t, root, "base/common/job.yaml", "job:\n  interval: 10s\n  concurrency: 1\n")
	writeFile(t, root, "base/common/greeter.yaml", "greeter:\n  template: Hello, %s!\n")
	writeFile(t, root, "base/apiserver.yaml", "log:\n  level: warn\ngrpc:\n  addr: 0.0.0.0:9000\n  timeout: 1s\n")
	writeFile(t, root, "test/common/log.yaml", "log:\n  level: error\n  format: json\n")
	writeFile(t, root, "test/apiserver.yaml", "log:\n  level: debug\ngreeter:\n  template: Hi, %s!\n")
	writeFile(t, root, "base/worker.yaml", "worker:\n  heartbeat_interval: 30s\n")
	writeFile(t, root, "base/web.yaml", "VITE_API_BASE_URL: /api\n")
	return root
}

func TestGenerateMergesAllLayers(t *testing.T) {
	root := fixture(t)
	out := t.TempDir()
	if err := Generate(root, out, "test", "apiserver", false, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "test", "apiserver.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"level: debug", "format: json", "addr: 0.0.0.0:9000", "template: Hi"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "#   - base/common/log.yaml") || !strings.Contains(text, "#   - test/apiserver.yaml") {
		t.Fatalf("source header missing:\n%s", text)
	}
}

func TestUndeclaredFragmentIsFiltered(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "test/common/http.yaml", "http:\n  timeout: 9s\n")
	out := t.TempDir()
	if err := Generate(root, out, "test", "worker", false, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "test", "worker.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "http:") {
		t.Fatalf("undeclared fragment leaked into output:\n%s", b)
	}
}

func TestStrictValidationRejectsUnknownKey(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "test/apiserver.yaml", "bogus: true\n")
	if err := Generate(root, t.TempDir(), "test", "apiserver", true, nil); err == nil || !strings.Contains(err.Error(), "strict schema") {
		t.Fatalf("expected strict validation error, got %v", err)
	}
}

func TestStrictValidationRejectsTypeMismatch(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "test/worker.yaml", "job:\n  concurrency: abc\n")
	if err := Generate(root, t.TempDir(), "test", "worker", true, nil); err == nil || !strings.Contains(err.Error(), "strict schema") {
		t.Fatalf("expected type mismatch error, got %v", err)
	}
}

func TestStrictValidationRejectsInvalidDuration(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "test/worker.yaml", "job:\n  interval: nope\n")
	if err := Generate(root, t.TempDir(), "test", "worker", true, nil); err == nil || !strings.Contains(err.Error(), "strict schema") {
		t.Fatalf("expected invalid duration error, got %v", err)
	}
}

func TestStrictValidationRejectsInvalidValue(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "test/common/log.yaml", "log:\n  level: verbose\n")
	if err := Generate(root, t.TempDir(), "test", "worker", true, nil); err == nil || !strings.Contains(err.Error(), `level "verbose" is invalid`) {
		t.Fatalf("expected invalid value error, got %v", err)
	}
}

func TestMissingDeclaredFragmentFails(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "services.yaml", "worker: [missing]\n")
	if err := Generate(root, t.TempDir(), "test", "worker", true, nil); err == nil || !strings.Contains(err.Error(), "missing from base/common") {
		t.Fatalf("expected missing fragment error, got %v", err)
	}
}

func TestWebValidation(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "test/web.yaml", "BAD_KEY: nope\n")
	if err := Generate(root, t.TempDir(), "test", "web", true, nil); err == nil || !strings.Contains(err.Error(), "VITE_") {
		t.Fatalf("expected web key error, got %v", err)
	}
	writeFile(t, root, "test/web.yaml", "VITE_NESTED:\n  child: nope\n")
	if err := Generate(root, t.TempDir(), "test", "web", true, nil); err == nil || !strings.Contains(err.Error(), "scalar") {
		t.Fatalf("expected scalar error, got %v", err)
	}
}

func TestCheckDoesNotWrite(t *testing.T) {
	root := fixture(t)
	out := t.TempDir()
	if err := Generate(root, out, "test", "", true, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("check mode wrote output: %v", entries)
	}
}
