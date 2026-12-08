// Package biz defines the example module's use case and its data requirements.
package biz

import "errors"

var ErrUnknownCode = errors.New("unknown code")

type Labels interface {
	Lookup(code string) (string, bool)
}

func DisplayName(labels Labels, code string) (string, error) {
	name, ok := labels.Lookup(code)
	if !ok {
		return "", ErrUnknownCode
	}
	return name, nil
}
