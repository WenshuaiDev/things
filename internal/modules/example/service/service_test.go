package service_test

import (
	"errors"
	"testing"

	"github.com/WenshuaiDev/things/internal/modules/example/biz"
	"github.com/WenshuaiDev/things/internal/modules/example/data"
	"github.com/WenshuaiDev/things/internal/modules/example/service"
)

func TestName(t *testing.T) {
	svc := service.Service{Labels: data.Labels{"P01": "北侧测点"}}
	name, err := svc.Name("P01")
	if err != nil || name != "北侧测点" {
		t.Fatalf("Name(P01) = %q, %v", name, err)
	}
	if _, err := svc.Name("P02"); !errors.Is(err, biz.ErrUnknownCode) {
		t.Fatalf("Name(P02) error = %v, want ErrUnknownCode", err)
	}
}
