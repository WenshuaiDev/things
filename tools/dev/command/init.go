package command

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

func newInitCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "检查工具版本并安装依赖",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runtime(cmd, func() error {
				if err := checkGoVersion(); err != nil {
					return err
				}
				if err := checkNodeVersion(); err != nil {
					return err
				}
				if err := runner.Run("", "go", "mod", "download"); err != nil {
					return err
				}
				if err := runner.Run("", "go", "mod", "download", "-modfile=tools.mod"); err != nil {
					return err
				}
				return runner.Run("web", "npm", "ci")
			})
		},
	}
}

func checkGoVersion() error {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return err
	}
	required, err := parseGoDirective(string(data))
	if err != nil {
		return err
	}
	output, err := exec.Command("go", "version").Output()
	if err != nil {
		return fmt.Errorf("check go version: %w", err)
	}
	current, err := parseGoVersionOutput(strings.TrimSpace(string(output)))
	if err != nil {
		return err
	}
	if compareVersion(current, required) < 0 {
		return fmt.Errorf("go version %d.%d.%d is required, current output is %s", required.major, required.minor, required.patch, strings.TrimSpace(string(output)))
	}
	return nil
}

func checkNodeVersion() error {
	data, err := os.ReadFile("web/package.json")
	if err != nil {
		return err
	}
	var pkg struct {
		Engines struct {
			Node string `json:"node"`
		} `json:"engines"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return err
	}
	if pkg.Engines.Node == "" {
		return fmt.Errorf("web/package.json missing engines.node")
	}
	output, err := exec.Command("node", "--version").Output()
	if err != nil {
		return fmt.Errorf("check node version: %w", err)
	}
	current := strings.TrimSpace(string(output))
	ok, err := nodeSatisfies(current, pkg.Engines.Node)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("node version %q does not satisfy %q", current, pkg.Engines.Node)
	}
	return nil
}
