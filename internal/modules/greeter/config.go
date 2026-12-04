package greeter

import (
	"errors"
	"fmt"
	"strings"
)

type Config struct {
	Template string `yaml:"template"`
}

func (c Config) Validate() error {
	if c.Template == "" {
		return errors.New("template is required")
	}
	if !strings.Contains(c.Template, "%s") {
		return fmt.Errorf("template %q must contain %%s", c.Template)
	}
	return nil
}
