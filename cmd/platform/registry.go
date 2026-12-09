package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/WenshuaiDev/things/internal/infra/postgres"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

func readRegistry(ctx context.Context, assembly *registry.Assembly, conditions registry.Conditions, role string) (*registry.Registry, error) {
	cfg, err := postgres.ConfigFor(role)
	if err != nil {
		return nil, err
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return assembly.Open(ctx, db, conditions)
}

func runRegistry(args []string, stdout, stderr io.Writer, assembly *registry.Assembly, conditions registry.Conditions) int {
	flags := flag.NewFlagSet("platform registry", flag.ContinueOnError)
	flags.SetOutput(stderr)
	slot := flags.String("slot", "", "only show effective contributions for this slot")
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
	index, err := readRegistry(context.Background(), assembly, conditions, "migrate")
	if err == nil {
		err = json.NewEncoder(stdout).Encode(index.Report(*slot))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
