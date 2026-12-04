package greeter

import (
	"context"

	"log/slog"
	v1 "things/api/gen/greeter/v1"
	grpcin "things/internal/modules/greeter/adapter/inbound/grpc"
	"things/internal/modules/greeter/adapter/inbound/job"
	"things/internal/modules/greeter/adapter/outbound/memory"
	"things/internal/modules/greeter/application/service"
)

type Module struct {
	service v1.GreeterServer
	job     func(context.Context) error
}

func New(c Config, logger *slog.Logger) *Module {
	useCase := service.NewGreetService(memory.NewRepository(), c.Template)
	return &Module{
		service: grpcin.NewServer(useCase),
		job:     job.NewHandler(useCase, logger),
	}
}

func (m *Module) Service() v1.GreeterServer { return m.service }

func (m *Module) Job() func(context.Context) error { return m.job }
