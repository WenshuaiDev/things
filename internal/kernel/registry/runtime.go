package registry

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync/atomic"

	contract "github.com/WenshuaiDev/things/api/gen/go/things/contract/v1"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/go-kratos/kratos/v3/errors"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"google.golang.org/grpc"
)

// Conditions is a complete input snapshot. Its zero value is production before a
// valid license is available. Test grants are injected by the caller in test binaries.
type Conditions struct {
	ValidLicense bool
	Granted      map[string]bool
	Ready        map[string]bool
}

type State struct {
	ID               string   `json:"id"`
	Version          string   `json:"version"`
	Required         bool     `json:"required"`
	Authorized       bool     `json:"authorized"`
	DependenciesMet  bool     `json:"dependencies_met"`
	EnvironmentReady bool     `json:"environment_ready"`
	Active           bool     `json:"active"`
	Missing          []string `json:"missing"`
}

type Item struct {
	Module string `json:"module"`
	module.Contribution
}

type Report struct {
	Degraded      bool    `json:"degraded"`
	Modules       []State `json:"modules"`
	Contributions []Item  `json:"contributions"`
}

type snapshot struct {
	degraded bool
	states   map[string]State
}
type operation struct {
	owner    string
	category contract.OperationCategory
	handler  module.Handler
	event    string
}

type Registry struct {
	assembly                     *Assembly
	declared                     []definition
	routes, tasks, subscriptions map[string]operation
	state                        atomic.Pointer[snapshot]
}

// Compiled supplies static transport bindings and the standalone version service.
// Configured roles consult an index opened from PostgreSQL before admitting work.
func (a *Assembly) Compiled(c Conditions) *Registry { return a.index(a.modules, c) }

func (a *Assembly) index(defs []definition, c Conditions) *Registry {
	r := &Registry{assembly: a, declared: defs, routes: map[string]operation{}, tasks: map[string]operation{}, subscriptions: map[string]operation{}}
	for _, d := range a.modules {
		for _, route := range d.Routes {
			r.routes[route.Operation] = operation{owner: d.ID, category: route.Category}
		}
		for _, task := range d.Tasks {
			r.tasks[task.ID] = operation{owner: d.ID, category: task.Category, handler: task.Handle}
		}
		for _, s := range d.Subscriptions {
			r.subscriptions[s.ID] = operation{owner: d.ID, category: s.Category, handler: s.Handle, event: s.Event}
		}
	}
	r.Refresh(c)
	return r
}

// Refresh publishes all decisions as one generation. The registry does not
// retain references to the caller's grants or runtime maps.
func (r *Registry) Refresh(c Conditions) {
	v := &snapshot{degraded: !c.ValidLicense, states: make(map[string]State, len(r.declared))}
	for _, d := range r.declared {
		s := State{ID: d.ID, Version: d.Version, Required: d.Required, Authorized: c.ValidLicense && (d.Required || c.Granted[d.ID]), DependenciesMet: true, EnvironmentReady: true, Missing: []string{}}
		if !s.Authorized {
			s.Missing = append(s.Missing, "license:"+d.ID)
		}
		for _, id := range d.Dependencies {
			if !v.available(v.states[id]) {
				s.DependenciesMet = false
				s.Missing = append(s.Missing, "dependency:"+id)
			}
		}
		for _, key := range d.Runtimes {
			if !c.Ready[key] {
				s.EnvironmentReady = false
				s.Missing = append(s.Missing, "runtime:"+key)
			}
		}
		s.Active = s.Authorized && s.DependenciesMet && s.EnvironmentReady
		v.states[d.ID] = s
	}
	r.state.Store(v)
}

func (v *snapshot) available(s State) bool {
	return s.Active || (v.degraded && s.Required && s.DependenciesMet && s.EnvironmentReady)
}

func (v *snapshot) permitted(op operation) bool {
	s := v.states[op.owner]
	if !v.available(s) {
		return false
	}
	if !v.degraded {
		return true
	}
	switch op.category {
	case contract.OperationCategory_OPERATION_CATEGORY_SESSION, contract.OperationCategory_OPERATION_CATEGORY_READ_ONLY, contract.OperationCategory_OPERATION_CATEGORY_DATA_PIPELINE, contract.OperationCategory_OPERATION_CATEGORY_BASIC_ALARM, contract.OperationCategory_OPERATION_CATEGORY_SYSTEM_MAINTENANCE:
		return true
	default:
		return false
	}
}

func (r *Registry) Report(slot string) Report {
	v := r.state.Load()
	report := Report{Degraded: v.degraded, Modules: []State{}, Contributions: []Item{}}
	for _, d := range r.declared {
		s := v.states[d.ID]
		s.Missing = slices.Clone(s.Missing)
		report.Modules = append(report.Modules, s)
		if !v.available(s) {
			continue
		}
		for _, c := range d.Contributions {
			if slot == "" || slot == c.Slot {
				report.Contributions = append(report.Contributions, Item{d.ID, c})
			}
		}
	}
	sort.Slice(report.Contributions, func(i, j int) bool {
		a, b := report.Contributions[i], report.Contributions[j]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.ID < b.ID
	})
	return report
}

func (r *Registry) Mount(http *khttp.Server, rpc grpc.ServiceRegistrar, onlyService string) {
	for _, d := range r.assembly.modules {
		for _, s := range d.Services {
			if onlyService == "" || s.Name() == onlyService {
				s.Mount(http, rpc)
			}
		}
	}
}

func (r *Registry) CheckRoute(key string) error {
	op, ok := r.routes[key]
	if !ok {
		return errors.NotFound("UNKNOWN_OPERATION", "unregistered operation")
	}
	if !r.state.Load().permitted(op) {
		return errors.Forbidden("MODULE_UNAVAILABLE", "module or operation unavailable: "+op.owner)
	}
	return nil
}

func (r *Registry) RunTask(ctx context.Context, key string, payload []byte) error {
	op, ok := r.tasks[key]
	if !ok {
		return fmt.Errorf("unregistered task %q", key)
	}
	if !r.state.Load().permitted(op) {
		return fmt.Errorf("task %s: module or operation unavailable: %s", key, op.owner)
	}
	return op.handler(ctx, payload)
}

// WorkerBinding identifies the existing task queue or subscriber queue for a module handler.
type WorkerBinding struct{ ID, Event string }

func (a *Assembly) WorkerBindings() []WorkerBinding {
	var bindings []WorkerBinding
	for _, d := range a.modules {
		for _, task := range d.Tasks {
			bindings = append(bindings, WorkerBinding{ID: task.ID})
		}
		for _, sub := range d.Subscriptions {
			bindings = append(bindings, WorkerBinding{ID: sub.ID, Event: sub.Event})
		}
	}
	return bindings
}

// AllowsWork prevents a disabled handler's receiver from taking a queued message.
// RunTask and Deliver recheck permission immediately before invoking the handler.
func (r *Registry) AllowsWork(b WorkerBinding) bool {
	op, ok := r.tasks[b.ID]
	if b.Event != "" {
		op, ok = r.subscriptions[b.ID]
	}
	return ok && op.event == b.Event && r.state.Load().permitted(op)
}

// Subscribers gives the active bindings for an event. Delivery rechecks the
// decision so a previously selected subscriber cannot run after it is disabled.
func (r *Registry) Subscribers(event string) []string {
	v := r.state.Load()
	var ids []string
	for id, s := range r.subscriptions {
		if s.event == event && v.permitted(s) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (r *Registry) Deliver(ctx context.Context, id, event string, payload []byte) error {
	op, ok := r.subscriptions[id]
	if !ok || op.event != event {
		return fmt.Errorf("unregistered subscription %q for %q", id, event)
	}
	if !r.state.Load().permitted(op) {
		return fmt.Errorf("subscription %s: module or operation unavailable: %s", id, op.owner)
	}
	return op.handler(ctx, payload)
}
