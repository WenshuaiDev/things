package command

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"things/tools/dev/runner"
)

type task struct {
	out, errOut io.Writer
}

func runtime(run func(*task, *cobra.Command, []string) (string, error)) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		t := &task{out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr()}
		started := time.Now()
		name := strings.Join(append([]string{cmd.CommandPath()}, args...), " ")
		t.log("[开始] %s · %s", name, cmd.Short)
		summary, err := run(t, cmd, args)
		elapsed := time.Since(started).Round(time.Millisecond).String()
		if elapsed == "0s" {
			elapsed = "<1ms"
		}
		if err != nil {
			return fmt.Errorf("%w · %s", err, elapsed)
		}
		t.log("[成功] %s · %s · %s", name, summary, elapsed)
		return nil
	}
}

func (t *task) log(format string, args ...any) {
	fmt.Fprintf(t.out, format+"\n", args...)
}

type step struct {
	name string
	run  func() error
}

func (t *task) external(label, dir, name string, args ...string) step {
	return step{label, func() error {
		return runner.Run(t.out, t.errOut, dir, name, args...)
	}}
}

func (t *task) steps(steps []step) (string, error) {
	var completed []string
	for i, s := range steps {
		t.log("[%d/%d] %s", i+1, len(steps), s.name)
		if err := s.run(); err != nil {
			var remaining []string
			for _, next := range steps[i+1:] {
				remaining = append(remaining, next.name)
			}
			return "", fmt.Errorf("%s · %w%s", s.name, err, skipped(remaining))
		}
		completed = append(completed, s.name)
		t.log("      已完成 · %s", s.name)
	}
	return "已完成 " + strings.Join(completed, "、"), nil
}

func skipped(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return " · 未执行 " + strings.Join(names, "、")
}
