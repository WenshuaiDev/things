package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestBacklogTimeoutKeepsSpoolWritable(t *testing.T) {
	dir := t.TempDir()
	local, err := NewLocal("rules.json", dir)
	if err != nil {
		t.Fatal(err)
	}
	const segments = 32000
	for i := range segments {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)+".pending"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A fast filesystem can finish within the short budget. The expired
	// budget exercises the unknown-count branch on every supported machine.
	for _, budget := range []time.Duration{8 * time.Millisecond, 0} {
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		err := local.CheckBacklog(ctx)
		cancel()
		if err == nil {
			if budget == 0 || local.PendingSegments() != segments {
				t.Fatalf("count under budget %s: %d", budget, local.PendingSegments())
			}
		} else if !errors.Is(err, context.DeadlineExceeded) || local.PendingSegments() != -1 {
			t.Fatalf("failed count under budget %s: %d, %v", budget, local.PendingSegments(), err)
		}
		if err := local.CheckSpool(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := local.CheckBacklog(t.Context()); err != nil || local.PendingSegments() != segments {
		t.Fatalf("recovered count: %d, %v", local.PendingSegments(), err)
	}
}
