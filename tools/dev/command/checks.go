package command

import (
	"strings"

	"github.com/spf13/cobra"
)

func newTestCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "test [go|web]",
		Short: "运行所选测试",
		Args:  optionalKindArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, args []string) (string, error) {
			var steps []step
			if len(args) == 0 || args[0] == "go" {
				steps = append(steps, t.external("Go 测试", "", "go", append([]string{"test"}, strings.Fields(goPackages)...)...))
			}
			if len(args) == 0 || args[0] == "web" {
				steps = append(steps, t.external("Vitest", "web", "npm", "test"))
			}
			return t.steps(steps)
		}),
	}
}

func newLintCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "lint [go|web]",
		Short: "运行所选检查",
		Args:  optionalKindArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, args []string) (string, error) {
			var steps []step
			if len(args) == 0 || args[0] == "go" {
				steps = append(steps,
					t.external("go vet", "", "go", append([]string{"vet"}, strings.Fields(goPackages)...)...),
					t.external("架构测试", "", "go", "test", "./internal/archtest"))
			}
			if len(args) == 0 || args[0] == "web" {
				steps = append(steps, t.external("oxlint", "web", "npm", "run", "lint"))
			}
			return t.steps(steps)
		}),
	}
}
