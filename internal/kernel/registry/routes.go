package registry

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Kratos selects the first matching generated handler. Reject a pair whenever
// one method and one concrete URL could reach both, regardless of module order.
func checkHTTPRoutes(modules []definition) error {
	type binding struct {
		tokens   []rune
		location string
	}
	seen := map[string][]binding{}
	for _, d := range modules {
		for _, route := range d.Routes {
			for _, raw := range route.HTTP {
				method, path, _ := strings.Cut(httpRouteKey(raw), " ")
				current := binding{routeTokens(path), d.ID + " " + route.Operation + " " + raw}
				for _, previous := range seen[method] {
					if routesOverlap(current.tokens, previous.tokens) {
						return fmt.Errorf("ambiguous HTTP bindings: %s overlaps %s", current.location, previous.location)
					}
				}
				seen[method] = append(seen[method], current)
			}
		}
	}
	return nil
}

// Negative tokens distinguish wildcards from literal characters, including
// custom verb suffixes. A single segment needs at least one non-slash rune.
const (
	oneNonSlash  rune = -1
	moreNonSlash rune = -2
	morePath     rune = -3
)

func routeTokens(path string) []rune {
	var tokens []rune
	for path != "" {
		switch {
		case strings.HasPrefix(path, "{*}"):
			tokens = append(tokens, oneNonSlash, moreNonSlash)
			path = path[len("{*}"):]
		case strings.HasPrefix(path, "{**}"):
			tokens = append(tokens, morePath)
			path = path[len("{**}"):]
		default:
			r, size := utf8.DecodeRuneInString(path)
			tokens = append(tokens, r)
			path = path[size:]
		}
	}
	return tokens
}

func repeating(r rune) bool { return r == moreNonSlash || r == morePath }

func shareRune(a, b rune) bool {
	return a == b || a == morePath || b == morePath || (a < 0 && b != '/') || (b < 0 && a != '/')
}

// Advance through both templates together. A repeating wildcard can either
// end here or consume the next character. Each pair of positions is visited
// once, so intersecting templates need no enumeration of sample URLs.
func routesOverlap(a, b []rune) bool {
	visited := map[[2]int]bool{}
	var match func(int, int) bool
	match = func(i, j int) bool {
		pos := [2]int{i, j}
		if visited[pos] {
			return false
		}
		visited[pos] = true
		if i < len(a) && repeating(a[i]) && match(i+1, j) {
			return true
		}
		if j < len(b) && repeating(b[j]) && match(i, j+1) {
			return true
		}
		if i == len(a) || j == len(b) {
			return i == len(a) && j == len(b)
		}
		if !shareRune(a[i], b[j]) {
			return false
		}
		if !repeating(a[i]) {
			i++
		}
		if !repeating(b[j]) {
			j++
		}
		return match(i, j)
	}
	return match(0, 0)
}
