package job

import (
	"strings"
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{name: "valid", config: Config{Interval: time.Second, Concurrency: 1}},
		{name: "zero interval", config: Config{Concurrency: 1}, wantErr: "interval 0s must be greater than 0"},
		{name: "zero concurrency", config: Config{Interval: time.Second}, wantErr: "concurrency 0 must be at least 1"},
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
