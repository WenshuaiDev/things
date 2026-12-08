//go:build rabbitmq_integration

package rabbitmq

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

func installed(t *testing.T) InstallConfig {
	t.Helper()
	cfg, err := ReadInstall(os.Getenv("THINGS_RABBITMQ_CONFIG_FILE"))
	must(t, err)
	return cfg
}

func asRole(t *testing.T, cfg InstallConfig, a Account) *Broker {
	t.Helper()
	base, err := url.Parse(cfg.URL)
	must(t, err)
	address := func(scheme, port string) string {
		u := url.URL{Scheme: scheme, Host: net.JoinHostPort(base.Hostname(), port), Path: "/" + cfg.VHost, User: url.UserPassword(a.User, a.Password)}
		return u.String()
	}
	b, err := Open(Config{StreamURL: address("rabbitmq-stream", "5552"), AMQPURL: address("amqp", "5672"), Partitions: cfg.Partitions})
	must(t, err)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func deviceOn(t *testing.T, partition int) string {
	t.Helper()
	for n := 0; n < 1000; n++ {
		device := fmt.Sprintf("device-%d", n)
		i, err := m.Partition(device, 2)
		must(t, err)
		if i == partition {
			return device
		}
	}
	t.Fatal("could not select test device")
	return ""
}

func series(device string, from int64, count int) []m.Record {
	batch := make([]m.Record, count)
	for n := range batch {
		id := from + int64(n)
		batch[n] = m.Record{Device: device, ID: id, Body: []byte(strconv.FormatInt(id, 10))}
	}
	return batch
}

func migrateCLI(t *testing.T, ok bool, expect string, args ...string) {
	t.Helper()
	bin := os.Getenv("THINGS_TEST_PLATFORM")
	if bin == "" {
		t.Fatal("THINGS_TEST_PLATFORM is required")
	}
	cmd := exec.CommandContext(bounded(t), bin, append([]string{"migrate", "--store", "rabbitmq"}, args...)...)
	out, err := cmd.CombinedOutput()
	if (err == nil) != ok || !strings.Contains(string(out), expect) {
		t.Fatalf("migrate %v: %v, %s", args, err, out)
	}
}

func TestRabbitTopology(t *testing.T) {
	cfg := installed(t)
	migrateCLI(t, false, "missing", "--check")
	api := manager{cfg: cfg, http: &http.Client{Timeout: 3 * time.Second}}
	for _, path := range []string{"exchanges/" + cfg.VHost + "/things.raw", "queues/" + cfg.VHost + "/things.raw-0", "users/" + cfg.Gateway.User} {
		if err := api.request(bounded(t), "GET", path, nil, nil); !errors.Is(err, missing) {
			t.Fatalf("empty check touched %s: %v", path, err)
		}
	}
	migrateCLI(t, true, "applied=")
	migrateCLI(t, true, "topology matches", "--check")
	b := asRole(t, cfg, cfg.Gateway)
	shard := m.Shard{Stream: m.Raw, Index: 0}
	records := series(deviceOn(t, 0), 1, 1)
	must(t, b.Append(bounded(t), shard, "installer-reentry", records))
	migrateCLI(t, true, "applied=0")
	core := asRole(t, cfg, cfg.Core)
	r := sub(t, core, shard, "installed-data", 0)
	one := nextEntry(t, r, 1)
	if one.Publisher != "installer-reentry" {
		t.Fatalf("unexpected record after install: %s", one.Publisher)
	}
	must(t, one.Commit(bounded(t)))
	must(t, core.Close())
	if _, err := r.Next(bounded(t)); !errors.Is(err, m.ErrClosed) {
		t.Fatalf("closed broker retained consumer: %v", err)
	}
	core = asRole(t, cfg, cfg.Core)
	wrong := cfg
	wrong.Partitions++
	_, err := Install(bounded(t), wrong, true)
	if err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("partition drift: %v", err)
	}
	_, err = Install(bounded(t), wrong, false)
	if err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("unsafe resize accepted: %v", err)
	}
	migrateCLI(t, true, "topology matches", "--check")
	// Remove one binding in this newly installed test vhost, as if install had
	// stopped between creating the stream queue and binding its partition.
	route := "bindings/" + cfg.VHost + "/e/things.raw/q/things.raw-0"
	var bindings []struct {
		Key string `json:"properties_key"`
	}
	must(t, api.request(bounded(t), "GET", route, nil, &bindings))
	if len(bindings) != 1 {
		t.Fatalf("expected one installed partition binding, got %d", len(bindings))
	}
	must(t, api.request(bounded(t), "DELETE", route+"/"+url.PathEscape(bindings[0].Key), nil, nil))
	migrateCLI(t, false, "missing binding", "--check")
	migrateCLI(t, false, "missing binding", "--check")
	migrateCLI(t, true, "applied=1,")
	migrateCLI(t, true, "topology matches", "--check")
	verify := sub(t, core, shard, "after-binding-repair", 0)
	if e := nextEntry(t, verify, 1); e.Publisher != "installer-reentry" || e.Offset != one.Offset {
		t.Fatal("binding repair changed the stream")
	}
}

func TestRabbitContract(t *testing.T) {
	cfg := installed(t)
	checkContract(t, asRole(t, cfg, cfg.Core), cfg.VHost)
}

func requireDenied(t *testing.T, err error) {
	t.Helper()
	var a *amqp.Error
	if errors.Is(err, stream.CodeAccessRefused) || errors.As(err, &a) && a.Code == 403 {
		return
	}
	t.Fatalf("expected broker access refusal, got %v", err)
}

func TestRabbitPermissions(t *testing.T) {
	cfg := installed(t)
	core := asRole(t, cfg, cfg.Core)
	gateway := asRole(t, cfg, cfg.Gateway)
	runner := asRole(t, cfg, cfg.Runners[0].Account)
	ctx := bounded(t)
	must(t, core.DeclareIngress(ctx))
	policy := m.RetryPolicy{Retries: 2, MinDelay: 150 * time.Millisecond, MaxDelay: 300 * time.Millisecond}
	own := cfg.Runners[0].Kind
	for _, kind := range []string{own, "other"} {
		must(t, core.DeclareTask(ctx, kind, policy))
	}
	ch, err := gateway.channel(ctx)
	must(t, err)
	_, err = ch.Consume(ingress, "allowed", false, false, false, false, nil)
	must(t, err)
	must(t, ch.Close())
	raw := m.Shard{Stream: m.Raw, Index: 0}
	must(t, gateway.Append(ctx, raw, "gateway-permissions", series(deviceOn(t, 0), 1, 1)))
	_, err = gateway.Subscribe(ctx, m.Subscription{Shard: raw, Group: "forbidden"})
	requireDenied(t, err)
	requireDenied(t, gateway.Append(ctx, m.Shard{Stream: m.Standard, Index: 0}, "forbidden", series(deviceOn(t, 0), 1, 1)))
	_, err = gateway.Tasks(ctx, own)
	requireDenied(t, err)
	requireDenied(t, gateway.DeclareIngress(ctx))
	must(t, core.Enqueue(ctx, own, m.Message{ID: "rbac", Body: []byte("rbac")}, time.Time{}))
	recv, err := runner.Tasks(ctx, own)
	must(t, err)
	defer recv.Close()
	task := nextDelivery(t, recv, "rbac")
	must(t, task.Retry())
	task = nextDelivery(t, recv, "rbac")
	must(t, task.Ack())
	_, err = runner.Tasks(ctx, "other")
	requireDenied(t, err)
	requireDenied(t, runner.DeclareTask(ctx, "other", policy))
	// A synchronous exchange declaration returns the broker's permission error.
	ch, err = runner.channel(ctx)
	must(t, err)
	requireDenied(t, exchange(ch, events))
	_ = ch.Close()
	requireDenied(t, runner.Enqueue(ctx, own, m.Message{ID: "forbidden"}, time.Time{}))
	ch, err = core.channel(ctx)
	must(t, err)
	requireDenied(t, exchange(ch, "outside-platform"))
	_ = ch.Close()
}

// Drop the native client's positive receipt before the adapter sees it. The
// independent consumer observes the original append before the caller times out.
func TestRabbitLostConfirmation(t *testing.T) {
	cfg := installed(t)
	gw := asRole(t, cfg, cfg.Gateway)
	core := asRole(t, cfg, cfg.Core)
	s := m.Shard{Stream: m.Raw, Index: 0}
	records := series(deviceOn(t, 0), 40, 4)
	const publisher = "confirmation-loss"
	must(t, gw.Append(bounded(t), s, publisher, records[:1]))
	observer := sub(t, core, s, "confirm-observer", 0)
	for {
		e, err := observer.Next(bounded(t))
		must(t, err)
		if e.Publisher == publisher {
			if e.ID != 40 {
				t.Fatal("unexpected first ID")
			}
			break
		}
	}
	w := gw.writers[writerKey{s, publisher}]
	w.mu.Lock()
	original := w.confirms
	lost := make(chan []*stream.ConfirmationStatus)
	w.confirms = lost
	w.mu.Unlock()
	got := make(chan struct{})
	go func() {
		defer close(lost)
		for frame := range original {
			if len(frame) > 0 {
				select {
				case <-got:
				default:
					close(got)
				}
			}
		}
	}()
	pending, cancel := context.WithCancel(bounded(t))
	defer cancel()
	returned := make(chan error, 1)
	go func() { returned <- gw.Append(pending, s, publisher, records[1:3]) }()
	first := nextEntry(t, observer, 41)
	second := nextEntry(t, observer, 42)
	select {
	case <-got:
	case <-pending.Done():
		t.Fatal("broker did not confirm the original append")
	}
	cancel()
	if err := <-returned; !errors.Is(err, m.ErrUnconfirmed) {
		t.Fatalf("caller expected an unknown result: %v", err)
	}
	must(t, gw.Close())
	restarted := asRole(t, cfg, cfg.Gateway)
	must(t, restarted.Append(bounded(t), s, publisher, records[1:]))
	end := nextEntry(t, observer, 43)
	noEntry(t, observer)
	independent := sub(t, core, s, "confirm-replay", first.Offset)
	for _, id := range []int64{41, 42, 43} {
		e := nextEntry(t, independent, id)
		if e.Publisher != publisher || string(e.Body) != strconv.FormatInt(id, 10) {
			t.Fatalf("replay envelope %+v", e)
		}
	}
	noEntry(t, independent)
	t.Logf("write-only publisher retry: IDs 41,42 already visible at offsets %d,%d, next distinct ID 43 at %d; full reread yielded three records", first.Offset, second.Offset, end.Offset)
}

func takeoverShard(t *testing.T) m.Shard {
	i, err := m.Partition("device-17", 2)
	must(t, err)
	return m.Shard{Stream: m.Standard, Index: 1 - i}
}

func TestConsumerProcess(t *testing.T) {
	if os.Getenv("THINGS_CONSUMER_CHILD") != "1" {
		t.Skip("child process only")
	}
	cfg := installed(t)
	client := asRole(t, cfg, cfg.Core)
	s := takeoverShard(t)
	reader := sub(t, client, s, "process-takeover", 0)
	for _, id := range []int64{1, 2} {
		e := nextEntry(t, reader, id)
		must(t, e.Commit(bounded(t)))
	}
	held := nextEntry(t, reader, 3)
	fmt.Printf("READY %d\n", held.Offset)
	<-t.Context().Done()
}

func TestRabbitProcessTakeover(t *testing.T) {
	cfg := installed(t)
	core := asRole(t, cfg, cfg.Core)
	s := takeoverShard(t)
	must(t, core.Append(bounded(t), s, "process-test", series(deviceOn(t, s.Index), 1, 5)))
	executable, err := os.Executable()
	must(t, err)
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestConsumerProcess$", "-test.timeout=60s")
	cmd.Env = append(os.Environ(), "THINGS_CONSUMER_CHILD=1")
	out, err := cmd.StdoutPipe()
	must(t, err)
	cmd.Stderr = os.Stderr
	must(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	ready := make(chan int64, 1)
	go func() {
		defer close(ready)
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			var off int64
			if _, err := fmt.Sscanf(scan.Text(), "READY %d", &off); err == nil {
				ready <- off
				return
			}
		}
	}()
	var held int64
	select {
	case off, ok := <-ready:
		if !ok {
			t.Fatal("active consumer exited before checkpoint")
		}
		held = off
	case <-bounded(t).Done():
		t.Fatal("active consumer did not become ready")
	}
	standby := sub(t, core, s, "process-takeover", 0)
	noEntry(t, standby)
	archive := sub(t, core, s, "process-archive", 0)
	for id := int64(1); id <= 5; id++ {
		nextEntry(t, archive, id)
	}
	start := time.Now()
	must(t, cmd.Process.Kill())
	if err = cmd.Wait(); err == nil {
		t.Fatal("active consumer did not exit by signal")
	}
	next := nextEntry(t, standby, 3)
	if next.Offset != held {
		t.Fatalf("standby started at %d, expected %d", next.Offset, held)
	}
	t.Logf("process takeover %s, first redelivery ID %d at offset %d", time.Since(start), next.ID, next.Offset)
	for _, id := range []int64{4, 5} {
		e := nextEntry(t, standby, id)
		must(t, e.Commit(bounded(t)))
	}
	noEntry(t, standby)
}
