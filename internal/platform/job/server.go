package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

type Config struct {
	Interval    time.Duration `yaml:"interval"`
	Concurrency int           `yaml:"concurrency"`
}

func (c Config) Validate() error {
	var errs []error
	if c.Interval <= 0 {
		errs = append(errs, fmt.Errorf("interval %s must be greater than 0", c.Interval))
	}
	if c.Concurrency < 1 {
		errs = append(errs, fmt.Errorf("concurrency %d must be at least 1", c.Concurrency))
	}
	return errors.Join(errs...)
}

type Handler func(context.Context) error

type Server struct {
	interval    time.Duration
	concurrency int
	logger      *slog.Logger
	handlers    []Handler
	stop        chan struct{}
	stopOnce    sync.Once
}

func NewServer(c Config, logger *slog.Logger) *Server {
	return &Server{interval: c.Interval, concurrency: c.Concurrency, logger: logger, stop: make(chan struct{})}
}

func (s *Server) Register(handler Handler) {
	s.handlers = append(s.handlers, handler)
}

func (s *Server) Start(ctx context.Context) error {
	s.logger.InfoContext(ctx, "job server started", "interval", s.interval.String())
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	s.run(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.stop:
			return nil
		case <-ticker.C:
			s.run(ctx)
		}
	}
}

func (s *Server) Stop(ctx context.Context) error {
	s.stopOnce.Do(func() { close(s.stop) })
	return nil
}

func (s *Server) run(ctx context.Context) {
	sem := make(chan struct{}, s.concurrency)
	var wg sync.WaitGroup
	for _, handler := range s.handlers {
		h := handler
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := h(ctx); err != nil {
				s.logger.ErrorContext(ctx, "job handler failed", "err", err)
			}
		})
	}
	wg.Wait()
}
