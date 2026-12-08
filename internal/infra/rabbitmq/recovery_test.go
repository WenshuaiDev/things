//go:build rabbitmq_integration

package rabbitmq

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
)

const loadBatch = 128
const loadPayload = 128
const warmRecords = 4096
const loadPublisher = "node-recovery"

func loadRecords(device string, first int64, n int) []m.Record {
	batch := make([]m.Record, n)
	for i := range batch {
		id := first + int64(i)
		body := make([]byte, loadPayload)
		for j := 0; j < len(body); j += 8 {
			binary.BigEndian.PutUint64(body[j:], uint64(id)+uint64(j))
		}
		batch[i] = m.Record{Device: device, ID: id, Body: body}
	}
	return batch
}

func verifyLoad(t *testing.T, ctx context.Context, r m.Cursor, device string, first, last int64) m.Entry {
	t.Helper()
	var entry m.Entry
	for id := first; id <= last; id++ {
		var err error
		entry, err = r.Next(ctx)
		must(t, err)
		if entry.ID != id || entry.Publisher != loadPublisher || entry.Device != device || !bytes.Equal(entry.Body, loadRecords(device, id, 1)[0].Body) {
			t.Fatalf("physical record at offset %d: expected ID %d, got %d from %s", entry.Offset, id, entry.ID, entry.Publisher)
		}
	}
	return entry
}

func TestRabbitNodeRecovery(t *testing.T) {
	dir := os.Getenv("THINGS_RECOVERY_DIR")
	if dir == "" {
		t.Skip("requires host-coordinated broker interruption")
	}
	cfg := installed(t)
	gw := asRole(t, cfg, cfg.Gateway)
	core := asRole(t, cfg, cfg.Core)
	s := m.Shard{Stream: m.Raw, Index: 1}
	dev := deviceOn(t, s.Index)
	live := sub(t, core, s, "survive-restart", 0)
	start := time.Now()
	for first := int64(1); first <= warmRecords; first += loadBatch {
		must(t, gw.Append(bounded(t), s, loadPublisher, loadRecords(dev, first, loadBatch)))
	}
	elapsed := time.Since(start)
	committed := verifyLoad(t, bounded(t), live, dev, 1, warmRecords)
	must(t, committed.Commit(bounded(t)))
	at := time.Now()
	must(t, os.WriteFile(filepath.Join(dir, "interrupt-ready"), []byte("ready\n"), 0600))
	var confirmed int64 = warmRecords
	var attempted int64
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		attempted = confirmed + loadBatch
		err := gw.Append(ctx, s, loadPublisher, loadRecords(dev, confirmed+1, loadBatch))
		if err != nil {
			if ctx.Err() != nil {
				t.Fatalf("no interruption within bound: %v", err)
			}
			break
		}
		confirmed = attempted
		time.Sleep(4 * time.Millisecond)
	}
	detected := time.Now()
	deadline := time.Now().Add(85 * time.Second)
	for {
		_, err := os.Stat(filepath.Join(dir, "resumed"))
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			t.Fatalf("waiting for restarted broker: %v", err)
		}
		time.Sleep(30 * time.Millisecond)
	}
	restored := time.Now()
	observer := asRole(t, cfg, cfg.Core)
	env, err := observer.environment()
	must(t, err)
	sequence, err := env.QuerySequence(loadPublisher, partitionName(s))
	must(t, err)
	if sequence > attempted || sequence < 0 {
		t.Fatalf("unexpected recovered publishing ID %d (attempted %d)", sequence, attempted)
	}
	recovered := sub(t, observer, s, "inspect-recovered", 0)
	physical := verifyLoad(t, bounded(t), recovered, dev, 1, sequence)
	noEntry(t, recovered)
	must(t, recovered.Close())
	// Keep the complete source journal for this experiment, including the
	// interrupted batch. Identical older records must be filtered by the broker.
	replayStart := time.Now()
	for first := int64(1); first <= attempted; first += loadBatch {
		must(t, gw.Append(bounded(t), s, loadPublisher, loadRecords(dev, first, loadBatch)))
	}
	terminal := attempted + 1
	must(t, gw.Append(bounded(t), s, loadPublisher, loadRecords(dev, terminal, 1)))
	replayElapsed := time.Since(replayStart)
	final := sub(t, observer, s, "after-replay", 0)
	tail := verifyLoad(t, bounded(t), final, dev, 1, terminal)
	noEntry(t, final)
	// An existing subscription must eventually deliver the post-recovery record.
	// The old session may already have delivered an uncommitted prefix once.
	liveCtx := bounded(t)
	seen := committed.ID
	for seen < terminal {
		e, err := live.Next(liveCtx)
		must(t, err)
		if e.ID > seen+1 || e.Publisher != loadPublisher {
			t.Fatalf("gap after reconnect: previous %d, got %d", seen, e.ID)
		}
		seen = max(seen, e.ID)
		if e.ID == terminal {
			must(t, e.Commit(liveCtx))
		}
	}
	t.Logf("node SIGKILL, same volume: payload=%dB batch=%d, warm=%d in %s (%.0f records/s); last_confirmed=%d attempted=%d recovered_publishing_ID=%d recovered_physical_offset=%d confirmed_tail_loss=%d; final_ID=%d final_offset=%d; trigger_to_failure=%s failure_to_ready=%s replay=%s", loadPayload, loadBatch, warmRecords, elapsed, float64(warmRecords)/elapsed.Seconds(), confirmed, attempted, sequence, physical.Offset, max(int64(0), confirmed-sequence), terminal, tail.Offset, detected.Sub(at), restored.Sub(detected), replayElapsed)
}
