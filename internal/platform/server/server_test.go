package server

import (
	"strings"
	"testing"
	"time"
)

func TestHTTPConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  HTTPConfig
		wantErr string
	}{
		{name: "valid", config: HTTPConfig{Addr: "0.0.0.0:8000", Timeout: time.Second}},
		{name: "empty addr", config: HTTPConfig{Timeout: time.Second}, wantErr: "addr is required"},
		{name: "bad addr", config: HTTPConfig{Addr: "bad", Timeout: time.Second}, wantErr: `addr "bad" is invalid`},
		{name: "zero timeout", config: HTTPConfig{Addr: "0.0.0.0:8000"}, wantErr: "timeout 0s must be greater than 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("got %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestGRPCConfigValidate(t *testing.T) {
	valid := GRPCConfig{Addr: "0.0.0.0:9000", Timeout: time.Second}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	invalid := GRPCConfig{Addr: "0.0.0.0:9000", Timeout: -time.Second}
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "must be greater than 0") {
		t.Fatalf("got %v, want timeout error", err)
	}
}
