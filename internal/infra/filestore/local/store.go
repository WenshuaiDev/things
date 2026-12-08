// Package local stores immutable raw payloads below an application-owned directory.
// Each logical key gets a directory, so "a" and "a/b" can both be objects.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/filestore"
)

type Store struct{ root *os.Root }

func Open(directory string) (*Store, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	return &Store{root: root}, nil
}

func (s *Store) Close() error { return s.root.Close() }

const sealed = ".sealed"
const partial = ".partial"

// Writers and deleters lock the stable key directory, including across
// processes. Closing the descriptor or terminating the process drops the lock.
func (s *Store) lock(ctx context.Context, key string) (*os.File, error) {
	dir, err := s.root.Open(key)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Millisecond):
		}
	}
	dir.Close()
	return nil, err
}

func (s *Store) syncParents(key string) error {
	// A competing process may have made a directory without yet syncing its parent.
	for name := key; ; name = path.Dir(name) {
		dir, err := s.root.Open(name)
		if err != nil {
			return err
		}
		err = dir.Sync()
		dir.Close()
		if err != nil || name == "." {
			return err
		}
	}
}

func (s *Store) Put(ctx context.Context, key string, source io.Reader) (filestore.Object, error) {
	if err := filestore.CheckKey(key); err != nil {
		return filestore.Object{}, err
	}
	if err := ctx.Err(); err != nil {
		return filestore.Object{}, err
	}
	if err := s.root.MkdirAll(key, 0700); err != nil {
		return filestore.Object{}, err
	}
	dir, err := s.lock(ctx, key)
	if err != nil {
		return filestore.Object{}, err
	}
	defer dir.Close()
	tmp, final := key+"/"+partial, key+"/"+sealed
	// Under the lock, a leftover partial can only belong to a dead writer.
	if err := s.root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return filestore.Object{}, err
	}
	var obj filestore.Object
	existing, err := s.root.Open(final)
	switch {
	case err == nil:
		defer existing.Close()
		// Recovery must also work when there is no room for a second copy.
		obj, err = filestore.Copy(ctx, io.Discard, key, source)
		if err != nil {
			return filestore.Object{}, err
		}
		prior, err := filestore.Copy(ctx, io.Discard, key, existing)
		if err != nil {
			return filestore.Object{}, err
		}
		if prior != obj {
			return filestore.Object{}, fmt.Errorf("%w: %s", filestore.ErrConflict, key)
		}
	case errors.Is(err, fs.ErrNotExist):
		defer s.root.Remove(tmp)
		obj, err = s.writeStage(ctx, key, tmp, source)
		if err != nil {
			return filestore.Object{}, err
		}
		if err = ctx.Err(); err != nil {
			return filestore.Object{}, err
		}
		if err = s.root.Rename(tmp, final); err != nil {
			return filestore.Object{}, err
		}
	default:
		return filestore.Object{}, err
	}
	if err = s.syncParents(key); err != nil {
		return filestore.Object{}, err
	}
	return obj, nil
}

func (s *Store) writeStage(ctx context.Context, key, tmp string, source io.Reader) (obj filestore.Object, err error) {
	file, err := s.root.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return obj, err
	}
	// A delayed write error on close must reach Put before it publishes this file.
	defer func() { err = errors.Join(err, file.Close()) }()
	obj, err = filestore.Copy(ctx, file, key, source)
	if err != nil {
		return obj, err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return obj, err
	}
	check, err := filestore.Copy(ctx, io.Discard, key, file)
	if err != nil {
		return obj, err
	}
	if check != obj {
		return obj, fmt.Errorf("staged object %q failed readback", key)
	}
	now := time.Now()
	if err = s.root.Chtimes(tmp, now, now); err != nil {
		return obj, err
	}
	return obj, file.Sync()
}

type section struct {
	*io.SectionReader
	io.Closer
}

func (s *Store) ReadRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if err := filestore.CheckKey(key); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := s.root.Open(key + "/" + sealed)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil {
		err = filestore.CheckRange(info.Size(), offset, length)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return section{io.NewSectionReader(file, offset, length), file}, nil
}

func (s *Store) List(ctx context.Context, prefix string, visit func(filestore.Entry) error) error {
	if visit == nil {
		return fs.ErrInvalid
	}
	return fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if name != "." && !strings.HasPrefix(name, prefix) && !strings.HasPrefix(prefix, name+"/") {
				return fs.SkipDir
			}
			return nil
		}
		key := path.Dir(name)
		if d.Name() != sealed || !strings.HasPrefix(key, prefix) {
			return nil
		}
		info, err := d.Info()
		// Delete may have removed this entry since the directory was read.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return visit(filestore.Entry{Key: key, Size: info.Size(), SealedAt: info.ModTime().UTC()})
	})
}

func (s *Store) Delete(ctx context.Context, key string) error {
	if err := filestore.CheckKey(key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := s.lock(ctx, key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = s.root.Remove(key + "/" + sealed); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err = s.root.Remove(key + "/" + partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return dir.Sync()
}
