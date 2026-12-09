package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/connection"
	"github.com/go-kratos/kratos/v3/config"
	"github.com/go-kratos/kratos/v3/config/env"
	"github.com/go-kratos/kratos/v3/config/file"
	"github.com/go-kratos/kratos/v3/encoding"
)

type settings map[string]string

const startupKeys = "roles http_addr grpc_addr internal_addr probe_interval probe_timeout shutdown_timeout postgres_dsn postgres_dsn_file postgres_api_max_open postgres_pipeline_max_open postgres_worker_max_open clickhouse_dsn clickhouse_dsn_file rabbitmq_stream_url rabbitmq_stream_url_file rabbitmq_amqp_url rabbitmq_amqp_url_file rabbitmq_partitions valkey_url valkey_url_file gateway_rules_file gateway_spool_dir"

func decodeSetting(kv *config.KeyValue, target map[string]any) error {
	keys := strings.Fields(startupKeys)
	if kv.Format == "" {
		key := strings.ToLower(kv.Key)
		if slices.Contains(keys, key) {
			target[key] = string(kv.Value)
		}
		return nil
	}
	format := kv.Format
	if format == "yml" {
		format = "yaml"
	}
	codec := encoding.GetCodec(format)
	if codec == nil || (kv.Format != "yaml" && kv.Format != "json" && kv.Format != "yml") {
		return errors.New("startup configuration requires a YAML or JSON file")
	}
	var values map[string]any
	if err := codec.Unmarshal(kv.Value, &values); err != nil {
		return errors.New("invalid startup configuration syntax")
	}
	for key, v := range values {
		if !slices.Contains(keys, key) {
			return fmt.Errorf("unknown startup setting %q", key)
		}
		switch v.(type) {
		case string, int, float64:
			target[key] = fmt.Sprint(v)
		default:
			return fmt.Errorf("expected a scalar value for %s", key)
		}
	}
	return nil
}

func loadSettings(path string) (settings, error) {
	var sources []config.Source
	if path != "" {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("startup configuration must be a regular file")
		}
		sources = append(sources, file.NewSource(path))
	}
	sources = append(sources, env.NewSource("THINGS_"))
	// Credentials may contain literal dollar signs. Startup settings are a snapshot.
	c := config.New(config.WithSource(sources...), config.WithDecoder(decodeSetting), config.WithResolver(func(map[string]any) error { return nil }))
	defer c.Close()
	if err := c.Load(); err != nil {
		return nil, err
	}
	var values settings
	if err := c.Scan(&values); err != nil {
		return nil, err
	}
	// A direct value and its mounted file configure the same credential.
	// Selecting either in the environment supersedes both forms in the file.
	for _, key := range strings.Fields("postgres_dsn clickhouse_dsn rabbitmq_stream_url rabbitmq_amqp_url valkey_url") {
		envKey := "THINGS_" + strings.ToUpper(key)
		direct, hasDirect := os.LookupEnv(envKey)
		file, hasFile := os.LookupEnv(envKey + "_FILE")
		if hasDirect || hasFile {
			values[key], values[key+"_file"] = direct, file
		}
	}
	return values, nil
}

func (s settings) lookup(key string) (string, bool) {
	v, ok := s[strings.ToLower(strings.TrimPrefix(key, "THINGS_"))]
	return v, ok
}

func (s settings) secret(key string) (string, error) {
	return connection.Secret("THINGS_"+strings.ToUpper(key), s[key], s[key+"_file"])
}

type startOptions struct {
	settings                         settings
	roles                            []string
	httpAddr, grpcAddr, internalAddr string
	interval, timeout, shutdown      time.Duration
	standalone                       bool
}

func parseStart(command string, args []string, output io.Writer) (startOptions, error) {
	var o startOptions
	flags := flag.NewFlagSet("platform "+command, flag.ContinueOnError)
	flags.SetOutput(output)
	path := flags.String("config", os.Getenv("THINGS_CONFIG"), "startup YAML or JSON file")
	flags.String("internal-addr", "", "internal diagnostics listen address")
	if command == "server" {
		flags.String("roles", "", "comma-separated api,pipeline,worker roles")
		flags.String("http-addr", "", "business HTTP listen address")
		flags.String("grpc-addr", "", "business gRPC listen address")
	}
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	if flags.NArg() > 0 {
		return o, errors.New("unexpected positional arguments")
	}
	values, err := loadSettings(*path)
	if err != nil {
		return o, err
	}
	o.settings = values
	flags.Visit(func(f *flag.Flag) {
		if f.Name != "config" {
			values[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		}
	})
	value := func(key, fallback string) string {
		if v, ok := values[key]; ok {
			return v
		}
		return fallback
	}
	o.roles = []string{"gateway"}
	if command == "gateway" && value("roles", "gateway") != "gateway" {
		return o, errors.New("gateway accepts only the gateway role")
	}
	if command == "server" {
		_, selected := values["roles"]
		o.standalone = !selected && *path == "" && values["postgres_dsn"] == "" && values["postgres_dsn_file"] == ""
		o.roles = nil
		for _, name := range strings.Split(value("roles", "api"), ",") {
			name = strings.TrimSpace(name)
			if (name != "api" && name != "pipeline" && name != "worker") || slices.Contains(o.roles, name) {
				return o, fmt.Errorf("invalid or repeated server role %q", name)
			}
			o.roles = append(o.roles, name)
		}
	}
	o.httpAddr = value("http_addr", "127.0.0.1:8000")
	o.grpcAddr = value("grpc_addr", "127.0.0.1:9000")
	o.internalAddr = value("internal_addr", "127.0.0.1:9100")
	addrs := []string{o.internalAddr}
	if slices.Contains(o.roles, "api") {
		addrs = append(addrs, o.httpAddr, o.grpcAddr)
	}
	for _, addr := range addrs {
		if _, port, err := net.SplitHostPort(addr); err != nil || port == "" {
			return o, errors.New("listen address must contain a host and port")
		}
	}
	for _, duration := range []struct {
		key, fallback string
		dest          *time.Duration
	}{
		{"probe_interval", "2s", &o.interval}, {"probe_timeout", "3s", &o.timeout}, {"shutdown_timeout", "8s", &o.shutdown},
	} {
		d, err := time.ParseDuration(value(duration.key, duration.fallback))
		if err != nil || d <= 0 {
			return o, fmt.Errorf("%s must be a positive duration", duration.key)
		}
		*duration.dest = d
	}
	return o, nil
}
