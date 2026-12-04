package archtest

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type pkg struct {
	path    string
	imports []string
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func listPackages(t *testing.T) []pkg {
	t.Helper()
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}}|{{join .Imports \" \"}}", "./internal/...", "./cmd/...")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list failed: %v\n%s", err, out)
	}
	var packages []pkg
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.SplitN(line, "|", 2)
		p := pkg{path: parts[0]}
		if len(parts) == 2 && parts[1] != "" {
			p.imports = strings.Fields(parts[1])
		}
		packages = append(packages, p)
	}
	return packages
}

func isStdlib(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

func moduleName(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "things/internal/modules/")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, "/")
	return name, name != ""
}

func TestDependencyRules(t *testing.T) {
	for _, p := range listPackages(t) {
		for _, imp := range p.imports {
			checkCmd(t, p.path, imp)
			checkService(t, p.path, imp)
			checkModule(t, p.path, imp)
		}
	}
}

func checkCmd(t *testing.T, path, imp string) {
	rest, ok := strings.CutPrefix(path, "things/cmd/")
	if !ok || !strings.HasPrefix(imp, "things/") {
		return
	}
	svc, _, _ := strings.Cut(rest, "/")
	want := "things/internal/services/" + svc
	if imp != want {
		t.Errorf("cmd package %s must only import its service package %s, got %s", path, want, imp)
	}
}

func checkService(t *testing.T, path, imp string) {
	if !strings.HasPrefix(path, "things/internal/services/") || !strings.HasPrefix(imp, "things/") {
		return
	}
	rest := strings.TrimPrefix(path, "things/internal/services/")
	svc, _, _ := strings.Cut(rest, "/")
	if imp == "things/internal/services/"+svc || strings.HasPrefix(imp, "things/internal/services/"+svc+"/") {
		return
	}
	if strings.HasPrefix(imp, "things/internal/platform/") || strings.HasPrefix(imp, "things/api/gen/") {
		return
	}
	if strings.HasPrefix(imp, "things/internal/modules/") {
		modRest := strings.TrimPrefix(imp, "things/internal/modules/")
		parts := strings.Split(modRest, "/")
		if len(parts) == 1 {
			return
		}
		t.Errorf("service package %s imported module internals %s", path, imp)
		return
	}
	t.Errorf("service package %s imported forbidden package %s", path, imp)
}

func checkModule(t *testing.T, path, imp string) {
	mod, ok := moduleName(path)
	if !ok {
		return
	}
	if strings.HasPrefix(imp, "things/internal/services/") || strings.HasPrefix(imp, "things/cmd/") {
		t.Errorf("module package %s imported forbidden upper-layer package %s", path, imp)
	}
	if other, yes := moduleName(imp); yes && other != mod {
		t.Errorf("module package %s imported another module %s", path, imp)
	}
	inModule := strings.TrimPrefix(path, "things/internal/modules/"+mod)
	if strings.HasPrefix(inModule, "/domain") && (strings.HasPrefix(imp, "things/") || !isStdlib(imp)) {
		t.Errorf("domain package %s imported non-stdlib package %s", path, imp)
	}
	if strings.HasPrefix(inModule, "/application") {
		if strings.Contains(imp, "/adapter/") || strings.HasPrefix(imp, "things/api/gen/") || strings.Contains(imp, "/transport/") {
			t.Errorf("application package %s imported forbidden package %s", path, imp)
		}
	}
}
