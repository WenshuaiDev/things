package clickhouse

import (
	"context"
	"fmt"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/WenshuaiDev/things/internal/infra/timeseries"
	"github.com/google/uuid"
)

func (s *Store) WriteBatch(ctx context.Context, b timeseries.Batch) error {
	if err := b.Validate(); err != nil {
		return err
	}
	// Wait for a synchronous server acknowledgment. Replication then proceeds independently.
	ctx = ch.Context(ctx, ch.WithSettings(ch.Settings{
		"async_insert": 0, "insert_quorum": 1, "deduplicate_insert": "enable",
		"insert_deduplication_token": b.ID,
	}))
	batch, err := s.conn.PrepareBatch(ctx, "INSERT INTO scalar_samples (point_id, observed_at, value, version)")
	if err != nil {
		return err
	}
	defer batch.Close()
	n := len(b.Samples)
	ids := make([]uuid.UUID, n)
	times := make([]time.Time, n)
	values := make([]float64, n)
	versions := make([]uint64, n)
	for i, row := range b.Samples {
		ids[i], times[i], values[i], versions[i] = row.PointID, row.ObservedAt.UTC(), row.Value, row.Version
	}
	for i, column := range []any{ids, times, values, versions} {
		if err := batch.Column(i).Append(column); err != nil {
			return err
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("%w: %w", timeseries.ErrUnconfirmed, err)
	}
	return nil
}

// Bind integer microseconds explicitly. The driver's default time.Time placeholder
// precision must not widen a half-open range or move a sample across its boundary.
const observedWindow = "observed_at >= fromUnixTimestamp64Micro(?) AND observed_at < fromUnixTimestamp64Micro(?)"

func (s *Store) ReadPoint(ctx context.Context, id uuid.UUID, w timeseries.Window) ([]timeseries.Sample, error) {
	if err := w.Validate([]uuid.UUID{id}); err != nil {
		return nil, err
	}
	rows, err := s.conn.Query(ctx, "SELECT observed_at, value, version FROM scalar_samples FINAL WHERE point_id = ? AND "+observedWindow+" ORDER BY observed_at", id, w.Start.UnixMicro(), w.End.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []timeseries.Sample
	for rows.Next() {
		row := timeseries.Sample{PointID: id}
		if err := rows.Scan(&row.ObservedAt, &row.Value, &row.Version); err != nil {
			return nil, err
		}
		row.ObservedAt = row.ObservedAt.UTC()
		result = append(result, row)
	}
	return result, rows.Err()
}

func (s *Store) Aggregate(ctx context.Context, ids []uuid.UUID, w timeseries.Window) (timeseries.Stats, error) {
	var stats timeseries.Stats
	if err := w.Validate(ids); err != nil {
		return stats, err
	}
	query := "SELECT count(), minOrDefault(value), maxOrDefault(value), sumOrDefault(value), avgOrDefault(value) FROM scalar_samples FINAL WHERE point_id IN (?) AND " + observedWindow
	err := s.conn.QueryRow(ctx, query, ids, w.Start.UnixMicro(), w.End.UnixMicro()).Scan(&stats.Count, &stats.Min, &stats.Max, &stats.Sum, &stats.Mean)
	return stats, err
}
