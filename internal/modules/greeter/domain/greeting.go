package domain

import (
	"errors"
	"fmt"
)

var ErrEmptyName = errors.New("greeting name is empty")

type Greeting struct {
	Name    string
	Message string
	Count   int64
}

func NewGreeting(template, name string, count int64) (*Greeting, error) {
	if name == "" {
		return nil, ErrEmptyName
	}
	return &Greeting{Name: name, Message: fmt.Sprintf(template, name), Count: count}, nil
}
