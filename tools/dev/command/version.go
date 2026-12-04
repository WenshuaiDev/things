package command

import (
	"fmt"
	"strconv"
	"strings"
)

type version struct {
	major int
	minor int
	patch int
}

func parseVersion(text string) (version, error) {
	text = strings.TrimSpace(strings.TrimPrefix(text, "v"))
	parts := strings.Split(text, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return version{}, fmt.Errorf("invalid version %q", text)
	}
	values := make([]int, 3)
	for i, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return version{}, fmt.Errorf("invalid version %q", text)
		}
		values[i] = value
	}
	return version{major: values[0], minor: values[1], patch: values[2]}, nil
}

func compareVersion(a, b version) int {
	if a.major != b.major {
		return compareInt(a.major, b.major)
	}
	if a.minor != b.minor {
		return compareInt(a.minor, b.minor)
	}
	return compareInt(a.patch, b.patch)
}

func compareInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func parseGoDirective(goMod string) (version, error) {
	for _, line := range strings.Split(goMod, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "go" {
			return parseVersion(fields[1])
		}
	}
	return version{}, fmt.Errorf("go directive not found")
}

func parseGoVersionOutput(output string) (version, error) {
	fields := strings.Fields(output)
	if len(fields) < 3 || fields[0] != "go" || fields[1] != "version" || !strings.HasPrefix(fields[2], "go") {
		return version{}, fmt.Errorf("invalid go version output %q", output)
	}
	return parseVersion(strings.TrimPrefix(fields[2], "go"))
}

func nodeSatisfies(current, requirement string) (bool, error) {
	currentVersion, err := parseVersion(strings.TrimPrefix(strings.TrimSpace(current), "v"))
	if err != nil {
		return false, err
	}
	for _, alternative := range strings.Split(requirement, "||") {
		ok, err := nodeAlternativeSatisfies(currentVersion, strings.TrimSpace(alternative))
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func nodeAlternativeSatisfies(current version, alternative string) (bool, error) {
	if minimum, ok := strings.CutPrefix(alternative, ">="); ok {
		required, err := parseVersion(minimum)
		if err != nil {
			return false, err
		}
		return compareVersion(current, required) >= 0, nil
	}
	if alternative == "" {
		return false, fmt.Errorf("empty node version alternative")
	}
	if !strings.Contains(alternative, ".") {
		major, err := strconv.Atoi(alternative)
		if err != nil {
			return false, fmt.Errorf("unsupported node version constraint %q", alternative)
		}
		return current.major == major, nil
	}
	required, err := parseVersion(alternative)
	if err != nil {
		return false, fmt.Errorf("unsupported node version constraint %q", alternative)
	}
	return compareVersion(current, required) == 0, nil
}
