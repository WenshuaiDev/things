package worker

import (
	"strings"
	"testing"
	"time"

	"things/internal/modules/greeter"
	"things/internal/platform/job"
	platformlog "things/internal/platform/log"
)

func TestWorkerConfigValidate(t *testing.T) {
	if err := (WorkerConfig{HeartbeatInterval: time.Second}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (WorkerConfig{}).Validate(); err == nil || !strings.Contains(err.Error(), "heartbeat_interval 0s must be greater than 0") {
		t.Fatalf("got %v, want heartbeat error", err)
	}
}

func TestConfigValidateReportsMultiplePrefixedErrors(t *testing.T) {
	cfg := Config{
		Log:     platformlog.Config{Level: "verbose", Format: "bad"},
		Job:     job.Config{Interval: 0, Concurrency: 0},
		Greeter: greeter.Config{},
		Worker:  WorkerConfig{},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation errors")
	}
	text := err.Error()
	for _, want := range []string{
		`log: level "verbose" is invalid`,
		`log: format "bad" is invalid`,
		"job: interval 0s must be greater than 0",
		"job: concurrency 0 must be at least 1",
		"greeter: template is required",
		"worker: heartbeat_interval 0s must be greater than 0",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}
