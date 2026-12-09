package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/WenshuaiDev/things/internal/infra/clickhouse"
	"github.com/WenshuaiDev/things/internal/infra/postgres"
	"github.com/WenshuaiDev/things/internal/infra/rabbitmq"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

func runMigrate(args []string, stdout, stderr io.Writer, assembly *registry.Assembly) int {
	flags := flag.NewFlagSet("platform migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "check installed schemas or messaging topology without writing")
	store := flags.String("store", "postgres", "infrastructure to initialize (postgres, clickhouse or rabbitmq)")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch *store {
	case "postgres":
		err = migrateDatabase(ctx, assembly, *check, stdout)
	case "rabbitmq":
		err = migrateRabbitMQ(ctx, *check, stdout)
	case "clickhouse":
		err = migrateClickHouse(ctx, *check, stdout)
	default:
		fmt.Fprintf(stderr, "unknown migration store %q\n", *store)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func migrateClickHouse(ctx context.Context, check bool, stdout io.Writer) error {
	cfg, err := clickhouse.Options()
	if err != nil {
		return err
	}
	applied, err := clickhouse.Migrate(ctx, cfg, check)
	if err != nil {
		return fmt.Errorf("applied=%d: %w", applied, err)
	}
	if !check {
		fmt.Fprintf(stdout, "applied=%d, ", applied)
	}
	fmt.Fprintf(stdout, "schema matches: timeseries=%d, nodes=%d\n", clickhouse.SchemaVersion, len(cfg.Addr))
	return nil
}

func migrateDatabase(ctx context.Context, assembly *registry.Assembly, check bool, stdout io.Writer) error {
	plan := assembly.Migrations()
	cfg, err := postgres.ConfigFor("migrate")
	if err != nil {
		return err
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	if check {
		if err := plan.Check(ctx, db.SQL()); err != nil {
			return err
		}
		if _, err := assembly.Open(ctx, db, registry.Conditions{}); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "schema matches: %s\n", plan.Versions())
		return nil
	}
	count, err := plan.Apply(ctx, db.SQL())
	if err == nil {
		err = assembly.Install(ctx, db)
	}
	if err != nil {
		return fmt.Errorf("applied=%d: %w", count, err)
	}
	fmt.Fprintf(stdout, "applied=%d, schema matches: %s\n", count, plan.Versions())
	return nil
}

func migrateRabbitMQ(ctx context.Context, check bool, stdout io.Writer) error {
	cfg, err := rabbitmq.ReadInstall(os.Getenv("THINGS_RABBITMQ_CONFIG_FILE"))
	if err != nil {
		return err
	}
	applied, err := rabbitmq.Install(ctx, cfg, check)
	if err != nil {
		return fmt.Errorf("applied=%d: %w", applied, err)
	}
	if !check {
		fmt.Fprintf(stdout, "applied=%d, ", applied)
	}
	fmt.Fprintf(stdout, "topology matches: raw=%d, standard=%d, runtime accounts=%d\n", cfg.Partitions, cfg.Partitions, len(cfg.Runners)+2)
	return nil
}
