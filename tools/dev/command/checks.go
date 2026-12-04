package command

import (
	"strings"

	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

func newTestCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "test [go|web]",
		Short: "运行 Go 测试和前端 Vitest 测试",
		Args:  optionalKindArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				target := ""
				if len(args) == 1 {
					target = args[0]
				}
				if target == "" || target == "go" {
					args := append([]string{"test"}, strings.Fields(goPackages)...)
					if err := runner.Run("", "go", args...); err != nil {
						return err
					}
				}
				if target == "" || target == "web" {
					if err := runner.Run("web", "npm", "test"); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}

func newLintCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "lint [go|web]",
		Short: "运行 Go vet、架构测试和前端 oxlint",
		Args:  optionalKindArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				target := ""
				if len(args) == 1 {
					target = args[0]
				}
				if target == "" || target == "go" {
					args := append([]string{"vet"}, strings.Fields(goPackages)...)
					if err := runner.Run("", "go", args...); err != nil {
						return err
					}
					if err := runner.Run("", "go", "test", "./internal/archtest"); err != nil {
						return err
					}
				}
				if target == "" || target == "web" {
					if err := runner.Run("web", "npm", "run", "lint"); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}
