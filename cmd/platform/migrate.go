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
	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
)

func runMigrate(args []string, stdout, stderr io.Writer, modules []migrate.Module) int {
	flags := flag.NewFlagSet("platform migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "read and compare the applied schema versions without writing")
	store := flags.String("store", "postgres", "database to migrate (postgres or clickhouse)")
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
		var plan *migrate.Plan
		plan, err = migrate.New(modules...)
		if err == nil {
			err = migrateDatabase(ctx, plan, *check, stdout)
		}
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

func migrateDatabase(ctx context.Context, plan *migrate.Plan, check bool, stdout io.Writer) error {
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
		fmt.Fprintf(stdout, "schema matches: %s\n", plan.Versions())
		return nil
	}
	count, err := plan.Apply(ctx, db.SQL())
	if err != nil {
		return fmt.Errorf("applied=%d: %w", count, err)
	}
	fmt.Fprintf(stdout, "applied=%d, schema matches: %s\n", count, plan.Versions())
	return nil
}
