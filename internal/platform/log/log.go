package log

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
)

type Config struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

func (c Config) Validate() error {
	var errs []error
	switch c.Level {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("level %q is invalid (allowed: debug, info, warn, error)", c.Level))
	}
	switch c.Format {
	case "console", "json":
	default:
		errs = append(errs, fmt.Errorf("format %q is invalid (allowed: console, json)", c.Format))
	}
	return errors.Join(errs...)
}

func New(c Config) *slog.Logger {
	level := slog.LevelInfo
	switch c.Level {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	if c.Format == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}
