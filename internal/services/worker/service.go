package worker

import (
	"context"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v3"
	"log/slog"
	"things/internal/modules/greeter"
	"things/internal/platform/config"
	"things/internal/platform/job"
	platformlog "things/internal/platform/log"
)

type heartbeatServer struct {
	interval time.Duration
	logger   *slog.Logger
	stop     chan struct{}
	once     sync.Once
}

func (s *heartbeatServer) Start(ctx context.Context) error {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.stop:
			return nil
		case <-ticker.C:
			s.logger.InfoContext(ctx, "worker heartbeat")
		}
	}
}

func (s *heartbeatServer) Stop(ctx context.Context) error {
	s.once.Do(func() { close(s.stop) })
	return nil
}

func Run(confPath string) error {
	var cfg Config
	if err := config.Load(confPath, &cfg); err != nil {
		return err
	}
	logger := platformlog.New(cfg.Log)
	mod := greeter.New(cfg.Greeter, logger)
	jobServer := job.NewServer(cfg.Job, logger)
	jobServer.Register(mod.Job())
	heartbeat := cfg.Worker.HeartbeatInterval
	hb := &heartbeatServer{interval: heartbeat, logger: logger, stop: make(chan struct{})}
	app := kratos.New(
		kratos.Name("worker"),
		kratos.Logger(logger),
		kratos.Server(jobServer, hb),
	)
	return app.Run()
}
