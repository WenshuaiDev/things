package log

import (
	"strings"
	"testing"
)

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{name: "valid console", config: Config{Level: "debug", Format: "console"}},
		{name: "valid json", config: Config{Level: "warn", Format: "json"}},
		{name: "bad level", config: Config{Level: "verbose", Format: "json"}, wantErr: `level "verbose" is invalid`},
		{name: "empty level", config: Config{Level: "", Format: "json"}, wantErr: `level "" is invalid`},
		{name: "bad format", config: Config{Level: "info", Format: "text"}, wantErr: `format "text" is invalid`},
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
