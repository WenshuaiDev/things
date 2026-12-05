package command

import (
	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

func newWebCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "web", Short: "前端开发命令"}
	cmd.AddCommand(&cobra.Command{
		Use:   "dev",
		Short: "启动 Vite 前端开发服务器",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			return runner.Supervise([]runner.Process{webProcess(true)}, t.out)
		}),
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "build",
		Short: "构建前端",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			_, err := t.steps([]step{
				t.external("TypeScript 编译检查", "web", "npm", "run", "typecheck"),
				t.external("Vite 打包", "web", "npm", "run", "build:vite"),
			})
			return "前端构建完成 · web/dist/", err
		}),
	})
	return cmd
}

func webProcess(interactive bool) runner.Process {
	return runner.Process{Name: "web", Dir: "web", Command: "npm", Args: []string{"run", "dev"}, Interactive: interactive}
}
