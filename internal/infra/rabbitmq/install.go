package rabbitmq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
)

type Account struct {
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
}

type Runner struct {
	Account
	Kind string `json:"kind"`
}

type InstallConfig struct {
	URL           string   `json:"management_url"`
	VHost         string   `json:"vhost"`
	Partitions    int      `json:"partitions"`
	RetentionDays int      `json:"retention_days"`
	Installer     Account  `json:"installer"`
	Gateway       Account  `json:"gateway"`
	Core          Account  `json:"core"`
	Runners       []Runner `json:"runners"`
}

type rights struct {
	Configure string `json:"configure"`
	Write     string `json:"write"`
	Read      string `json:"read"`
}

type role struct {
	account Account
	rights  rights
}

func (c InstallConfig) roles() []role {
	const none = "^$"
	const runtimeResources = `tasks|dead|events|mqtt\.in|task\.[A-Za-z0-9._-]+|dlq\.[A-Za-z0-9._-]+|sub\.[A-Za-z0-9._-]+`
	const apps = `^things\.(` + runtimeResources + `)$`
	const coreIO = `^things\.(raw(-[0-9]+)?|standard(-[0-9]+)?|` + runtimeResources + `)$`
	roles := []role{
		{c.Gateway, rights{Configure: none, Write: `^things\.raw(-[0-9]+)?$`, Read: `^things\.mqtt\.in$`}},
		{c.Core, rights{Configure: apps, Write: coreIO, Read: coreIO}},
	}
	for _, r := range c.Runners {
		read := `^things\.task\.` + regexp.QuoteMeta(r.Kind) + "$"
		roles = append(roles, role{r.Account, rights{Configure: none, Write: none, Read: read}})
	}
	return roles
}

func ReadInstall(path string) (InstallConfig, error) {
	var cfg InstallConfig
	if path == "" {
		return cfg, errors.New("THINGS_RABBITMQ_CONFIG_FILE is required")
	}
	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err = d.Decode(&cfg); err != nil {
		return cfg, err
	}
	if d.Decode(new(any)) != io.EOF {
		return cfg, errors.New("unexpected trailing RabbitMQ configuration")
	}
	return cfg, nil
}

func (c InstallConfig) validate(check bool) error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid RabbitMQ management_url")
	}
	if err := m.ValidateName(c.VHost); err != nil {
		return err
	}
	if c.Partitions < 1 || c.Partitions > 1024 || c.RetentionDays < 1 || c.RetentionDays > 3650 {
		return errors.New("specify 1..1024 partitions and 1..3650 retention days")
	}
	if err := m.ValidateName(c.Installer.User); err != nil {
		return err
	}
	if c.Installer.Password == "" {
		return errors.New("missing installer credential")
	}
	used := map[string]bool{c.Installer.User: true}
	for _, r := range c.roles() {
		if err := m.ValidateName(r.account.User); err != nil {
			return err
		}
		if used[r.account.User] || !check && r.account.Password == "" {
			return errors.New("distinct RabbitMQ accounts with credentials required")
		}
		used[r.account.User] = true
	}
	for _, r := range c.Runners {
		if err := m.ValidateName(r.Kind); err != nil {
			return err
		}
	}
	return nil
}

type manager struct {
	cfg     InstallConfig
	http    *http.Client
	check   bool
	applied int
}

var missing = errors.New("missing RabbitMQ object")

func (a *manager) request(ctx context.Context, method, path string, body, result any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(a.cfg.URL, "/")+"/api/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.SetBasicAuth(a.cfg.Installer.User, a.cfg.Installer.Password)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return fmt.Errorf("%w: %s", missing, path)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("RabbitMQ %s %s: %s", method, path, resp.Status)
	}
	if result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// ensure compares only the declared resource fields. It never replaces an
// incompatible stream, queue, account or binding to make a check pass.
func (a *manager) ensure(ctx context.Context, path string, body, expected map[string]any) error {
	var got map[string]any
	err := a.request(ctx, "GET", path, nil, &got)
	if errors.Is(err, missing) && !a.check {
		if err = a.request(ctx, "PUT", path, body, nil); err != nil {
			return err
		}
		a.applied++
		err = a.request(ctx, "GET", path, nil, &got)
	}
	if err != nil {
		return err
	}
	for k, want := range expected {
		if !reflect.DeepEqual(got[k], want) {
			return fmt.Errorf("RabbitMQ topology drift: %s differs at %s", path, k)
		}
	}
	return nil
}

func (a *manager) account(ctx context.Context, r role) error {
	user := "users/" + r.account.User
	if err := a.ensure(ctx, user, map[string]any{"password": r.account.Password, "tags": ""}, map[string]any{"tags": []any{}}); err != nil {
		return err
	}
	var perms []struct {
		VHost string `json:"vhost"`
	}
	if err := a.request(ctx, "GET", user+"/permissions", nil, &perms); err != nil {
		return err
	}
	for _, p := range perms {
		if p.VHost != a.cfg.VHost {
			return fmt.Errorf("unexpected vhost permission for %s", r.account.User)
		}
	}
	p := map[string]any{"configure": r.rights.Configure, "write": r.rights.Write, "read": r.rights.Read}
	return a.ensure(ctx, "permissions/"+a.cfg.VHost+"/"+r.account.User, p, p)
}

func (a *manager) stream(ctx context.Context, name string) error {
	prefix := "things." + name
	v := a.cfg.VHost + "/"
	ex := map[string]any{
		"type": "direct", "durable": true, "auto_delete": false,
		"arguments": map[string]any{"x-super-stream": true, "x-things-partitions": float64(a.cfg.Partitions)},
	}
	if err := a.ensure(ctx, "exchanges/"+v+prefix, ex, ex); err != nil {
		return err
	}
	route := "bindings/" + v + "e/" + prefix + "/q/"
	var bindings []struct {
		Destination string         `json:"destination"`
		Key         string         `json:"routing_key"`
		Args        map[string]any `json:"arguments"`
		Type        string         `json:"destination_type"`
	}
	if err := a.request(ctx, "GET", "exchanges/"+v+prefix+"/bindings/source", nil, &bindings); err != nil {
		return err
	}
	bound := make(map[int]bool)
	for _, b := range bindings {
		i, err := strconv.Atoi(b.Key)
		if err != nil || i < 0 || i >= a.cfg.Partitions || strconv.Itoa(i) != b.Key || b.Destination != prefix+"-"+b.Key || b.Type != "queue" || !reflect.DeepEqual(b.Args, map[string]any{"x-stream-partition-order": float64(i)}) || bound[i] {
			return fmt.Errorf("RabbitMQ routing drift on %s key %q", prefix, b.Key)
		}
		bound[i] = true
	}
	args := map[string]any{"x-queue-type": "stream", "x-max-age": strconv.Itoa(a.cfg.RetentionDays) + "D"}
	queue := map[string]any{"durable": true, "auto_delete": false, "arguments": args}
	for i := 0; i < a.cfg.Partitions; i++ {
		key := strconv.Itoa(i)
		q := prefix + "-" + key
		if err := a.ensure(ctx, "queues/"+v+q, queue, queue); err != nil {
			return err
		}
		if bound[i] {
			continue
		}
		if a.check {
			return fmt.Errorf("missing binding %s to %s", prefix, q)
		}
		body := map[string]any{"routing_key": key, "arguments": map[string]any{"x-stream-partition-order": i}}
		if err := a.request(ctx, "POST", route+q, body, nil); err != nil {
			return err
		}
		a.applied++
	}
	return nil
}

func Install(ctx context.Context, cfg InstallConfig, check bool) (int, error) {
	if err := cfg.validate(check); err != nil {
		return 0, err
	}
	a := manager{cfg: cfg, check: check, http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if err := a.ensure(ctx, "vhosts/"+cfg.VHost, map[string]any{}, map[string]any{"name": cfg.VHost}); err != nil {
		return a.applied, err
	}
	for _, name := range []string{m.Raw, m.Standard} {
		if err := a.stream(ctx, name); err != nil {
			return a.applied, err
		}
	}
	for _, r := range cfg.roles() {
		if err := a.account(ctx, r); err != nil {
			return a.applied, err
		}
	}
	return a.applied, nil
}
