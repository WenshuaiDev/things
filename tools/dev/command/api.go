package command

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

func newAPICommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "api",
		Short: "生成 protobuf Go 代码",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, generateAPI)
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "检查生成代码与当前提交一致",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				if err := generateAPI(); err != nil {
					return err
				}
				output, err := exec.Command("git", "status", "--porcelain", "--", "api/gen").Output()
				if err != nil {
					return fmt.Errorf("check api/gen git status: %w", err)
				}
				if strings.TrimSpace(string(output)) != "" {
					return fmt.Errorf("api/gen has uncommitted generated changes; run `./dev api` and commit the result:\n%s", strings.TrimSpace(string(output)))
				}
				return nil
			})
		},
	})
	return cmd
}

func generateAPI() error {
	return runner.Run("api", "go", "tool", "-modfile=../tools.mod", "buf", "generate")
}
