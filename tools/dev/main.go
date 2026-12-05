package main

import (
	"fmt"
	"os"
	"strings"

	"things/tools/dev/command"
	"things/tools/dev/runner"
)

func main() {
	if err := command.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "[失败]", strings.ReplaceAll(err.Error(), "\n", " "))
		if code, ok := runner.ExitCode(err); ok {
			os.Exit(code)
		}
		os.Exit(1)
	}
}
