//go:build clickhouse_integration

package timeseries_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	adapter "github.com/WenshuaiDev/things/internal/infra/clickhouse"
	ts "github.com/WenshuaiDev/things/internal/infra/timeseries"
)

type node struct {
	store     *adapter.Store
	conn      driver.Conn
	idleBytes int64
}

func inspect[T any](t *testing.T, db driver.Conn, query string) T {
	t.Helper()
	var result T
	if err := db.QueryRow(t.Context(), query).Scan(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func execute(t *testing.T, db driver.Conn, query string) {
	t.Helper()
	if err := db.Exec(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

// Merges are paused at these checkpoints. Only new replicated rows can change
// the count, and the subsequent assertions still check their contents.
func waitForReplicaRows(t *testing.T, db driver.Conn, query string, want uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var rows uint64
	for ctx.Err() == nil {
		if err := db.QueryRow(ctx, query).Scan(&rows); err != nil {
			t.Fatalf("replica query %q (last count %d, want %d): %v", query, rows, want, err)
		}
		if rows == want {
			return
		}
		if rows > want {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("replica query %q returned %d physical rows, want %d", query, rows, want)
}

func cli(t *testing.T, ok bool, want string, flags ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Getenv("THINGS_TEST_PLATFORM"), append([]string{"migrate", "--store", "clickhouse"}, flags...)...)
	out, err := cmd.CombinedOutput()
	if (err == nil) != ok || !strings.Contains(string(out), want) {
		t.Fatalf("platform migrate %v: %v, %s; expected %q", flags, err, out, want)
	}
	t.Log(strings.TrimSpace(string(out)))
}

// Isolate every observation to a known peer, even when the application DSN has two.
func openNodes(t *testing.T, opts *ch.Options) []node {
	t.Helper()
	var nodes []node
	for _, addr := range opts.Addr {
		single := *opts
		single.Addr = []string{addr}
		db, err := ch.Open(&single)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		store, err := adapter.Open(t.Context(), &single)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		nodes = append(nodes, node{store: store, conn: db})
	}
	return nodes
}

func TestClickHouseAcceptance(t *testing.T) {
	opts, err := adapter.Options()
	if err != nil {
		t.Fatal(err)
	}
	nodes := openNodes(t, opts)
	cli(t, false, "missing 0001_scalar_samples.sql", "--check")
	for i, n := range nodes {
		if count := inspect[uint64](t, n.conn, "SELECT count() FROM system.tables WHERE database=currentDatabase()"); count != 0 {
			t.Fatalf("check changed empty database: %d", count)
		}
		nodes[i].idleBytes = inspect[int64](t, n.conn, memoryQuery)
	}
	// Let the actual packaged command create its data table, then deny the history
	// INSERT. The next command must recover that partial install on the first node.
	password := uuid.NewString()
	for _, n := range nodes {
		if err := n.conn.Exec(t.Context(), "CREATE USER migration_probe IDENTIFIED WITH sha256_password BY ?", password); err != nil {
			t.Fatal(err)
		}
		execute(t, n.conn, "GRANT SELECT, CREATE TABLE ON * TO migration_probe")
		execute(t, n.conn, "GRANT SELECT ON system.* TO migration_probe")
	}
	t.Run("missing-receipt-permission", func(t *testing.T) {
		dsn := url.URL{Scheme: "clickhouse", User: url.UserPassword("migration_probe", password), Host: strings.Join(opts.Addr, ","), Path: "/" + opts.Auth.Database}
		t.Setenv("THINGS_CLICKHOUSE_DSN_FILE", "")
		t.Setenv("THINGS_CLICKHOUSE_DSN", dsn.String())
		cli(t, false, "INSERT(version, script, sha256)")
	})
	if t.Failed() {
		t.FailNow()
	}
	primary := nodes[0]
	const tableID = "SELECT uuid FROM system.tables WHERE database=currentDatabase() AND name='scalar_samples'"
	id := inspect[uuid.UUID](t, primary.conn, tableID)
	retained := ts.Sample{PointID: point(501), ObservedAt: start.AddDate(-2, 0, 0), Value: 7, Version: 1}
	writeBatch(t, primary.store, "migration/retained", retained)
	cli(t, false, "missing 0001_scalar_samples.sql", "--check")
	cli(t, true, fmt.Sprintf("applied=%d", len(nodes)))
	cli(t, true, "schema matches: timeseries=1", "--check")
	cli(t, true, "applied=0")
	checkContract(t, primary.store)
	for _, n := range nodes {
		execute(t, n.conn, "SYSTEM STOP MERGES scalar_samples")
	}
	checkLostAcknowledgment(t, opts, primary)
	if len(nodes) == 2 {
		checkReplicaVisibility(t, nodes)
	}
	checkLoad(t, nodes)

	cli(t, true, "applied=0")
	if after := inspect[uuid.UUID](t, primary.conn, tableID); after != id {
		t.Fatal("reentry replaced the data table")
	}
	ids, _ := dataset()
	for _, n := range nodes {
		assertDataset(t, n.store, ids)
		assertStats(t, n.store, []uuid.UUID{retained.PointID}, ts.Window{Start: retained.ObservedAt, End: retained.ObservedAt.Add(time.Second)}, ts.Stats{Count: 1, Min: 7, Max: 7, Sum: 7, Mean: 7})
		if rows := inspect[uint64](t, n.conn, "SELECT count() FROM timeseries_migrations"); rows != 1 {
			t.Fatalf("unexpected receipt count %d", rows)
		}
	}
	checkExpiredBatch(t, nodes)
	cli(t, false, "structure differs", "--check")
	cli(t, false, "structure differs")
	execute(t, primary.conn, "INSERT INTO timeseries_migrations (version, script, sha256) SETTINGS async_insert=0 VALUES (1,'changed.sql',repeat('0',64))")
	cli(t, false, "unexpected migration history", "--check")
}

// Drop only the post-payload response from a real native connection. The independent
// observer releases the read after it sees committed data on the server.
type dropReply struct {
	net.Conn
	largeWrite atomic.Bool
	release    <-chan struct{}
}

func (c *dropReply) Write(data []byte) (int, error) {
	n, err := c.Conn.Write(data)
	if n >= 4096 {
		c.largeWrite.Store(true)
	}
	return n, err
}

func (c *dropReply) Read(data []byte) (int, error) {
	if c.largeWrite.Load() {
		<-c.release
		c.Conn.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return c.Conn.Read(data)
}

func checkLostAcknowledgment(t *testing.T, opts *ch.Options, n node) {
	t.Helper()
	single := *opts
	single.Addr = opts.Addr[:1]
	release := make(chan struct{})
	var released bool
	unblock := func() {
		if !released {
			close(release)
			released = true
		}
	}
	single.DialContext = func(ctx context.Context, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		return &dropReply{Conn: conn, release: release}, nil
	}
	unreliable, err := adapter.Open(t.Context(), &single)
	if err != nil {
		t.Fatal(err)
	}
	defer unreliable.Close()
	defer unblock()
	b := ts.Batch{ID: "test/lost-reply"}
	at := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	for i := range 1024 {
		b.Samples = append(b.Samples, ts.Sample{PointID: point(400), ObservedAt: at.Add(time.Duration(i) * time.Second), Value: float64(i), Version: 1})
	}
	result := make(chan error, 1)
	go func() { result <- unreliable.WriteBatch(t.Context(), b) }()
	query := "SELECT count() FROM scalar_samples WHERE toYYYYMM(observed_at)=202504"
	deadline := time.Now().Add(15 * time.Second)
	for inspect[uint64](t, n.conn, query) != 1024 {
		select {
		case err := <-result:
			t.Fatalf("write ended before independent observation: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			unblock()
			t.Fatal("server did not commit the batch")
		}
		time.Sleep(10 * time.Millisecond)
	}
	unblock()
	if err := <-result; !errors.Is(err, ts.ErrUnconfirmed) {
		t.Fatalf("lost reply = %v", err)
	}
	writeBatch(t, n.store, b.ID, b.Samples...)
	if got := inspect[uint64](t, n.conn, query); got != 1024 {
		t.Fatalf("retry wrote %d physical rows", got)
	}
	t.Log("Dropped native reply after observing 1024 committed rows; identical retry retained 1024 physical rows")
}

func checkReplicaVisibility(t *testing.T, nodes []node) {
	t.Helper()
	execute(t, nodes[1].conn, "SYSTEM SYNC REPLICA scalar_samples LIGHTWEIGHT")
	execute(t, nodes[1].conn, "SYSTEM STOP REPLICATION QUEUES scalar_samples")
	at := time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)
	sample := ts.Sample{PointID: point(401), ObservedAt: at, Value: 5, Version: 1}
	w := ts.Window{Start: at, End: at.Add(time.Microsecond)}
	began := time.Now()
	writeBatch(t, nodes[0].store, "test/replica-paused", sample)
	ack := time.Since(began)
	want := ts.Stats{Count: 1, Min: 5, Max: 5, Mean: 5, Sum: 5}
	assertStats(t, nodes[0].store, []uuid.UUID{sample.PointID}, w, want)
	assertStats(t, nodes[1].store, []uuid.UUID{sample.PointID}, w, ts.Stats{})
	execute(t, nodes[1].conn, "SYSTEM START REPLICATION QUEUES scalar_samples")
	waitForReplicaRows(t, nodes[1].conn, "SELECT count() FROM scalar_samples WHERE toYYYYMM(observed_at)=202505", 1)
	assertStats(t, nodes[1].store, []uuid.UUID{sample.PointID}, w, want)
	t.Logf("Replica A acknowledged after %v while B was paused; B visible after resumption at %v", ack, time.Since(began))
}

const memoryQuery = "SELECT value FROM system.metrics WHERE metric='MemoryTracking'"

type memoryObservation struct {
	base, peak   int64
	observations int
	err          error
}

// Sample server-tracked bytes on each data node while the write loop is running.
func observeMemory(ctx context.Context, db driver.Conn, initial int64, done <-chan struct{}) <-chan memoryObservation {
	result := make(chan memoryObservation, 1)
	go func() {
		m := memoryObservation{base: initial}
		for {
			var bytes int64
			if err := db.QueryRow(ctx, memoryQuery).Scan(&bytes); err != nil {
				m.err = err
				result <- m
				return
			}
			m.peak = max(m.peak, bytes)
			m.observations++
			select {
			case <-done:
				result <- m
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return result
}

func checkLoad(t *testing.T, nodes []node) {
	t.Helper()
	ids, batches := dataset()
	finished := make(chan struct{})
	defer func() {
		if finished != nil {
			close(finished)
		}
	}()
	var monitors []<-chan memoryObservation
	for _, n := range nodes {
		monitors = append(monitors, observeMemory(t.Context(), n.conn, n.idleBytes, finished))
	}
	began := time.Now()
	for _, b := range batches {
		writeBatch(t, nodes[0].store, b.ID, b.Samples...)
	}
	writer := nodes[0].store
	elapsed := time.Since(began)
	close(finished)
	finished = nil
	for i, monitor := range monitors {
		m := <-monitor
		if m.err != nil {
			t.Fatal(m.err)
		}
		t.Logf("node=%d idle_tracked_bytes=%d write_max_observed_bytes=%d memory_observations=%d", i+1, m.base, m.peak, m.observations)
	}
	raw := "SELECT count() FROM scalar_samples WHERE toYYYYMM(observed_at)=202603"
	old := batches[0].Samples[999]
	fix := old
	fix.Value, fix.Version = 1100, 2
	writeBatch(t, writer, "standard/revision", fix)
	writeBatch(t, nodes[len(nodes)-1].store, batches[0].ID, batches[0].Samples...)
	writeBatch(t, writer, "standard/revision", fix)
	if got := inspect[uint64](t, nodes[0].conn, raw); got != 100001 {
		t.Fatalf("physical rows after identical retries = %d", got)
	}
	writeBatch(t, writer, "standard/late", old)
	if len(nodes) == 2 {
		waitForReplicaRows(t, nodes[1].conn, raw, 100002)
	}
	for i, n := range nodes {
		if got := inspect[uint64](t, n.conn, raw); got != 100002 {
			t.Fatalf("node %d before merge: physical rows=%d", i, got)
		}
		assertDataset(t, n.store, ids)
		reportQueryTime(t, n, ids, "unmerged")
	}
	for _, n := range nodes {
		execute(t, n.conn, "SYSTEM START MERGES scalar_samples")
	}
	execute(t, nodes[0].conn, "OPTIMIZE TABLE scalar_samples PARTITION 202603 FINAL SETTINGS alter_sync=2")
	if len(nodes) == 2 {
		execute(t, nodes[1].conn, "SYSTEM SYNC REPLICA scalar_samples")
	}
	for i, n := range nodes {
		if got := inspect[uint64](t, n.conn, raw); got != 100000 {
			t.Fatalf("node %d after merge: physical rows=%d", i, got)
		}
		assertDataset(t, n.store, ids)
		reportQueryTime(t, n, ids, "merged")
		bytes := inspect[uint64](t, n.conn, "SELECT sum(data_compressed_bytes) FROM system.parts WHERE active AND database=currentDatabase() AND table='scalar_samples' AND partition_id='202603'")
		engine := inspect[string](t, n.conn, "SELECT engine FROM system.tables WHERE database=currentDatabase() AND name='scalar_samples'")
		t.Logf("node=%d engine=%s batch=%d writes=100000 write_time=%v compressed_bytes=%d bytes_per_row=%.4f logical_count=100000 sum=50050100", i+1, engine, batchSize, elapsed, bytes, float64(bytes)/100000)
	}
}

func reportQueryTime(t *testing.T, n node, ids []uuid.UUID, phase string) {
	t.Helper()
	// Five warm reads on one connection pool. The median includes decoding Go results.
	var single, cross [5]time.Duration
	for i := range single {
		began := time.Now()
		rows, err := n.store.ReadPoint(t.Context(), ids[0], loadWindow)
		if err != nil || len(rows) != 1000 {
			t.Fatalf("timed read: %d rows, %v", len(rows), err)
		}
		single[i] = time.Since(began)
		began = time.Now()
		stats, err := n.store.Aggregate(t.Context(), ids, loadWindow)
		if err != nil || stats.Count != 100000 {
			t.Fatalf("timed aggregate: %+v, %v", stats, err)
		}
		cross[i] = time.Since(began)
	}
	slices.Sort(single[:])
	slices.Sort(cross[:])
	t.Logf("phase=%s single_point_median=%v cross_point_median=%v", phase, single[2], cross[2])
}
