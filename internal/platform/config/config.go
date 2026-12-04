package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

type Validator interface {
	Validate() error
}

func Decode(data []byte, out any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("config is empty")
		}
		return err
	}
	if validator, ok := out.(Validator); ok {
		if err := validator.Validate(); err != nil {
			return fmt.Errorf("invalid config: %w", err)
		}
	}
	return nil
}

func Load(path string, out any) error {
	if path == "" {
		return errors.New("config file path is empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("load config %s: %w", path, err)
	}
	if err := Decode(data, out); err != nil {
		return fmt.Errorf("load config %s: %w", path, err)
	}
	return nil
}

// Section prefixes every validation error of a config section with its key.
func Section(key string, err error) error {
	if err == nil {
		return nil
	}
	if unwrapped, ok := err.(interface{ Unwrap() []error }); ok {
		errs := make([]error, 0, len(unwrapped.Unwrap()))
		for _, child := range unwrapped.Unwrap() {
			errs = append(errs, fmt.Errorf("%s: %w", key, child))
		}
		return errors.Join(errs...)
	}
	return fmt.Errorf("%s: %w", key, err)
}
