package command

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

func newAPICommand() *cobra.Command {
	generate := func(t *task) step {
		return t.external("从 api/proto 生成 Go、gRPC、HTTP 代码", "api", "go", "tool", "-modfile=../tools.mod", "buf", "generate")
	}
	cmd := &cobra.Command{
		Use:   "api",
		Short: "生成 protobuf Go 代码",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			_, err := t.steps([]step{generate(t)})
			return "API 代码已生成到 api/gen/", err
		}),
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "检查生成代码与当前提交一致",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			_, err := t.steps([]step{
				generate(t),
				{"检查 api/gen/ 的 Git 状态", t.checkGeneratedAPI},
			})
			return "api/gen/ 生成代码与提交一致", err
		}),
	})
	return cmd
}

func (t *task) checkGeneratedAPI() error {
	git := exec.Command("git", "status", "--porcelain", "--untracked-files=all", "--", "api/gen")
	git.Stderr = t.errOut
	output, err := git.Output()
	if err != nil {
		return err
	}
	if changes := strings.TrimRight(string(output), "\n"); changes != "" {
		fmt.Fprintln(t.errOut, changes)
		return fmt.Errorf("api/gen/ 有未提交的生成文件，请核对并提交")
	}
	return nil
}
