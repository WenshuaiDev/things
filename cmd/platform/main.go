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
	// The device-facing path never constructs module declarations or a registry.
	if len(os.Args) > 1 && os.Args[1] == "gateway" {
		os.Exit(runRoles("gateway", os.Args[2:], os.Stdout, os.Stderr, nil, registry.Conditions{}))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, releaseModules(), registry.Conditions{}))
}

func run(args []string, stdout, stderr io.Writer, modules []module.Descriptor, conditions registry.Conditions) int {
	if len(args) > 0 && args[0] == "admin" {
		if len(args) > 1 && args[1] == "registry" {
			args = args[1:]
		} else {
			fmt.Fprintln(stderr, "usage: platform admin registry [--slot name]")
			if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
				return 0
			}
			return 2
		}
	}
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
			return runRoles("server", args[1:], stdout, stderr, assembly, conditions)
		case "registry":
			return runRegistry(args[1:], stdout, stderr, assembly, conditions)
		}
	}
	if len(args) != 1 || args[0] != "version" {
		fmt.Fprintln(stderr, "usage: platform version | server [--roles api,pipeline,worker] [--config file] | gateway [--config file] | migrate [--store postgres|clickhouse|rabbitmq] [--check] | admin registry [--slot name] | registry [--slot name]")
		return 2
	}
	info := buildinfo.Current()
	fmt.Fprintf(stdout, "platform %s\ncommit %s\n", info.Version, info.Commit)
	return 0
}
