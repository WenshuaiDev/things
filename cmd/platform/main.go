package main

import (
	"fmt"
	"io"
	"os"

	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, releaseModules(), registry.Conditions{}))
}

func run(args []string, stdout, stderr io.Writer, modules []module.Descriptor, conditions registry.Conditions) int {
	if len(args) > 0 && (args[0] == "migrate" || args[0] == "server" || args[0] == "registry") {
		assembly, err := registry.New(modules...)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		switch args[0] {
		case "migrate":
			return runMigrate(args[1:], stdout, stderr, assembly)
		case "server":
			return runServer(args[1:], stderr, assembly, conditions)
		case "registry":
			return runRegistry(args[1:], stdout, stderr, assembly, conditions)
		}
	}
	if len(args) != 1 || args[0] != "version" {
		fmt.Fprintln(stderr, "usage: platform version | server [--http-addr addr] [--grpc-addr addr] | migrate [--store postgres|clickhouse|rabbitmq] [--check] | registry [--slot name]")
		return 2
	}
	info := buildinfo.Current()
	fmt.Fprintf(stdout, "platform %s\ncommit %s\n", info.Version, info.Commit)
	return 0
}
