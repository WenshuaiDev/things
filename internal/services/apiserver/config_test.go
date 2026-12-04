package apiserver

import (
	"strings"
	"testing"

	"things/internal/modules/greeter"
	platformlog "things/internal/platform/log"
	"things/internal/platform/server"
)

func TestConfigValidateReportsMultiplePrefixedErrors(t *testing.T) {
	cfg := Config{
		Log:     platformlog.Config{Level: "verbose", Format: "console"},
		HTTP:    server.HTTPConfig{},
		GRPC:    server.GRPCConfig{},
		Greeter: greeter.Config{},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation errors")
	}
	text := err.Error()
	for _, want := range []string{
		`log: level "verbose" is invalid`,
		"http: addr is required",
		"http: timeout 0s must be greater than 0",
		"grpc: addr is required",
		"greeter: template is required",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}
