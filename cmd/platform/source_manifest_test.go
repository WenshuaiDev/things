//go:build !things_required && !postgres_integration

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/modules/example"
	"github.com/WenshuaiDev/things/internal/modules/example/service"
)

// Compare the compiled assembly with the same package-level manifests the CI
// scanner reads. Test-only condition changes are applied after this comparison.
func TestModuleManifests(t *testing.T) {
	compiled := make(map[string]module.Descriptor)
	for _, d := range append(releaseModules(), example.Descriptor(service.Service{}, nil)) {
		compiled[d.ID] = d
	}
	for _, area := range []string{"kernel", "modules"} {
		paths, err := filepath.Glob(filepath.Join("..", "..", "internal", area, "*", "module.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var want module.Descriptor
			if err := json.Unmarshal(body, &want); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			got, ok := compiled[want.ID]
			if !ok || got.Version != want.Version || got.Schema != want.Schema || got.Required != want.Required ||
				!slices.Equal(got.Dependencies, want.Dependencies) {
				t.Fatalf("%s: compiled module %q does not match its boundary declaration", path, want.ID)
			}
			source := os.DirFS(filepath.Dir(path))
			files, err := fs.Glob(source, "migrations/*.sql")
			if err != nil {
				t.Fatal(err)
			}
			embedded, err := fs.Glob(got.Migrations, "migrations/*.sql")
			if err != nil || !slices.Equal(embedded, files) {
				t.Fatalf("%s: embedded migrations %v, expected %v: %v", path, embedded, files, err)
			}
			for _, file := range files {
				actual, err := fs.ReadFile(got.Migrations, file)
				if err != nil {
					t.Fatal(err)
				}
				expected, err := fs.ReadFile(source, file)
				if err != nil || !bytes.Equal(actual, expected) {
					t.Fatalf("%s: embedded SQL differs from %s: %v", path, file, err)
				}
			}
			delete(compiled, want.ID)
		}
	}
	if len(compiled) != 0 {
		t.Fatal("compiled modules missing source manifests:", compiled)
	}
}
