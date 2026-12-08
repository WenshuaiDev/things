package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/WenshuaiDev/things/internal/infra/postgres"
	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
	"github.com/WenshuaiDev/things/internal/kernel/platform"
)

func runMigrate(args []string, stdout, stderr io.Writer, modules []migrate.Module) int {
	flags := flag.NewFlagSet("platform migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "read and compare the applied schema versions without writing")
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
	plan, err := migrate.New(append([]migrate.Module{platform.Migrations()}, modules...)...)
	if err == nil {
		err = migrateDatabase(ctx, plan, *check, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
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
