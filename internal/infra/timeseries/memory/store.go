// Package memory implements the scalar storage contract for in-process tests.
package memory

import (
	"context"
	"sort"
	"sync"

	"github.com/google/uuid"

	"github.com/WenshuaiDev/things/internal/infra/timeseries"
)

type Store struct {
	mu     sync.RWMutex
	points map[uuid.UUID]map[int64]timeseries.Sample
}

func New() *Store { return &Store{points: make(map[uuid.UUID]map[int64]timeseries.Sample)} }

func (s *Store) WriteBatch(ctx context.Context, batch timeseries.Batch) error {
	if err := batch.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, row := range batch.Samples {
		values := s.points[row.PointID]
		if values == nil {
			values = make(map[int64]timeseries.Sample)
			s.points[row.PointID] = values
		}
		key := row.ObservedAt.UnixMicro()
		if row.Version > values[key].Version {
			row.ObservedAt = row.ObservedAt.UTC()
			values[key] = row
		}
	}
	return nil
}

func (s *Store) ReadPoint(ctx context.Context, id uuid.UUID, w timeseries.Window) ([]timeseries.Sample, error) {
	if err := w.Validate([]uuid.UUID{id}); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var rows []timeseries.Sample
	for _, row := range s.points[id] {
		if !row.ObservedAt.Before(w.Start) && row.ObservedAt.Before(w.End) {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ObservedAt.Before(rows[j].ObservedAt) })
	return rows, ctx.Err()
}

func (s *Store) Aggregate(ctx context.Context, ids []uuid.UUID, w timeseries.Window) (timeseries.Stats, error) {
	var stats timeseries.Stats
	if err := w.Validate(ids); err != nil {
		return stats, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := make(map[uuid.UUID]bool)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, row := range s.points[id] {
			if row.ObservedAt.Before(w.Start) || !row.ObservedAt.Before(w.End) {
				continue
			}
			if stats.Count == 0 || row.Value < stats.Min {
				stats.Min = row.Value
			}
			if stats.Count == 0 || row.Value > stats.Max {
				stats.Max = row.Value
			}
			stats.Sum += row.Value
			stats.Count++
		}
	}
	if stats.Count > 0 {
		stats.Mean = stats.Sum / float64(stats.Count)
	}
	return stats, ctx.Err()
}
