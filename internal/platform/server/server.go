package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/go-kratos/kratos/v3/middleware/logging"
	"github.com/go-kratos/kratos/v3/middleware/recovery"
	kggrpc "github.com/go-kratos/kratos/v3/transport/grpc"
	kghttp "github.com/go-kratos/kratos/v3/transport/http"
)

type HTTPConfig struct {
	Addr    string        `yaml:"addr"`
	Timeout time.Duration `yaml:"timeout"`
}

type GRPCConfig struct {
	Addr    string        `yaml:"addr"`
	Timeout time.Duration `yaml:"timeout"`
}

func (c HTTPConfig) Validate() error {
	return validateEndpoint(c.Addr, c.Timeout)
}

func (c GRPCConfig) Validate() error {
	return validateEndpoint(c.Addr, c.Timeout)
}

func validateEndpoint(addr string, timeout time.Duration) error {
	var errs []error
	if addr == "" {
		errs = append(errs, errors.New("addr is required"))
	} else if _, _, err := net.SplitHostPort(addr); err != nil {
		errs = append(errs, fmt.Errorf("addr %q is invalid: %v", addr, err))
	}
	if timeout <= 0 {
		errs = append(errs, fmt.Errorf("timeout %s must be greater than 0", timeout))
	}
	return errors.Join(errs...)
}

func NewHTTPServer(c HTTPConfig, logger *slog.Logger) *kghttp.Server {
	return kghttp.NewServer(
		kghttp.Middleware(recovery.Recovery(), logging.Server(logger)),
		kghttp.Address(c.Addr),
		kghttp.Timeout(c.Timeout),
	)
}

func NewGRPCServer(c GRPCConfig, logger *slog.Logger) *kggrpc.Server {
	return kggrpc.NewServer(
		kggrpc.Middleware(recovery.Recovery(), logging.Server(logger)),
		kggrpc.Address(c.Addr),
		kggrpc.Timeout(c.Timeout),
	)
}
