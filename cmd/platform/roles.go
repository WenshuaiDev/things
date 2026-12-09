package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/WenshuaiDev/things/internal/gateway"
	"github.com/WenshuaiDev/things/internal/infra/cache/valkey"
	"github.com/WenshuaiDev/things/internal/infra/clickhouse"
	"github.com/WenshuaiDev/things/internal/infra/postgres"
	"github.com/WenshuaiDev/things/internal/infra/rabbitmq"
	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	"github.com/go-kratos/kratos/v3"
	"github.com/go-kratos/kratos/v3/transport"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
)

func (r *role) configure(o startOptions, assembly *registry.Assembly, conditions registry.Conditions) error {
	s := o.settings
	if r.name == "gateway" {
		local, err := gateway.NewLocal(s["gateway_rules_file"], s["gateway_spool_dir"])
		if err != nil {
			return err
		}
		r.add("local_rules", false, local.CheckRules)
		r.add("spool", false, local.CheckSpool)
		r.backlog = local.PendingSegments
	} else {
		cfg, err := postgres.ConfigFrom(r.name, s.lookup)
		if err != nil {
			return err
		}
		var db *postgres.DB
		// This probe alone owns the pool until the monitor joins during shutdown.
		r.closeResources = func() {
			if db != nil {
				_ = db.Close()
			}
		}
		r.add("postgres", false, func(ctx context.Context) error {
			if db == nil {
				open, err := postgres.Open(ctx, cfg)
				if err != nil {
					return errors.New("PostgreSQL authentication or connection unavailable")
				}
				db = open
			}
			if err := assembly.Migrations().Check(ctx, db.SQL()); err != nil {
				return err
			}
			index, err := assembly.Open(ctx, db, conditions)
			if err != nil {
				return err
			}
			r.index.Store(index)
			return nil
		})
	}
	switch r.name {
	case "gateway", "pipeline":
		endpoint, err := s.secret("rabbitmq_stream_url")
		if err != nil {
			return err
		}
		if err := rabbitmq.ValidateEndpoint(endpoint, true); err != nil {
			return err
		}
		partitions := 1
		if v, ok := s["rabbitmq_partitions"]; ok {
			partitions, err = strconv.Atoi(v)
			if err != nil || partitions < 1 || partitions > 1024 {
				return errors.New("rabbitmq_partitions must be 1..1024")
			}
		}
		r.add("rabbitmq_stream", r.name == "gateway", func(ctx context.Context) error {
			return rabbitmq.CheckStreams(ctx, endpoint, partitions, r.name == "pipeline")
		})
		if r.name == "pipeline" {
			dsn, err := s.secret("clickhouse_dsn")
			if err != nil {
				return err
			}
			opts, err := clickhouse.ParseOptions(dsn)
			if err != nil {
				return err
			}
			r.add("clickhouse", false, func(ctx context.Context) error {
				_, err := clickhouse.Migrate(ctx, opts, true)
				return err
			})
		}
	case "worker":
		endpoint, err := s.secret("rabbitmq_amqp_url")
		if err != nil {
			return err
		}
		if err := rabbitmq.ValidateEndpoint(endpoint, false); err != nil {
			return err
		}
		bindings := assembly.WorkerBindings()
		r.add("rabbitmq_amqp", false, func(ctx context.Context) error {
			var tasks, subscriptions []string
			index := r.index.Load()
			if len(bindings) > 0 && index == nil {
				return errors.New("waiting for installed worker bindings")
			}
			for _, binding := range bindings {
				if !index.AllowsWork(binding) {
					continue
				}
				if binding.Event == "" {
					tasks = append(tasks, binding.ID)
				} else {
					subscriptions = append(subscriptions, binding.ID)
				}
			}
			return rabbitmq.CheckAMQP(ctx, endpoint, tasks, subscriptions)
		})
		cacheURL, err := s.secret("valkey_url")
		if err != nil {
			return err
		}
		opts, err := valkey.Options(cacheURL)
		if err != nil {
			return err
		}
		r.add("valkey", false, func(ctx context.Context) error { return valkey.Ping(ctx, opts) })
		if len(bindings) != 0 {
			queues, err := rabbitmq.OpenQueues(r.workCtx, endpoint)
			if err != nil {
				return err
			}
			closeDB := r.closeResources
			r.closeResources = func() { _ = queues.Close(); closeDB() }
			for _, binding := range bindings {
				r.states[receiverName(binding)] = dependencyState{Required: true, Reason: "waiting for installed worker bindings"}
				r.consumers = append(r.consumers, func(ctx context.Context) { r.consume(ctx, queues, binding, o.interval) })
			}
		}
	}
	return nil
}

func runRoles(command string, args []string, stdout, stderr io.Writer, assembly *registry.Assembly, conditions registry.Conditions) int {
	handler := slog.NewJSONHandler(stdout, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		// Kratos attaches raw file contents to configuration decoding errors.
		if a.Key == "value" {
			return slog.Attr{}
		}
		return a
	}})
	logger := slog.New(handler)
	slog.SetDefault(logger)
	o, err := parseStart(command, args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	p := &processes{}
	defer p.close()
	var servers []transport.Server
	for _, name := range o.roles {
		r := newRole(name, logger)
		p.roles = append(p.roles, r)
		if o.standalone {
			r.index.Store(assembly.Compiled(registry.Conditions{}))
		} else if err := r.configure(o, assembly, conditions); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", name, err)
			return 2
		}
		if name == "api" {
			// Transport bindings are compiled. The live authorization index comes
			// from PostgreSQL and is consulted only after readiness admits a call.
			mount := assembly.Compiled(registry.Conditions{})
			h, g := apiServers(o.httpAddr, o.grpcAddr, mount, r, o.standalone)
			servers = append(servers, h, g)
		}
	}
	if !o.standalone {
		diagnostics := khttp.NewServer(khttp.Address(o.internalAddr))
		diagnostics.HandlePrefix("/", p.diagnostics())
		servers = append(servers, diagnostics)
	}
	log := logger.With("roles", strings.Join(o.roles, ","))
	app := kratos.New(kratos.Name("things"), kratos.Version(buildinfo.Current().Version), kratos.Logger(log),
		kratos.Server(servers...), kratos.StopTimeout(o.shutdown),
		kratos.AfterStart(func(context.Context) error {
			p.start(o.interval, o.timeout)
			log.Info("process started", "version_only", o.standalone)
			return nil
		}),
		kratos.BeforeStop(func(context.Context) error { p.drain(o.shutdown); return nil }),
	)
	if err := app.Run(); err != nil {
		log.Error("process stopped", "error", err)
		return 1
	}
	log.Info("process stopped")
	return 0
}
