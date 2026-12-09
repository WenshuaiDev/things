// Package registry assembles, validates and indexes compiled modules.
package registry

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

type definition struct {
	module.Descriptor
	Routes []module.Route `json:"routes,omitempty"`
}

type Assembly struct {
	modules []definition // dependencies first
	plan    *migrate.Plan
}

func (a *Assembly) Migrations() *migrate.Plan { return a.plan }

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*([.-][a-z0-9]+)*$`)
var pathVariable = regexp.MustCompile(`\{[^{}]+\}`)

// Google HTTP templates select a handler by method, literals and wildcard
// segments. The name of the request field that receives a capture is immaterial.
func httpRouteKey(binding string) string {
	method, template, _ := strings.Cut(binding, " ")
	shape := pathVariable.ReplaceAllStringFunc(template, func(variable string) string {
		_, pattern, explicit := strings.Cut(variable[1:len(variable)-1], "=")
		if !explicit {
			return "{*}"
		}
		segments := strings.Split(pattern, "/")
		for i, segment := range segments {
			if segment == "*" || segment == "**" {
				segments[i] = "{" + segment + "}"
			}
		}
		return strings.Join(segments, "/")
	})
	return strings.ToUpper(method) + " " + path.Clean(shape)
}

// Kratos matches HTTP bindings in registration order. A literal endpoint must
// keep its owner when an edition adds a service with a matching template.
func checkLiteralRoutes(modules []definition) error {
	type endpoint struct{ method, path, location string }
	var literals []endpoint
	type template struct {
		pattern  *regexp.Regexp
		location string
	}
	patterns := map[string][]template{}
	wildcards := strings.NewReplacer(`\{\*\}`, "[^/]+", `\{\*\*\}`, ".*")
	for _, d := range modules {
		for _, route := range d.Routes {
			for _, binding := range route.HTTP {
				method, path, _ := strings.Cut(httpRouteKey(binding), " ")
				location := d.ID + " " + route.Operation + " " + binding
				if strings.Contains(path, "{") {
					re := regexp.MustCompile("^" + wildcards.Replace(regexp.QuoteMeta(path)) + "$")
					patterns[method] = append(patterns[method], template{re, location})
				} else {
					literals = append(literals, endpoint{method, path, location})
				}
			}
		}
	}
	for _, literal := range literals {
		for _, pattern := range patterns[literal.method] {
			if pattern.pattern.MatchString(literal.path) {
				return fmt.Errorf("ambiguous HTTP bindings: %s overlaps %s", literal.location, pattern.location)
			}
		}
	}
	return nil
}

func unique(seen map[string]string, key, location string) error {
	if previous, ok := seen[key]; ok {
		return fmt.Errorf("%s: duplicate %q (first at %s)", location, key, previous)
	}
	seen[key] = location
	return nil
}

func names(values []string, location string) error {
	seen := map[string]string{}
	for i, value := range values {
		pos := fmt.Sprintf("%s[%d]", location, i)
		if !identifier.MatchString(value) {
			return fmt.Errorf("%s: invalid identifier %q", pos, value)
		}
		if err := unique(seen, value, pos); err != nil {
			return err
		}
	}
	return nil
}

// New validates the entire assembly before a database or either transport is touched.
func New(descriptors ...module.Descriptor) (*Assembly, error) {
	byID := make(map[string]module.Descriptor, len(descriptors))
	locations := map[string]string{}
	for i, d := range descriptors {
		pos := fmt.Sprintf("manifest[%d] (%s)", i, d.ID)
		if !identifier.MatchString(d.ID) || strings.TrimSpace(d.Version) == "" {
			return nil, fmt.Errorf("%s: invalid module ID or version", pos)
		}
		if err := unique(locations, d.ID, pos); err != nil {
			return nil, err
		}
		if err := names(d.Dependencies, pos+".dependencies"); err != nil {
			return nil, err
		}
		if err := names(d.Runtimes, pos+".runtimes"); err != nil {
			return nil, err
		}
		if err := names(d.Permissions, pos+".permissions"); err != nil {
			return nil, err
		}
		// Keep the validated assembly independent of the caller's manifest slices.
		d.Dependencies = slices.Clone(d.Dependencies)
		d.Runtimes = slices.Clone(d.Runtimes)
		d.Services = slices.Clone(d.Services)
		d.Tasks = slices.Clone(d.Tasks)
		d.Subscriptions = slices.Clone(d.Subscriptions)
		d.Permissions = slices.Clone(d.Permissions)
		d.Contributions = slices.Clone(d.Contributions)
		byID[d.ID] = d
	}
	order, err := dependencyOrder(byID, locations)
	if err != nil {
		return nil, err
	}
	a := &Assembly{}
	seen := map[string]string{}
	var migrations []migrate.Module
	for _, id := range order {
		d := byID[id]
		def, err := validateEntries(d, seen)
		if err != nil {
			return nil, err
		}
		a.modules = append(a.modules, def)
		migrations = append(migrations, migrate.Module{ID: d.ID, Schema: d.Schema, Files: d.Migrations})
	}
	if err := checkLiteralRoutes(a.modules); err != nil {
		return nil, err
	}
	a.plan, err = migrate.New(migrations...)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func dependencyOrder(byID map[string]module.Descriptor, locations map[string]string) ([]string, error) {
	var order, path []string
	done := map[string]bool{}
	var visit func(string) error
	visit = func(id string) error {
		if done[id] {
			return nil
		}
		if i := slices.Index(path, id); i >= 0 {
			return fmt.Errorf("%s.dependencies: cycle %s -> %s", locations[id], strings.Join(path[i:], " -> "), id)
		}
		path = append(path, id)
		d := byID[id]
		for i, key := range d.Dependencies {
			dep, ok := byID[key]
			if !ok {
				return fmt.Errorf("%s.dependencies[%d]: unknown module %q", locations[id], i, key)
			}
			if d.Required && !dep.Required {
				return fmt.Errorf("%s.dependencies[%d]: required module depends on optional %s", locations[id], i, key)
			}
			if err := visit(key); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		done[id] = true
		order = append(order, id)
		return nil
	}
	var ids []string
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	base, ok := byID[module.BaseID]
	if !ok || !base.Required {
		return nil, fmt.Errorf("manifest: bootstrap module %s must be present and required", module.BaseID)
	}
	if err := visit(module.BaseID); err != nil {
		return nil, err
	}
	if len(base.Dependencies) > 0 {
		return nil, fmt.Errorf("%s.dependencies: bootstrap module cannot depend on %s", locations[module.BaseID], strings.Join(base.Dependencies, ", "))
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func validateEntries(d module.Descriptor, seen map[string]string) (definition, error) {
	def := definition{Descriptor: d}
	for i, svc := range d.Services {
		pos := fmt.Sprintf("%s.services[%d]", d.ID, i)
		routes, err := svc.Routes()
		if err != nil {
			return def, fmt.Errorf("%s: %w", pos, err)
		}
		for _, r := range routes {
			if err := unique(seen, "rpc "+r.Operation, pos); err != nil {
				return def, err
			}
			for _, b := range r.HTTP {
				if err := unique(seen, "http "+httpRouteKey(b), pos+" "+r.Operation+" "+b); err != nil {
					return def, err
				}
			}
		}
		if err := unique(seen, "service "+svc.Name(), pos); err != nil {
			return def, err
		}
		def.Routes = append(def.Routes, routes...)
	}
	for i, t := range d.Tasks {
		pos := fmt.Sprintf("%s.tasks[%d] (%s)", d.ID, i, t.ID)
		if err := messaging.ValidateName(t.ID); err != nil {
			return def, fmt.Errorf("%s.id: %w", pos, err)
		}
		if !identifier.MatchString(t.ID) || !module.ValidCategory(t.Category) || t.Handle == nil {
			return def, fmt.Errorf("%s: invalid task ID, category or handler", pos)
		}
		if err := unique(seen, "task "+t.ID, pos); err != nil {
			return def, err
		}
	}
	for i, s := range d.Subscriptions {
		pos := fmt.Sprintf("%s.subscriptions[%d] (%s)", d.ID, i, s.ID)
		if err := messaging.ValidateName(s.ID); err != nil {
			return def, fmt.Errorf("%s.id: %w", pos, err)
		}
		if err := messaging.ValidateName(s.Event); err != nil {
			return def, fmt.Errorf("%s.event: %w", pos, err)
		}
		if !identifier.MatchString(s.ID) || !identifier.MatchString(s.Event) || !module.ValidCategory(s.Category) || s.Handle == nil {
			return def, fmt.Errorf("%s: invalid subscription ID, event, category or handler", pos)
		}
		if err := unique(seen, "subscription "+s.ID, pos); err != nil {
			return def, err
		}
	}
	for _, p := range d.Permissions {
		if err := unique(seen, "permission "+p, d.ID); err != nil {
			return def, err
		}
	}
	for i, c := range d.Contributions {
		pos := fmt.Sprintf("%s.contributions[%d] (%s)", d.ID, i, c.ID)
		if !identifier.MatchString(c.ID) || strings.TrimSpace(c.Version) == "" || !identifier.MatchString(c.Slot) || strings.TrimSpace(c.Title) == "" {
			return def, fmt.Errorf("%s: invalid contribution", pos)
		}
		if c.Permission != "" && !slices.Contains(d.Permissions, c.Permission) {
			return def, fmt.Errorf("%s: undeclared permission %q", pos, c.Permission)
		}
		if err := unique(seen, "contribution "+c.ID, pos); err != nil {
			return def, err
		}
	}
	return def, nil
}
