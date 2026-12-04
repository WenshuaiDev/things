package command

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCommandTree(t *testing.T) {
	root := NewRoot()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		if strings.TrimSpace(cmd.Short) == "" {
			t.Errorf("command %q has empty Short", cmd.CommandPath())
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)

	for _, path := range []string{
		"dev init",
		"dev up",
		"dev run",
		"dev build",
		"dev config",
		"dev config check",
		"dev api",
		"dev api check",
		"dev test",
		"dev lint",
		"dev fmt",
		"dev web dev",
		"dev web build",
		"dev clean",
	} {
		parts := strings.Split(strings.TrimPrefix(path, "dev "), " ")
		cmd, _, err := root.Find(parts)
		if err != nil || cmd == nil || cmd.CommandPath() != path {
			t.Errorf("command path %q not found (cmd=%v err=%v)", path, cmd, err)
		}
	}
}
