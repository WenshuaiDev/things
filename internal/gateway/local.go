// Package gateway validates the local state required by the device-facing process.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
)

type Local struct {
	rules, spool string
	pending      atomic.Int64
}

func NewLocal(rules, spool string) (*Local, error) {
	if rules == "" || spool == "" {
		return nil, errors.New("gateway_rules_file and gateway_spool_dir are required")
	}
	g := &Local{rules: rules, spool: spool}
	g.pending.Store(-1)
	return g, nil
}

func (g *Local) CheckRules(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Opening a FIFO as an ordinary file could keep a probe alive during shutdown.
	f, err := os.OpenFile(g.rules, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open local rules: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("invalid local rules: expected a regular file")
	}
	var rules struct {
		Version  int `json:"version"`
		Channels []struct {
			ID       string `json:"id"`
			Protocol string `json:"protocol"`
		} `json:"channels"`
	}
	decoder := json.NewDecoder(f)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rules); err != nil || decoder.Decode(new(any)) != io.EOF || rules.Version < 1 || len(rules.Channels) == 0 {
		return errors.New("invalid local rules: require a version and at least one channel")
	}
	seen := map[string]bool{}
	for _, ch := range rules.Channels {
		if strings.TrimSpace(ch.ID) == "" || seen[ch.ID] || !slices.Contains([]string{"tcp", "udp", "http", "mqtt"}, ch.Protocol) {
			return errors.New("invalid local channel identity or protocol")
		}
		seen[ch.ID] = true
	}
	return nil
}

func (g *Local) PendingSegments() int64 { return g.pending.Load() }

func (g *Local) CheckSpool(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(g.spool, ".things-probe-*")
	if err != nil {
		return fmt.Errorf("spool is not writable: %w", err)
	}
	_, writeErr := f.Write([]byte{1})
	err = errors.Join(writeErr, f.Sync(), f.Close(), os.Remove(f.Name()))
	if err != nil {
		return fmt.Errorf("spool write and sync: %w", err)
	}
	return ctx.Err()
}

func (g *Local) CheckBacklog(ctx context.Context) (err error) {
	defer func() {
		if err != nil {
			g.pending.Store(-1)
		}
	}()
	dir, err := os.Open(g.spool)
	if err != nil {
		return err
	}
	defer dir.Close()
	var pending int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.ReadDir(256)
		for _, e := range entries {
			if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".pending") {
				pending++
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	g.pending.Store(pending)
	return nil
}
