package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testConfig struct {
	Interval time.Duration `yaml:"interval"`
}

type validatingConfig struct {
	Valid bool `yaml:"valid"`
}

func (c validatingConfig) Validate() error {
	if !c.Valid {
		return errors.New("valid must be true")
	}
	return nil
}

func TestDecodeDuration(t *testing.T) {
	var cfg testConfig
	if err := Decode([]byte("interval: 30s\n"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != 30*time.Second {
		t.Fatalf("got %s, want 30s", cfg.Interval)
	}
}

func TestDecodeUnknownField(t *testing.T) {
	var cfg testConfig
	if err := Decode([]byte("unknown: true\n"), &cfg); err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestDecodeInvokesValidator(t *testing.T) {
	var cfg validatingConfig
	if err := Decode([]byte("valid: false\n"), &cfg); err == nil || !strings.Contains(err.Error(), "invalid config: valid must be true") {
		t.Fatalf("expected validation error, got %v", err)
	}
	if err := Decode([]byte("valid: true\n"), &cfg); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeDoesNotRequireValidator(t *testing.T) {
	var cfg testConfig
	if err := Decode([]byte("interval: 1s\n"), &cfg); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeEmptyInput(t *testing.T) {
	var cfg testConfig
	if err := Decode(nil, &cfg); err == nil || err.Error() != "config is empty" {
		t.Fatalf("got %v, want config is empty", err)
	}
}

func TestLoadEmptyPath(t *testing.T) {
	var cfg testConfig
	if err := Load("", &cfg); err == nil || err.Error() != "config file path is empty" {
		t.Fatalf("got %v, want config file path is empty", err)
	}
}

func TestLoadErrorContainsPath(t *testing.T) {
	var cfg testConfig
	path := filepath.Join(t.TempDir(), "missing.yaml")
	if err := Load(path, &cfg); err == nil || !strings.Contains(err.Error(), "load config "+path+":") {
		t.Fatalf("path missing from error: %v", err)
	}
}

func TestLoadValidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("interval: 2s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cfg testConfig
	if err := Load(path, &cfg); err != nil {
		t.Fatal(err)
	}
}
