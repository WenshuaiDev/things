//go:build clickhouse_integration

package timeseries_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	ts "github.com/WenshuaiDev/things/internal/infra/timeseries"
)

// Shorten the real server's log retention in this disposable database. Wait for
// a physical reinsertion of the original token, then verify the logical winner.
func checkExpiredBatch(t *testing.T, nodes []node) {
	t.Helper()
	primary := nodes[0]
	settings := "non_replicated_deduplication_window=1"
	if len(nodes) == 2 {
		settings = "replicated_deduplication_window=1, replicated_deduplication_window_seconds=1, cleanup_delay_period=1, cleanup_delay_period_random_add=0"
	}
	execute(t, primary.conn, "ALTER TABLE scalar_samples MODIFY SETTING "+settings)
	for _, n := range nodes {
		execute(t, n.conn, "SYSTEM STOP MERGES scalar_samples")
	}
	at := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	old := ts.Sample{PointID: point(405), ObservedAt: at, Value: 4, Version: 1}
	latest := old
	latest.Value, latest.Version = 9, 2
	writeBatch(t, primary.store, "expiry/original", old)
	writeBatch(t, primary.store, "expiry/revision", latest)
	for i := range 8 {
		s := old
		s.ObservedAt = at.Add(time.Duration(i+1) * time.Second)
		writeBatch(t, primary.store, fmt.Sprintf("expiry/filler/%d", i), s)
	}
	query := "SELECT count() FROM scalar_samples WHERE observed_at=toDateTime64('2025-06-01',6,'UTC')"
	deadline := time.Now().Add(75 * time.Second)
	for {
		writeBatch(t, primary.store, "expiry/original", old)
		if inspect[uint64](t, primary.conn, query) == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("original token did not expire in the reduced deduplication window")
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(nodes) == 2 {
		execute(t, nodes[1].conn, "SYSTEM SYNC REPLICA scalar_samples LIGHTWEIGHT")
	}
	window := ts.Window{Start: at, End: at.Add(time.Second)}
	for _, n := range nodes {
		rows, err := n.store.ReadPoint(t.Context(), old.PointID, window)
		if err != nil || len(rows) != 1 || rows[0] != latest {
			t.Fatalf("expired batch replay: got %v, %v; want %v", rows, err, latest)
		}
		assertStats(t, n.store, []uuid.UUID{old.PointID}, window, ts.Stats{Count: 1, Min: 9, Max: 9, Sum: 9, Mean: 9})
		execute(t, n.conn, "SYSTEM START MERGES scalar_samples")
	}
	t.Log("Expired token reinserted its older physical row; FINAL retained one logical value at version 2")
}
