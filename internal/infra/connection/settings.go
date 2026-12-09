package connection

import (
	"fmt"
	"os"
	"strings"
)

// Secret accepts precisely one of a connection setting and its mounted file.
func Secret(key, value, path string) (string, error) {
	if path != "" {
		if value != "" {
			return "", fmt.Errorf("configure only one of %s and %s_FILE", key, key)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read %s_FILE: %w", key, err)
		}
		value = strings.TrimSpace(string(data))
	}
	if value == "" {
		return "", fmt.Errorf("set %s_FILE or %s", key, key)
	}
	return value, nil
}
