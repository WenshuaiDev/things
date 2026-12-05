package runner

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestSuperviseTerminatesPeersAndPrefixesOutput(t *testing.T) {
	var output bytes.Buffer
	started := time.Now()
	summary, err := Supervise([]Process{
		{Name: "slow", Command: "sh", Args: []string{"-c", "echo slow-ready; sleep 30"}},
		{Name: "fast", Command: "sh", Args: []string{"-c", "echo fast-done"}},
	}, &output)
	elapsed := time.Since(started)
	if !strings.Contains(summary, "fast 正常退出") || !strings.Contains(summary, "已停止 slow、fast") {
		t.Fatalf("unexpected shutdown summary: %s", summary)
	}
	if err != nil {
		t.Fatalf("supervise failed: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("supervise took too long: %s", elapsed)
	}
	text := output.String()
	if !strings.Contains(text, "[slow] slow-ready") {
		t.Errorf("missing prefixed slow output:\n%s", text)
	}
	if !strings.Contains(text, "[fast] fast-done") {
		t.Errorf("missing prefixed fast output:\n%s", text)
	}
}

func TestSuperviseReturnsChildFailure(t *testing.T) {
	var output bytes.Buffer
	_, err := Supervise([]Process{
		{Name: "slow", Command: "sh", Args: []string{"-c", "sleep 30"}},
		{Name: "fail", Command: "sh", Args: []string{"-c", "exit 7"}},
	}, &output)
	if err == nil || !strings.Contains(err.Error(), "已停止 slow、fail") {
		t.Fatalf("missing failure summary: %v", err)
	}
	code, ok := ExitCode(err)
	if !ok || code != 7 {
		t.Fatalf("got code=%d ok=%v err=%v", code, ok, err)
	}
}
