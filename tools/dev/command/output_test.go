package command

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"things/tools/dev/runner"
)

func runCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := NewRoot()
	root.SetArgs(args)
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetErr(&output)
	err := root.Execute()
	return output.String(), err
}

func TestConfigReportsWrittenFilesAndSkippedEnvironments(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"configs/local", "configs/prod", "configs/test", "web"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile("configs/services.yaml", []byte("web: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	output, err := runCommand(t, "config", "--svc", "web")
	if err != nil || !strings.Contains(output, "1 个服务，2 个文件") || strings.Count(output, "[成功]") != 1 {
		t.Fatalf("config: %v\n%s", err, output)
	}

	// The first web file can be written even when the second output is a directory.
	if err := os.Remove("web/.env.local"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("web/.env.local", 0o755); err != nil {
		t.Fatal(err)
	}
	output, err = runCommand(t, "config")
	if err == nil || !strings.Contains(err.Error(), "已写入 1 个文件") ||
		!strings.Contains(output, "已写入 .runtime/config/local/web.env") || strings.Contains(output, "[成功]") {
		t.Fatalf("partial config: %v\n%s", err, output)
	}

	if err := os.WriteFile("configs/prod/web.yaml", []byte("BAD: value\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err = runCommand(t, "config", "check")
	if err == nil || !strings.Contains(err.Error(), "prod/web") ||
		!strings.Contains(err.Error(), "1 项通过，1 项失败 · 未执行 test") || strings.Contains(output, "[3/3]") {
		t.Fatalf("config check: %v\n%s", err, output)
	}
}

func TestFilteredChecksAndChildFailure(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("web", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"go": "exit 23", "npm": "echo web-diagnostic"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	output, err := runCommand(t, "lint", "web")
	if err != nil || !strings.Contains(output, "web-diagnostic") || !strings.Contains(output, "[1/1] oxlint") ||
		strings.Contains(output, "go vet") || strings.Count(output, "[成功]") != 1 {
		t.Fatalf("filtered lint: %v\n%s", err, output)
	}
	output, err = runCommand(t, "test")
	if code, ok := runner.ExitCode(err); !ok || code != 23 || !strings.Contains(err.Error(), "未执行 Vitest") ||
		strings.Contains(output, "web-diagnostic") || strings.Contains(output, "[成功]") {
		t.Fatalf("failed test: %v\n%s", err, output)
	}
}
