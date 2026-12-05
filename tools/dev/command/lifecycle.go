package command

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

func newUpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "up",
		Short: "生成配置、构建并启动全部后端进程和前端",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, cmd *cobra.Command, _ []string) (string, error) {
			name := env(cmd)
			t.log("[1/3] 生成联调配置 · %s", name)
			if _, err := t.generateConfig(name, ""); err != nil {
				return "", fmt.Errorf("生成配置 · %w · 未执行构建和启动", err)
			}
			t.log("[2/3] 构建后端")
			services, err := t.buildServices()
			if err != nil {
				return "", fmt.Errorf("构建后端 · %w · 未执行启动", err)
			}
			processes := make([]runner.Process, 0, len(services)+1)
			for _, svc := range services {
				processes = append(processes, runner.Process{
					Name: svc, Command: filepath.Join(".runtime", "bin", svc),
					Args: []string{"-conf", configPath(name, svc)},
				})
			}
			processes = append(processes, webProcess(false))
			t.log("[3/3] 启动 %d 个联调进程", len(processes))
			return runner.Supervise(processes, t.out)
		}),
	}
}

func configPath(env, svc string) string {
	return filepath.Join(".runtime", "config", env, svc+".yaml")
}

func newRunCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "run <svc>",
		Short: "运行指定后端进程",
		Args:  cobra.ExactArgs(1),
		RunE: runtime(func(t *task, cmd *cobra.Command, args []string) (string, error) {
			svc, name := args[0], env(cmd)
			if err := requireService(svc); err != nil {
				return "", err
			}
			t.log("[1/2] 准备服务配置")
			if _, err := t.generateConfig(name, svc); err != nil {
				return "", fmt.Errorf("生成配置 · %w · 未执行启动", err)
			}
			t.log("[2/2] 启动 %s · 配置 %s", svc, configPath(name, svc))
			return runner.Supervise([]runner.Process{{
				Name: svc, Command: "go", Args: []string{"run", "./cmd/" + svc, "-conf", configPath(name, svc)},
			}}, t.out)
		}),
	}
}

func newBuildCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "build",
		Short: "构建全部后端进程",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			services, err := t.buildServices()
			return fmt.Sprintf("已构建 %d 个后端服务 · .runtime/bin/", len(services)), err
		}),
	}
}

func (t *task) buildServices() ([]string, error) {
	services, err := serviceNames()
	if err != nil {
		return nil, err
	}
	if len(services) == 0 {
		return nil, fmt.Errorf("cmd/ 下没有后端服务")
	}
	if err := os.MkdirAll(".runtime/bin", 0o755); err != nil {
		return nil, err
	}
	for i, svc := range services {
		output := filepath.Join(".runtime", "bin", svc)
		t.log("[%d/%d] 编译 %s", i+1, len(services), svc)
		if err := runner.Run(t.out, t.errOut, "", "go", "build", "-o", output, "./cmd/"+svc); err != nil {
			return nil, fmt.Errorf("编译 %s · %w · 已构建 %d 个服务%s", svc, err, i, skipped(services[i+1:]))
		}
		t.log("      已生成 %s", output)
	}
	return services, nil
}

func newFmtCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "fmt",
		Short: "格式化 cmd/、internal/、tools/ 下的 Go 代码",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			var paths bytes.Buffer
			err := runner.Run(io.MultiWriter(t.out, &paths), t.errOut, "", "gofmt", "-l", "-w", "cmd", "internal", "tools")
			if err != nil {
				return "", err
			}
			if paths.Len() == 0 {
				return "格式检查完成，无需修改", nil
			}
			return fmt.Sprintf("已格式化 %d 个文件", bytes.Count(paths.Bytes(), []byte{'\n'})), nil
		}),
	}
}

func newCleanCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "clean",
		Short: "清理运行产物和前端构建产物",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			dirs := []string{".runtime", "web/dist"}
			var deleted, absent int
			for i, dir := range dirs {
				t.log("[%d/%d] 清理 %s", i+1, len(dirs), dir)
				_, err := os.Lstat(dir)
				if os.IsNotExist(err) {
					absent++
					t.log("      目录不存在，已跳过")
					continue
				}
				if err == nil {
					err = os.RemoveAll(dir)
				}
				if err != nil {
					return "", fmt.Errorf("清理 %s · %w · 已删除 %d 项，跳过 %d 项%s", dir, err, deleted, absent, skipped(dirs[i+1:]))
				}
				t.log("      已删除 %s", dir)
				deleted++
			}
			return fmt.Sprintf("清理完成 · 已删除 %d 项，跳过 %d 项", deleted, absent), nil
		}),
	}
}
