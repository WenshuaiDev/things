//go:build postgres_integration

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	v1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/infra/observability"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/platform/service"
	kerrors "github.com/go-kratos/kratos/v3/errors"
)

// Change only a handler in this test process. The persisted module contract and
// the production command, listeners, dependency checks and signal path all match.
func drainAssembly() []module.Descriptor {
	modules := releaseModules()
	modules[0].Services = []module.Service{module.Bind[v1.VersionServiceHTTPServer](
		&v1.VersionService_ServiceDesc, v1.RegisterVersionServiceHTTPServer, &heldVersion{})}
	return modules
}

type heldVersion struct{ service.VersionService }

func (h *heldVersion) GetVersion(ctx context.Context, req *v1.GetVersionRequest) (*v1.GetVersionResponse, error) {
	if observability.From(ctx).Request == "held-request" {
		wait, err := http.NewRequestWithContext(ctx, http.MethodGet, os.Getenv("THINGS_TEST_HOLD_URL"), nil)
		if err != nil {
			return nil, err
		}
		res, err := http.DefaultClient.Do(wait)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, kerrors.ServiceUnavailable("DRAIN_CANCELLED", "work cancelled during shutdown")
			}
			return nil, err
		}
		res.Body.Close()
	}
	return h.VersionService.GetVersion(ctx, req)
}

func checkActiveShutdown(t *testing.T, dsn, mode string) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	control := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		close(started)
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}))
	defer control.Close()
	defer finish()

	const public = "http://127.0.0.1:18211/api/ui/v1/platform/version"
	const ready = "http://127.0.0.1:18212/readyz"
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, self, "server", "--roles", "api", "--http-addr", "127.0.0.1:18211",
		"--grpc-addr", "127.0.0.1:19211", "--internal-addr", "127.0.0.1:18212")
	cmd.Env = append(os.Environ(), "THINGS_TEST_ASSEMBLY=drain", "THINGS_POSTGRES_DSN="+dsn,
		"THINGS_SHUTDOWN_TIMEOUT=400ms", "THINGS_TEST_HOLD_URL="+control.URL)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Log(log.String())
		}
	}()
	call := func(url, id string) (int, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return 0, err.Error()
		}
		req.Header.Set("X-Request-ID", id)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			return 0, err.Error()
		}
		return res.StatusCode, string(b)
	}
	awaitStatus := func(want int) {
		t.Helper()
		for {
			status, body := call(ready, "probe")
			if status == want {
				return
			}
			if ctx.Err() != nil {
				t.Fatalf("readiness status=%d, want %d: %s", status, want, body)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	awaitStatus(200)
	type reply struct {
		code int
		body string
	}
	held := make(chan reply, 1)
	go func() { code, body := call(public, "held-request"); held <- reply{code, body} }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("request never reached the registered handler")
	}
	before := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	awaitStatus(503)
	if code, body := call(public, "second"); code != 503 {
		t.Fatalf("new request during shutdown: %d %s", code, body)
	}
	if mode == "complete" {
		finish()
	}
	result := <-held
	if mode == "complete" && result.code != 200 || mode == "deadline" && (result.code != 503 || !bytes.Contains([]byte(result.body), []byte("DRAIN_CANCELLED"))) {
		t.Fatalf("in-flight %s: %d %s", mode, result.code, result.body)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("role shutdown: %v", err)
	}
	elapsed := time.Since(before)
	if elapsed > 3*time.Second || !bytes.Contains(log.Bytes(), []byte(`"in_flight":1`)) {
		t.Fatalf("shutdown %s with a live request: %v", mode, elapsed)
	}
	t.Logf("%s: ready=503 new=503 in-flight=%d exit=0 elapsed=%s", mode, result.code, elapsed)
}
