package command

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

func newInitCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "检查工具版本并安装依赖",
		Args:  cobra.NoArgs,
		RunE: runtime(func(t *task, _ *cobra.Command, _ []string) (string, error) {
			_, err := t.steps([]step{
				{"检查 Go 版本", t.checkGoVersion},
				{"检查 Node 版本", t.checkNodeVersion},
				t.external("下载项目 Go 依赖", "", "go", "mod", "download"),
				t.external("下载 Go 工具依赖", "", "go", "mod", "download", "-modfile=tools.mod"),
				t.external("安装前端依赖", "web", "npm", "ci"),
			})
			return "开发环境初始化完成", err
		}),
	}
}

func (t *task) checkGoVersion() error {
	data, err := os.ReadFile("go.mod")
	if err != nil {
		return err
	}
	required, err := parseGoDirective(string(data))
	if err != nil {
		return err
	}
	command := exec.Command("go", "version")
	command.Stderr = t.errOut
	output, err := command.Output()
	if err != nil {
		return fmt.Errorf("check go version: %w", err)
	}
	current, err := parseGoVersionOutput(strings.TrimSpace(string(output)))
	if err != nil {
		return err
	}
	t.log("      Go %d.%d.%d · 要求 >=%d.%d.%d", current.major, current.minor, current.patch, required.major, required.minor, required.patch)
	if compareVersion(current, required) < 0 {
		return fmt.Errorf("go version %d.%d.%d is required, current output is %s", required.major, required.minor, required.patch, strings.TrimSpace(string(output)))
	}
	return nil
}

func (t *task) checkNodeVersion() error {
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
	command := exec.Command("node", "--version")
	command.Stderr = t.errOut
	output, err := command.Output()
	if err != nil {
		return fmt.Errorf("check node version: %w", err)
	}
	current := strings.TrimSpace(string(output))
	t.log("      Node %s · 要求 %s", current, pkg.Engines.Node)
	ok, err := nodeSatisfies(current, pkg.Engines.Node)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("node version %q does not satisfy %q", current, pkg.Engines.Node)
	}
	return nil
}
