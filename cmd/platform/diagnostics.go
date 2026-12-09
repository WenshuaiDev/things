package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
)

// One internal listener per process. A combined process also exposes every role independently.
func (p *processes) diagnostics() http.Handler {
	mux := http.NewServeMux()
	register := func(prefix string, roles []*role) {
		mux.HandleFunc("GET "+prefix+"/livez", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintln(w, `{"live":true}`)
		})
		mux.HandleFunc("GET "+prefix+"/readyz", func(w http.ResponseWriter, _ *http.Request) {
			ready := true
			var statuses []roleStatus
			for _, r := range roles {
				s := r.status()
				ready = ready && s.Ready
				statuses = append(statuses, s)
			}
			w.Header().Set("Content-Type", "application/json")
			if !ready {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			_ = json.NewEncoder(w).Encode(struct {
				Ready bool         `json:"ready"`
				Roles []roleStatus `json:"roles"`
			}{ready, statuses})
		})
		mux.HandleFunc("GET "+prefix+"/metrics", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			// Group samples by family as required by the Prometheus text format.
			statuses := make([]roleStatus, 0, len(roles))
			for _, r := range roles {
				statuses = append(statuses, r.status())
			}
			fmt.Fprintln(w, "# TYPE things_role_ready gauge")
			for _, s := range statuses {
				fmt.Fprintf(w, "things_role_ready{role=%q} %d\n", s.Role, bit(s.Ready))
			}
			for _, family := range []string{"things_dependency_up", "things_dependency_retries_total"} {
				kind := "gauge"
				if family == "things_dependency_retries_total" {
					kind = "counter"
				}
				fmt.Fprintf(w, "# TYPE %s %s\n", family, kind)
				for _, s := range statuses {
					var names []string
					for name := range s.Dependencies {
						names = append(names, name)
					}
					sort.Strings(names)
					for _, name := range names {
						d := s.Dependencies[name]
						value := d.Failures
						if kind == "gauge" {
							value = bit(d.Up)
						}
						fmt.Fprintf(w, "%s{role=%q,dependency=%q} %d\n", family, s.Role, name, value)
					}
				}
			}
			for _, s := range statuses {
				if s.PendingSegments != nil {
					fmt.Fprintf(w, "# TYPE things_gateway_pending_segments gauge\nthings_gateway_pending_segments{role=%q} %d\n", s.Role, *s.PendingSegments)
				}
			}
		})
	}
	register("", p.roles)
	for _, r := range p.roles {
		register("/roles/"+r.name, []*role{r})
	}
	return mux
}

func bit(v bool) uint64 {
	if v {
		return 1
	}
	return 0
}
