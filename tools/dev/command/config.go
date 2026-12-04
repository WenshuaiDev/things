package command

import (
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"
	"things/tools/dev/configgen"
)

func newConfigCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "生成指定环境配置",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				svc, err := cmd.Flags().GetString("svc")
				if err != nil {
					return err
				}
				return configgen.Generate("configs", ".runtime/config", env(cmd), svc, false)
			})
		},
	}
	cmd.Flags().String("svc", "", "只生成指定服务")
	cmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "校验所有环境的所有服务配置",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				return checkAllConfigs()
			})
		},
	})
	return cmd
}

func checkAllConfigs() error {
	entries, err := os.ReadDir("configs")
	if err != nil {
		return err
	}
	var envs []string
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != "base" {
			envs = append(envs, entry.Name())
		}
	}
	sort.Strings(envs)
	if len(envs) == 0 {
		return fmt.Errorf("no environment directories found under configs")
	}
	for _, name := range envs {
		fmt.Println("checking", name)
		if err := configgen.Generate("configs", ".runtime/config", name, "", true); err != nil {
			return err
		}
	}
	return nil
}
