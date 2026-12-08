// Package filestore defines immutable objects shared by archives, attachments,
// extension packages and exports. Keys are logical names relative to the store.
package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"strings"
	"time"
)

var (
	ErrConflict = errors.New("sealed object has different contents")
	ErrRange    = errors.New("invalid object byte range")
)

type Object struct {
	Key    string
	Size   int64
	SHA256 string
}

type Entry struct {
	Key      string
	Size     int64
	SealedAt time.Time
}

type Store interface {
	// Put consumes the source and seals its exact bytes. An identical retry
	// succeeds. A conflicting retry leaves the already sealed bytes intact.
	Put(context.Context, string, io.Reader) (Object, error)
	// ReadRange reads exactly length bytes from offset. Missing keys match fs.ErrNotExist.
	ReadRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	// List visits sealed keys with the literal prefix. Order is unspecified.
	List(ctx context.Context, prefix string, visit func(Entry) error) error
	// Delete is idempotent. The caller owns the reference and retention checks.
	Delete(context.Context, string) error
}

func CheckKey(key string) error {
	if !fs.ValidPath(key) || key == "." || len(key) > 1024 || strings.ContainsAny(key, "\\\x00") {
		return fs.ErrInvalid
	}
	for part := range strings.SplitSeq(key, "/") {
		if part == ".sealed" || part == ".partial" || len(part) > 255 {
			return fs.ErrInvalid
		}
	}
	return nil
}

func CheckRange(size, offset, length int64) error {
	if offset < 0 || length < 0 || offset > size || length > size-offset {
		return ErrRange
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

// Copy hashes the bytes that passed through dst. The caller supplies an
// interruptible source if individual source reads can block indefinitely.
func Copy(ctx context.Context, dst io.Writer, key string, src io.Reader) (Object, error) {
	if src == nil {
		return Object{}, fs.ErrInvalid
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), contextReader{ctx, src})
	if err != nil {
		return Object{}, err
	}
	if err = ctx.Err(); err != nil {
		return Object{}, err
	}
	return Object{Key: key, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
