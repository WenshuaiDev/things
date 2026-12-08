// Package migrate applies the explicitly assembled, embedded PostgreSQL migrations.
package migrate

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// A module owns migrations/<version>_<description>.sql in its embedded filesystem.
type Module struct {
	ID     string
	Schema string
	Files  fs.FS
}

type script struct {
	module, schema, name, digest, sql string
	version                           int64
}

type modulePlan struct {
	id      string
	scripts []script
}

type Plan struct {
	modules []modulePlan
}

var filename = regexp.MustCompile(`^([0-9]+)_[a-z0-9][a-z0-9_]*\.sql$`)

// New preserves assembly order between modules and orders each module's scripts numerically.
func New(modules ...Module) (*Plan, error) {
	if len(modules) == 0 {
		return nil, errors.New("migration assembly is empty")
	}
	p := &Plan{}
	seen := make(map[string]bool)
	owners := make(map[string]string)
	for _, module := range modules {
		if module.ID == "" || module.Files == nil || seen[module.ID] {
			return nil, fmt.Errorf("missing or duplicate migration module %q", module.ID)
		}
		seen[module.ID] = true
		if owner, exists := owners[module.Schema]; exists || module.Schema == "" {
			return nil, fmt.Errorf("module %s: missing or duplicate schema %q (owner %q)", module.ID, module.Schema, owner)
		}
		owners[module.Schema] = module.ID
		scripts, err := readScripts(module)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", module.ID, err)
		}
		p.modules = append(p.modules, modulePlan{module.ID, scripts})
	}
	return p, nil
}

func readScripts(m Module) ([]script, error) {
	entries, err := fs.ReadDir(m.Files, "migrations")
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("empty migrations directory")
	}
	var scripts []script
	versions := make(map[int64]string)
	for _, entry := range entries {
		name := entry.Name()
		match := filename.FindStringSubmatch(name)
		if entry.IsDir() || match == nil {
			return nil, fmt.Errorf("invalid migration filename %q", name)
		}
		n, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid migration version in %s", name)
		}
		if previous, exists := versions[n]; exists {
			return nil, fmt.Errorf("duplicate migration version %d in %s and %s", n, previous, name)
		}
		versions[n] = name
		body, err := fs.ReadFile(m.Files, "migrations/"+name)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(string(body)) == "" {
			return nil, fmt.Errorf("empty SQL script %s", name)
		}
		scripts = append(scripts, script{
			module: m.ID, schema: m.Schema, version: n, name: name,
			digest: fmt.Sprintf("%x", sha256.Sum256(body)), sql: string(body),
		})
	}
	sort.Slice(scripts, func(i, j int) bool { return scripts[i].version < scripts[j].version })
	return scripts, nil
}

// Versions describes the required structure independently of the platform and plugin versions.
func (p *Plan) Versions() string {
	var versions []string
	for _, m := range p.modules {
		versions = append(versions, fmt.Sprintf("%s=%d", m.id, m.scripts[len(m.scripts)-1].version))
	}
	return strings.Join(versions, ", ")
}
