package apiserver

import (
	v1 "things/api/gen/greeter/v1"
	"things/internal/modules/greeter"
	"things/internal/platform/config"
	platformlog "things/internal/platform/log"
	"things/internal/platform/server"

	"github.com/go-kratos/kratos/v3"
)

func Run(confPath string) error {
	var cfg Config
	if err := config.Load(confPath, &cfg); err != nil {
		return err
	}
	logger := platformlog.New(cfg.Log)
	mod := greeter.New(cfg.Greeter, logger)
	httpServer := server.NewHTTPServer(cfg.HTTP, logger)
	grpcServer := server.NewGRPCServer(cfg.GRPC, logger)
	v1.RegisterGreeterHTTPServer(httpServer, mod.Service())
	v1.RegisterGreeterServer(grpcServer, mod.Service())
	app := kratos.New(
		kratos.Name("apiserver"),
		kratos.Logger(logger),
		kratos.Server(httpServer, grpcServer),
	)
	return app.Run()
}
