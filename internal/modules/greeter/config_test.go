package greeter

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
		{name: "valid", config: Config{Template: "Hello, %s!"}},
		{name: "empty", config: Config{}, wantErr: "template is required"},
		{name: "missing placeholder", config: Config{Template: "Hello"}, wantErr: `template "Hello" must contain %s`},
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
