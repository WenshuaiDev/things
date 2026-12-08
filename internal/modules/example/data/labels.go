// Package data supplies an in-memory adapter for the example module.
package data

type Labels map[string]string

func (labels Labels) Lookup(code string) (string, bool) {
	name, ok := labels[code]
	return name, ok
}
