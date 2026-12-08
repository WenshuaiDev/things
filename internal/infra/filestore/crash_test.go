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
	"path/filepath"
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

// The observer can check this test owner's reference after the writer dies.
func crashReference(marker string, pause bool) registerFuncs {
	return registerFuncs{
		save: func(_ context.Context, obj filestore.Object) error {
			if pause {
				signalParent()
			}
			return os.WriteFile(marker, []byte(obj.SHA256), 0600)
		},
		exists: func(_ context.Context, obj filestore.Object) (bool, error) {
			digest, err := os.ReadFile(marker)
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return string(digest) == obj.SHA256, err
		},
	}
}

func TestFileWriterProcess(t *testing.T) {
	root := os.Getenv("THINGS_TEST_WRITER_ROOT")
	if root == "" {
		t.Skip("child process only")
	}
	s := openLocal(t, root)
	phase := os.Getenv("THINGS_TEST_WRITER_PHASE")
	refs := crashReference(os.Getenv("THINGS_TEST_WRITER_REFERENCE"), phase == "before-registration")
	var body io.Reader = strings.NewReader("0123456789")
	if phase == "during-write" {
		body = io.MultiReader(strings.NewReader("0123"), waitForKill{})
	}
	_, err := filestore.SealAndRegister(t.Context(), s, "interrupted", body, refs)
	t.Fatalf("writer returned: %v", err)
}

func TestInterruptedFileWriter(t *testing.T) {
	for _, phase := range []string{"during-write", "before-registration"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(t.TempDir(), "reference")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFileWriterProcess$")
			cmd.Env = append(os.Environ(), "THINGS_TEST_WRITER_ROOT="+root, "THINGS_TEST_WRITER_PHASE="+phase, "THINGS_TEST_WRITER_REFERENCE="+marker)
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
				if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("premature business reference: %v", err)
				}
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
			refs := crashReference(marker, false)
			obj, err := filestore.SealAndRegister(ctx, reopened, "interrupted", strings.NewReader("0123456789"), refs)
			if err != nil || read(t, reopened, obj.Key, 3, 4) != "3456" {
				t.Fatalf("recovery register: %+v %v", obj, err)
			}
			if found, err := refs.Registered(ctx, obj); !found || err != nil {
				t.Fatalf("reference after retry: %v, %v", found, err)
			}
		})
	}
}

func TestRetryDoesNotStageASecondCopy(t *testing.T) {
	root := t.TempDir()
	s := openLocal(t, root)
	original := put(t, s, "retry", "1234")
	dir := filepath.Join(root, "retry")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0700) })
	reader, writer := io.Pipe()
	defer writer.Close()
	finished := make(chan error, 1)
	go func() {
		obj, err := s.Put(t.Context(), "retry", reader)
		if err == nil && obj != original {
			err = errors.New("retry changed receipt")
		}
		reader.CloseWithError(err)
		finished <- err
	}()
	if _, err := writer.Write([]byte("1234")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("retry staged an extra payload: %v, %v", entries, err)
	}
	writer.Close()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}
