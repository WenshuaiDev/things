// Package clickhouse implements the platform's scalar time series storage.
package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Options accepts one dedicated database on a standalone server or two peer addresses
// for one replicated shard. Migration opens each peer explicitly.
func Options() (*ch.Options, error) {
	dsn := os.Getenv("THINGS_CLICKHOUSE_DSN")
	if file := os.Getenv("THINGS_CLICKHOUSE_DSN_FILE"); file != "" {
		if dsn != "" {
			return nil, errors.New("configure only one ClickHouse DSN source")
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read ClickHouse connection file: %w", err)
		}
		dsn = strings.TrimSpace(string(raw))
	}
	if dsn == "" {
		return nil, errors.New("set THINGS_CLICKHOUSE_DSN_FILE or THINGS_CLICKHOUSE_DSN")
	}
	opts, err := ch.ParseDSN(dsn)
	if err != nil {
		return nil, errors.New("invalid ClickHouse connection configuration")
	}
	return opts, validateOptions(opts)
}

func validateOptions(opts *ch.Options) error {
	if opts == nil || opts.Protocol != ch.Native || opts.Auth.Database == "" || len(opts.Addr) < 1 || len(opts.Addr) > 2 {
		return errors.New("ClickHouse requires a native DSN with a database and one or two addresses")
	}
	if len(opts.Addr) == 2 && opts.Addr[0] == opts.Addr[1] {
		return errors.New("duplicate ClickHouse replica address")
	}
	return nil
}

type Store struct{ conn driver.Conn }

func Open(ctx context.Context, opts *ch.Options) (*Store, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	conn, err := ch.Open(opts)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return &Store{conn}, nil
}

func (s *Store) Close() error { return s.conn.Close() }
