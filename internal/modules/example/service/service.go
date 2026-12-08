// Package service exposes the example module's lookup operation to callers.
package service

import "github.com/WenshuaiDev/things/internal/modules/example/biz"

type Service struct {
	Labels biz.Labels
}

func (s Service) Name(code string) (string, error) {
	return biz.DisplayName(s.Labels, code)
}
