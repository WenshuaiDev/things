package command

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"things/tools/dev/configgen"
)

func newConfigCommand() *cobra.Command {
	var svc string
	cmd := &cobra.Command{
		Use:   "config",
		Short: "生成指定环境配置",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, cmd *cobra.Command, _ []string) (string, error) {
			return t.generateConfig(env(cmd), svc)
		}),
	}
	cmd.Flags().StringVar(&svc, "svc", "", "只生成指定服务")
	cmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "校验所有环境的所有服务配置",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			return t.checkAllConfigs()
		}),
	})
	return cmd
}

func (t *task) generateConfig(env, filter string) (string, error) {
	scope := "全部服务"
	if filter != "" {
		scope = filter
	}
	t.log("生成配置 · 环境 %s · %s", env, scope)
	var passed, failed, files int
	err := configgen.Generate("configs", ".runtime/config", env, filter, false, func(r configgen.ServiceResult) {
		detail := "校验通过"
		if r.Err != nil {
			failed++
			detail = "生成失败"
		} else {
			passed++
		}
		files += len(r.Written)
		if len(r.Written) > 0 {
			detail += " · 已写入 " + strings.Join(r.Written, "、")
		}
		t.log("[%d/%d] %s · %s", r.Index, r.Total, r.Service, detail)
	})
	if err != nil {
		if passed+failed == 0 {
			return "", fmt.Errorf("准备 %s 配置 · %w", env, err)
		}
		return "", fmt.Errorf("%w · %d 个服务完成，%d 个服务失败，已写入 %d 个文件", err, passed, failed, files)
	}
	return fmt.Sprintf("%s 配置生成完成 · %d 个服务，%d 个文件", env, passed, files), nil
}

func (t *task) checkAllConfigs() (string, error) {
	entries, err := os.ReadDir("configs")
	if err != nil {
		return "", err
	}
	var envs []string
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != "base" {
			envs = append(envs, entry.Name())
		}
	}
	if len(envs) == 0 {
		return "", fmt.Errorf("configs 下没有环境目录")
	}
	var passed, failed int
	for i, env := range envs {
		t.log("[%d/%d] 校验 %s", i+1, len(envs), env)
		var results []string
		err := configgen.Generate("configs", ".runtime/config", env, "", true, func(r configgen.ServiceResult) {
			if r.Err != nil {
				failed++
				results = append(results, r.Service+" ✗")
			} else {
				passed++
				results = append(results, r.Service+" ✓")
			}
		})
		if len(results) > 0 {
			t.log("      %s", strings.Join(results, "  "))
		}
		if err != nil {
			if len(results) == 0 {
				return "", fmt.Errorf("读取 %s 配置 · %w · 已通过 %d 项%s", env, err, passed, skipped(envs[i+1:]))
			}
			return "", fmt.Errorf("校验 %s · %w · %d 项通过，%d 项失败%s", env, err, passed, failed, skipped(envs[i+1:]))
		}
	}
	return fmt.Sprintf("配置校验通过 · %d 个环境，%d 项通过", len(envs), passed), nil
}
