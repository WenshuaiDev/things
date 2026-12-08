package filestore_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/filestore"
)

type waitForKill struct{}

func (waitForKill) Read([]byte) (int, error) {
	signalParent()
	return 0, io.EOF
}

func signalParent() {
	fmt.Println("at interruption")
	for {
		time.Sleep(time.Hour)
	}
}

func TestFileWriterProcess(t *testing.T) {
	root := os.Getenv("THINGS_TEST_WRITER_ROOT")
	if root == "" {
		t.Skip("child process only")
	}
	s := openLocal(t, root)
	refs := registerFuncs{save: func(context.Context, filestore.Object) error {
		signalParent()
		return nil
	}}
	var body io.Reader = strings.NewReader("0123456789")
	if os.Getenv("THINGS_TEST_WRITER_PHASE") == "during-write" {
		body = io.MultiReader(strings.NewReader("0123"), waitForKill{})
	}
	_, err := filestore.SealAndRegister(t.Context(), s, "interrupted", body, refs)
	t.Fatalf("writer returned: %v", err)
}

func TestInterruptedFileWriter(t *testing.T) {
	for _, phase := range []string{"during-write", "before-registration"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFileWriterProcess$")
			cmd.Env = append(os.Environ(), "THINGS_TEST_WRITER_ROOT="+root, "THINGS_TEST_WRITER_PHASE="+phase)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			line, err := bufio.NewReader(out).ReadString('\n')
			if err != nil || line != "at interruption\n" {
				t.Fatalf("child did not reach checkpoint: %q %v", line, err)
			}
			check := func(s filestore.Store) {
				t.Helper()
				if phase == "during-write" {
					if _, err := s.ReadRange(ctx, "interrupted", 0, 1); !errors.Is(err, fs.ErrNotExist) {
						t.Fatalf("partial visible: %v", err)
					}
					if got := keys(t, s, ""); len(got) != 0 {
						t.Fatalf("partial listed: %v", got)
					}
				} else if got := read(t, s, "interrupted", 0, 10); got != "0123456789" {
					t.Fatal(got)
				}
			}
			observer := openLocal(t, root)
			check(observer)
			if phase == "during-write" {
				wait, stop := context.WithTimeout(ctx, 30*time.Millisecond)
				_, err := observer.Put(wait, "interrupted", strings.NewReader("racing write"))
				stop()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("concurrent process acquired writer's staging file: %v", err)
				}
			}
			if err = cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if err = cmd.Wait(); err == nil {
				t.Fatal("expected writer to have been killed")
			}
			reopened := openLocal(t, root)
			check(reopened)
			calls := 0
			refs := registerFuncs{save: func(context.Context, filestore.Object) error {
				calls++
				return nil
			}}
			obj, err := filestore.SealAndRegister(ctx, reopened, "interrupted", strings.NewReader("0123456789"), refs)
			if err != nil || calls != 1 || read(t, reopened, obj.Key, 3, 4) != "3456" {
				t.Fatalf("recovery register: %+v %d %v", obj, calls, err)
			}
		})
	}
}
