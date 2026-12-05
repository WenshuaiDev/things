package configgen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	"things/internal/platform/config"
	"things/internal/services/apiserver"
	"things/internal/services/worker"
)

var schemas = map[string]func() any{
	"apiserver": func() any { return &apiserver.Config{} },
	"worker":    func() any { return &worker.Config{} },
}

// ServiceResult records completed writes even if a later write for this service fails.
type ServiceResult struct {
	Service      string
	Index, Total int
	Written      []string
	Err          error
}

func (r *ServiceResult) write(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	r.Written = append(r.Written, path)
	return nil
}

func Generate(configs, out, env, svcFilter string, check bool, report func(ServiceResult)) error {
	if env == "base" {
		return fmt.Errorf("unknown env %q", env)
	}
	if st, err := os.Stat(filepath.Join(configs, env)); err != nil || !st.IsDir() {
		return fmt.Errorf("unknown env %q", env)
	}
	declared, err := loadServices(filepath.Join(configs, "services.yaml"))
	if err != nil {
		return err
	}
	names := make([]string, 0, len(declared))
	for name := range declared {
		if svcFilter == "" || svcFilter == name {
			names = append(names, name)
		}
	}
	if svcFilter != "" {
		if _, ok := declared[svcFilter]; !ok {
			return fmt.Errorf("unknown service %q", svcFilter)
		}
	}
	sort.Strings(names)
	var errs []error
	for i, svc := range names {
		result := ServiceResult{Service: svc, Index: i + 1, Total: len(names)}
		result.Err = generateService(configs, out, env, declared[svc], check, &result)
		if result.Err != nil {
			errs = append(errs, fmt.Errorf("%s/%s: %w", env, svc, result.Err))
		}
		if report != nil {
			report(result)
		}
	}
	return errors.Join(errs...)
}

func loadServices(path string) (map[string][]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var services map[string][]string
	if err := yaml.Unmarshal(b, &services); err != nil {
		return nil, fmt.Errorf("parse services.yaml: %w", err)
	}
	return services, nil
}

func generateService(configs, out, env string, fragments []string, check bool, result *ServiceResult) error {
	svc := result.Service
	merged := map[string]interface{}{}
	var sources []string
	add := func(rel string, required bool, fragment string) error {
		m, ok, err := readMap(filepath.Join(configs, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if !ok {
			if required {
				return fmt.Errorf("declared fragment %q missing from base/common", fragment)
			}
			return nil
		}
		if fragment != "" {
			if len(m) != 1 {
				return fmt.Errorf("common fragment %s must have exactly top-level key %q", rel, fragment)
			}
			if _, ok := m[fragment]; !ok {
				return fmt.Errorf("common fragment %s must have exactly top-level key %q", rel, fragment)
			}
		}
		deepMerge(merged, m)
		sources = append(sources, rel)
		return nil
	}

	for _, fragment := range fragments {
		if err := add("base/common/"+fragment+".yaml", true, fragment); err != nil {
			return err
		}
	}
	if err := add("base/"+svc+".yaml", false, ""); err != nil {
		return err
	}
	for _, fragment := range fragments {
		if err := add(env+"/common/"+fragment+".yaml", false, fragment); err != nil {
			return err
		}
	}
	if err := add(env+"/"+svc+".yaml", false, ""); err != nil {
		return err
	}

	if svc == "web" {
		if err := validateWeb(merged); err != nil {
			return err
		}
	} else {
		factory, ok := schemas[svc]
		if !ok {
			return fmt.Errorf("service %q has no registered config schema", svc)
		}
		if err := validateConfig(merged, factory()); err != nil {
			return err
		}
	}
	if check {
		return nil
	}

	dir := filepath.Join(out, env)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	header := "# env: " + env + "\n# service: " + svc + "\n# sources:\n"
	for _, source := range sources {
		header += "#   - " + source + "\n"
	}
	if svc == "web" {
		text := header + dotenv(merged)
		if err := result.write(filepath.Join(dir, "web.env"), []byte(text)); err != nil {
			return err
		}
		return result.write(filepath.Join("web", ".env.local"), []byte(dotenv(merged)))
	}
	b, err := yaml.Marshal(merged)
	if err != nil {
		return err
	}
	return result.write(filepath.Join(dir, svc+".yaml"), append([]byte(header), b...))
}

func readMap(path string) (map[string]interface{}, bool, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var value interface{}
	if err := yaml.Unmarshal(b, &value); err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", path, err)
	}
	if value == nil {
		return map[string]interface{}{}, true, nil
	}
	m, err := asMap(value)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", path, err)
	}
	return m, true, nil
}

func asMap(value interface{}) (map[string]interface{}, error) {
	m, ok := value.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("top-level YAML value must be a map")
	}
	return normalizeMap(m), nil
}

func normalizeMap(in map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = normalize(v)
	}
	return out
}

func normalize(value interface{}) interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		return normalizeMap(v)
	case []interface{}:
		out := make([]interface{}, len(v))
		for i := range v {
			out[i] = normalize(v[i])
		}
		return out
	default:
		return v
	}
}

func deepMerge(dst, src map[string]interface{}) {
	for key, sv := range src {
		if sm, ok := sv.(map[string]interface{}); ok {
			if dm, ok := dst[key].(map[string]interface{}); ok {
				deepMerge(dm, sm)
				continue
			}
		}
		dst[key] = sv
	}
}

func validateConfig(merged map[string]interface{}, out any) error {
	b, err := yaml.Marshal(merged)
	if err != nil {
		return err
	}
	if err := config.Decode(b, out); err != nil {
		return fmt.Errorf("strict schema validation failed: %w", err)
	}
	return nil
}

func validateWeb(merged map[string]interface{}) error {
	for key, value := range merged {
		if !strings.HasPrefix(key, "VITE_") {
			return fmt.Errorf("web config key %q must start with VITE_", key)
		}
		switch value.(type) {
		case string, int, int64, float64, bool:
		default:
			return fmt.Errorf("web config key %q must have a scalar value", key)
		}
	}
	return nil
}

func dotenv(merged map[string]interface{}) string {
	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=%v\n", key, merged[key])
	}
	return b.String()
}
