package main

import (
	"fmt"
	"io"
	"os"

	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
	"github.com/WenshuaiDev/things/internal/kernel/platform"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, platform.Migrations()))
}

func run(args []string, stdout, stderr io.Writer, modules ...migrate.Module) int {
	if len(args) > 0 && args[0] == "migrate" {
		return runMigrate(args[1:], stdout, stderr, modules)
	}
	if len(args) > 0 && args[0] == "server" {
		return runServer(args[1:], stderr)
	}
	if len(args) != 1 || args[0] != "version" {
		fmt.Fprintln(stderr, "usage: platform version | server [--http-addr addr] [--grpc-addr addr] | migrate [--store postgres|clickhouse|rabbitmq] [--check]")
		return 2
	}
	info := buildinfo.Current()
	fmt.Fprintf(stdout, "platform %s\ncommit %s\n", info.Version, info.Commit)
	return 0
}
