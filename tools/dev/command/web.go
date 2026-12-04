package command

import (
	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

func newWebCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web",
		Short: "前端开发命令",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "dev",
		Short: "启动前端开发服务器",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				return runner.Run("web", "npm", "run", "dev")
			})
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "build",
		Short: "构建前端",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				return runner.Run("web", "npm", "run", "build")
			})
		},
	})
	return cmd
}
