// Package memory supplies the file-object contract for module tests.
package memory

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/filestore"
)

type stored struct {
	object   filestore.Object
	content  []byte
	sealedAt time.Time
}

type Store struct {
	mu      sync.RWMutex
	objects map[string]stored
}

func New() *Store { return &Store{objects: make(map[string]stored)} }

func (s *Store) Put(ctx context.Context, key string, src io.Reader) (filestore.Object, error) {
	if err := filestore.CheckKey(key); err != nil {
		return filestore.Object{}, err
	}
	var buf bytes.Buffer
	obj, err := filestore.Copy(ctx, &buf, key, src)
	if err != nil {
		return filestore.Object{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if prior, exists := s.objects[key]; exists {
		if prior.object != obj {
			return filestore.Object{}, filestore.ErrConflict
		}
		return obj, nil
	}
	s.objects[key] = stored{obj, buf.Bytes(), time.Now().UTC()}
	return obj, nil
}

func (s *Store) ReadRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if err := filestore.CheckKey(key); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.objects[key]
	if !ok {
		return nil, fs.ErrNotExist
	}
	if err := filestore.CheckRange(item.object.Size, offset, length); err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(item.content[offset : offset+length])), nil
}

func (s *Store) List(ctx context.Context, prefix string, visit func(filestore.Entry) error) error {
	if visit == nil {
		return fs.ErrInvalid
	}
	s.mu.RLock()
	var entries []filestore.Entry
	for key, item := range s.objects {
		if strings.HasPrefix(key, prefix) {
			entries = append(entries, filestore.Entry{Key: key, Size: item.object.Size, SealedAt: item.sealedAt})
		}
	}
	s.mu.RUnlock()
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(e); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *Store) Delete(ctx context.Context, key string) error {
	if err := filestore.CheckKey(key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}
