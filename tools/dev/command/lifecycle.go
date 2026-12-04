package command

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"things/tools/dev/configgen"
	"things/tools/dev/runner"
)

func newUpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "up",
		Short: "生成配置、构建并启动全部后端进程和前端",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				name := env(cmd)
				if err := configgen.Generate("configs", ".runtime/config", name, "", false); err != nil {
					return err
				}
				if err := buildServices(); err != nil {
					return err
				}
				services, err := serviceNames()
				if err != nil {
					return err
				}
				processes := make([]runner.Process, 0, len(services)+1)
				for _, svc := range services {
					processes = append(processes, runner.Process{
						Name:    svc,
						Command: filepath.Join(".runtime", "bin", svc),
						Args:    []string{"-conf", filepath.Join(".runtime", "config", name, svc+".yaml")},
					})
				}
				processes = append(processes, runner.Process{Name: "web", Dir: "web", Command: "npm", Args: []string{"run", "dev"}})
				return runner.Supervise(processes)
			})
		},
	}
}

func newRunCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "run <svc>",
		Short: "运行指定后端进程",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				svc := args[0]
				if err := requireService(svc); err != nil {
					return err
				}
				name := env(cmd)
				if err := configgen.Generate("configs", ".runtime/config", name, svc, false); err != nil {
					return err
				}
				return runner.Supervise([]runner.Process{{
					Name:    svc,
					Command: "go",
					Args:    []string{"run", "./cmd/" + svc, "-conf", filepath.Join(".runtime", "config", name, svc+".yaml")},
				}})
			})
		},
	}
}

func newBuildCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "build",
		Short: "构建全部后端进程",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, buildServices)
		},
	}
}

func buildServices() error {
	services, err := serviceNames()
	if err != nil {
		return err
	}
	if len(services) == 0 {
		return fmt.Errorf("no services found under cmd")
	}
	if err := os.MkdirAll(".runtime/bin", 0o755); err != nil {
		return err
	}
	for _, svc := range services {
		if err := runner.Run("", "go", "build", "-o", filepath.Join(".runtime", "bin", svc), "./cmd/"+svc); err != nil {
			return err
		}
	}
	return nil
}

func newFmtCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "fmt",
		Short: "格式化 Go 代码",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				return runner.Run("", "gofmt", "-w", "cmd", "internal", "tools")
			})
		},
	}
}

func newCleanCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "clean",
		Short: "删除运行产物和前端构建产物",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				if err := os.RemoveAll(".runtime"); err != nil {
					return err
				}
				return os.RemoveAll("web/dist")
			})
		},
	}
}
