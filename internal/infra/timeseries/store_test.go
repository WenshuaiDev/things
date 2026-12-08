package timeseries_test

import (
	"context"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	ts "github.com/WenshuaiDev/things/internal/infra/timeseries"
	"github.com/WenshuaiDev/things/internal/infra/timeseries/memory"
	"github.com/google/uuid"
)

func point(i int) uuid.UUID {
	id := uuid.MustParse("019b0000-0000-7000-8000-000000000000")
	id[14], id[15] = byte(i>>8), byte(i)
	return id
}

func writeBatch(t *testing.T, store ts.Store, id string, samples ...ts.Sample) {
	t.Helper()
	if err := store.WriteBatch(t.Context(), ts.Batch{ID: id, Samples: samples}); err != nil {
		t.Fatal(err)
	}
}

func assertStats(t *testing.T, store ts.Store, ids []uuid.UUID, w ts.Window, want ts.Stats) {
	t.Helper()
	actual, err := store.Aggregate(t.Context(), ids, w)
	if err != nil || actual != want {
		t.Fatalf("aggregate = %+v, %v; want %+v", actual, err, want)
	}
}

// Run the same observable use case through the memory and native ClickHouse stores.
func checkContract(t *testing.T, store ts.Store) {
	t.Helper()
	local := time.FixedZone("UTC+8", 8*3600)
	before := time.Date(2025, 2, 1, 7, 59, 59, 999999000, local)
	after := before.Add(time.Microsecond)
	a, b := point(301), point(302)
	rows := []ts.Sample{
		{PointID: a, ObservedAt: after, Value: 30, Version: 1},
		{PointID: b, ObservedAt: before, Value: -2, Version: 1},
		{PointID: a, ObservedAt: before, Value: 7, Version: 1},
	}
	writeBatch(t, store, "contract/0-2", rows...)
	correction := rows[2]
	correction.Value, correction.Version = 10, 2
	writeBatch(t, store, "contract/3", correction)
	writeBatch(t, store, "contract/0-2", rows...)
	writeBatch(t, store, "contract/4", rows[2])
	w := ts.Window{Start: before, End: after.Add(time.Microsecond)}
	got, err := store.ReadPoint(t.Context(), a, w)
	want := []ts.Sample{correction, rows[0]}
	for i := range want {
		want[i].ObservedAt = want[i].ObservedAt.UTC()
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ordered UTC samples = %+v, %v; want %+v", got, err, want)
	}
	assertStats(t, store, []uuid.UUID{a, b, a}, w, ts.Stats{Count: 3, Min: -2, Max: 30, Sum: 38, Mean: 38.0 / 3})
	assertStats(t, store, []uuid.UUID{a}, ts.Window{Start: after, End: w.End}, ts.Stats{Count: 1, Min: 30, Max: 30, Sum: 30, Mean: 30})
	assertStats(t, store, []uuid.UUID{a}, ts.Window{Start: before, End: after}, ts.Stats{Count: 1, Min: 10, Max: 10, Sum: 10, Mean: 10})
	assertStats(t, store, []uuid.UUID{point(303)}, w, ts.Stats{})
	empty, err := store.ReadPoint(t.Context(), point(303), w)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty read = %v, %v", empty, err)
	}
	if _, err = store.Aggregate(t.Context(), nil, w); err == nil {
		t.Fatal("unbounded point selection accepted")
	}
	if _, err = store.ReadPoint(t.Context(), a, ts.Window{Start: w.End, End: w.Start}); err == nil {
		t.Fatal("inverted range accepted")
	}

	invalid := rows[0]
	invalid.Value = math.NaN()
	first := rows[0]
	first.PointID = point(303)
	if err := store.WriteBatch(t.Context(), ts.Batch{ID: "invalid", Samples: []ts.Sample{first, invalid}}); err == nil {
		t.Fatal("accepted invalid batch")
	}
	assertStats(t, store, []uuid.UUID{first.PointID}, w, ts.Stats{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := store.WriteBatch(ctx, ts.Batch{ID: "cancelled", Samples: []ts.Sample{first}}); err == nil {
		t.Fatal("accepted cancelled write")
	}
	last := ts.Sample{PointID: point(304), ObservedAt: time.Unix(0, math.MaxInt64).UTC().Truncate(time.Microsecond), Value: 4, Version: 1}
	writeBatch(t, store, "contract/last", last)
	limit := last.ObservedAt.Add(time.Microsecond)
	out, err := store.ReadPoint(t.Context(), last.PointID, ts.Window{Start: last.ObservedAt, End: limit})
	if err != nil || len(out) != 1 || out[0] != last {
		t.Fatalf("native upper time boundary: %v, %v", out, err)
	}
	last.ObservedAt = limit
	if err := store.WriteBatch(t.Context(), ts.Batch{ID: "contract/beyond", Samples: []ts.Sample{last}}); err == nil {
		t.Fatal("accepted overflowing native timestamp")
	}
}

func TestMemoryContract(t *testing.T) { checkContract(t, memory.New()) }

var start = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
var loadWindow = ts.Window{Start: start, End: start.Add(1000 * time.Second)}

const batchSize = 10000

func dataset() (ids []uuid.UUID, batches []ts.Batch) {
	var batch ts.Batch
	for i := range 100 {
		id := point(i + 1)
		ids = append(ids, id)
		for j := range 1000 {
			if len(batch.Samples) == 0 {
				batch.ID = fmt.Sprintf("standard/0/%d-%d", i*1000+j, i*1000+j+batchSize-1)
			}
			batch.Samples = append(batch.Samples, ts.Sample{PointID: id, ObservedAt: start.Add(time.Duration(j) * time.Second), Value: float64(j + 1), Version: 1})
			if len(batch.Samples) == batchSize {
				batches = append(batches, batch)
				batch = ts.Batch{}
			}
		}
	}
	return
}

func assertDataset(t *testing.T, store ts.Store, ids []uuid.UUID) {
	t.Helper()
	for i, id := range ids {
		rows, err := store.ReadPoint(t.Context(), id, loadWindow)
		if err != nil || len(rows) != 1000 {
			t.Fatalf("point %v: rows=%d, %v", id, len(rows), err)
		}
		for j, row := range rows {
			value, version := float64(j+1), uint64(1)
			if i == 0 && j == 999 {
				value, version = 1100, 2
			}
			if row.PointID != id || row.ObservedAt != start.Add(time.Duration(j)*time.Second) || row.Value != value || row.Version != version {
				t.Fatalf("point %d observation %d: %+v", i, j, row)
			}
		}
	}
	assertStats(t, store, ids[:1], loadWindow, ts.Stats{Count: 1000, Min: 1, Max: 1100, Sum: 500600, Mean: 500.6})
	assertStats(t, store, ids, loadWindow, ts.Stats{Count: 100000, Min: 1, Max: 1100, Sum: 50050100, Mean: 500.501})
}

func TestMemoryDataset(t *testing.T) {
	store := memory.New()
	ids, batches := dataset()
	for _, b := range batches {
		writeBatch(t, store, b.ID, b.Samples...)
	}
	old := batches[0].Samples[999]
	revised := old
	revised.Value, revised.Version = 1100, 2
	writeBatch(t, store, "standard/revision", revised)
	writeBatch(t, store, batches[0].ID, batches[0].Samples...)
	writeBatch(t, store, "standard/revision", revised)
	writeBatch(t, store, "standard/late", old)
	assertDataset(t, store, ids)
}
