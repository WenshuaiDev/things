package main

import (
	"fmt"
	"os"

	"things/tools/dev/command"
	"things/tools/dev/runner"
)

func main() {
	if err := command.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "dev:", err)
		if code, ok := runner.ExitCode(err); ok {
			os.Exit(code)
		}
		os.Exit(1)
	}
}
