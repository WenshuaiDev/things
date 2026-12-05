package command

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

const goPackages = "./api/... ./cmd/... ./internal/... ./tools/..."

func NewRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "dev",
		Short:         "项目开发命令行",
		SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{
			DisableDefaultCmd: true,
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	root.PersistentFlags().String("env", "local", "配置环境")
	root.AddCommand(
		newInitCommand(),
		newUpCommand(),
		newRunCommand(),
		newBuildCommand(),
		newConfigCommand(),
		newAPICommand(),
		newTestCommand(),
		newLintCommand(),
		newFmtCommand(),
		newWebCommand(),
		newCleanCommand(),
	)
	return root
}

func Execute() error {
	cmd, err := NewRoot().ExecuteC()
	if err != nil {
		return fmt.Errorf("%s · %w", strings.Join(append([]string{cmd.CommandPath()}, cmd.Flags().Args()...), " "), err)
	}
	return nil
}

func env(cmd *cobra.Command) string {
	value, err := cmd.Flags().GetString("env")
	if err != nil {
		return "local"
	}
	return value
}

func serviceNames() ([]string, error) {
	entries, err := os.ReadDir("cmd")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

func requireService(name string) error {
	names, err := serviceNames()
	if err != nil {
		return err
	}
	for _, valid := range names {
		if name == valid {
			return nil
		}
	}
	return fmt.Errorf("unknown service %q (valid: %s)", name, strings.Join(names, ", "))
}

func optionalKindArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("accepts at most 1 arg, received %d", len(args))
	}
	if len(args) == 1 && args[0] != "go" && args[0] != "web" {
		return fmt.Errorf("invalid target %q (valid: go, web)", args[0])
	}
	return nil
}
