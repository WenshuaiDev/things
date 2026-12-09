package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WenshuaiDev/things/internal/kernel/registry"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

type dependency struct {
	name     string
	optional bool
	check    func(context.Context) error
}

type dependencyState struct {
	Required bool   `json:"required"`
	Up       bool   `json:"up"`
	Reason   string `json:"reason,omitempty"`
	Failures uint64 `json:"failures"`
	failed   bool
}

type roleStatus struct {
	Role            string                     `json:"role"`
	Ready           bool                       `json:"ready"`
	Draining        bool                       `json:"draining"`
	Dependencies    map[string]dependencyState `json:"dependencies"`
	PendingSegments *int64                     `json:"pending_segments,omitempty"`
}

type role struct {
	name           string
	log            *slog.Logger
	checks         []dependency
	index          atomic.Pointer[registry.Registry]
	grpcHealth     *health.Server
	backlog        func() int64
	consumers      []func(context.Context)
	closeResources func()

	mu         sync.Mutex
	draining   bool
	states     map[string]dependencyState
	changed    chan struct{}
	inFlight   int
	idle       chan struct{}
	workCtx    context.Context
	cancelWork context.CancelFunc
}

func newRole(name string, logger *slog.Logger) *role {
	r := &role{name: name, log: logger.With("role", name), states: map[string]dependencyState{}, changed: make(chan struct{}), idle: make(chan struct{})}
	close(r.idle)
	r.workCtx, r.cancelWork = context.WithCancel(context.Background())
	return r
}

func (r *role) add(name string, optional bool, check func(context.Context) error) {
	r.checks = append(r.checks, dependency{name, optional, check})
	r.states[name] = dependencyState{Required: !optional, Reason: "waiting for first check"}
}

// readyLocked and admission use the same lock so no work enters after draining begins.
func (r *role) readyLocked() bool {
	if r.draining {
		return false
	}
	for _, state := range r.states {
		if state.Required && !state.Up {
			return false
		}
	}
	return true
}

func (r *role) status() roleStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := roleStatus{Role: r.name, Ready: r.readyLocked(), Draining: r.draining, Dependencies: map[string]dependencyState{}}
	for name, state := range r.states {
		s.Dependencies[name] = state
	}
	if r.backlog != nil && r.states["backlog"].Up {
		if n := r.backlog(); n >= 0 {
			s.PendingSegments = &n
		}
	}
	return s
}

func (r *role) syncHealthLocked() {
	if r.grpcHealth == nil {
		return
	}
	status := healthpb.HealthCheckResponse_NOT_SERVING
	if r.readyLocked() {
		status = healthpb.HealthCheckResponse_SERVING
	}
	r.grpcHealth.SetServingStatus("", status)
}

func (r *role) observe(ctx context.Context, d dependency, interval, timeout time.Duration) {
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, timeout)
		err := d.check(attempt)
		if err == nil {
			err = attempt.Err()
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		r.setDependency(d.name, !d.optional, err == nil, reason, err != nil)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (r *role) setDependency(name string, required, up bool, reason string, failed bool) {
	r.mu.Lock()
	prev := r.states[name]
	next := dependencyState{Required: required, Up: up, Reason: reason, Failures: prev.Failures, failed: failed}
	if failed {
		next.Failures++
	}
	r.states[name] = next
	changed := prev.Required != required || prev.Up != up || prev.Reason != reason || prev.failed != failed
	if changed {
		close(r.changed)
		r.changed = make(chan struct{})
	}
	r.syncHealthLocked()
	r.mu.Unlock()
	if changed {
		r.log.Info("dependency changed", "dependency", name, "required", required, "up", up, "reason", reason)
	}
}

var errNotReady = errors.New("role is not ready")

func (r *role) admit(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.readyLocked() {
		return ctx, nil, errNotReady
	}
	if r.inFlight == 0 {
		r.idle = make(chan struct{})
	}
	r.inFlight++
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.workCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.inFlight--
		if r.inFlight == 0 {
			close(r.idle)
		}
	}, nil
}

func (r *role) drain() <-chan struct{} {
	r.mu.Lock()
	r.draining = true
	r.syncHealthLocked()
	idle, inFlight := r.idle, r.inFlight
	r.mu.Unlock()
	r.log.Info("draining", "in_flight", inFlight)
	return idle
}

type processes struct {
	roles       []*role
	stop        context.CancelFunc
	probes      sync.WaitGroup
	workersDone chan struct{}
}

func (p *processes) start(interval, timeout time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	p.stop = cancel
	var workers sync.WaitGroup
	p.workersDone = make(chan struct{})
	for _, r := range p.roles {
		for _, d := range r.checks {
			p.probes.Go(func() { r.observe(ctx, d, interval, timeout) })
		}
		for _, consume := range r.consumers {
			workers.Go(func() { consume(ctx) })
		}
	}
	go func() { workers.Wait(); close(p.workersDone) }()
}

func (p *processes) drain(timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var idle []<-chan struct{}
	for _, r := range p.roles {
		idle = append(idle, r.drain())
	}
	if p.stop != nil {
		p.stop()
		idle = append(idle, p.workersDone)
	}
	for _, done := range idle {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	for _, r := range p.roles {
		r.cancelWork()
	}
}

func (p *processes) close() {
	if p.stop != nil {
		p.stop()
	}
	p.probes.Wait()
	for _, r := range slices.Backward(p.roles) {
		r.cancelWork()
		if r.closeResources != nil {
			r.closeResources()
		}
	}
}
