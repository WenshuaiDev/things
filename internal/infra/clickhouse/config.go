// Package clickhouse implements the platform's scalar time series storage.
package clickhouse

import (
	"context"
	"errors"
	"os"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/WenshuaiDev/things/internal/infra/connection"
)

// Options accepts one dedicated database on a standalone server or two peer addresses
// for one replicated shard. Migration opens each peer explicitly.
func Options() (*ch.Options, error) {
	dsn, err := connection.Secret("THINGS_CLICKHOUSE_DSN", os.Getenv("THINGS_CLICKHOUSE_DSN"), os.Getenv("THINGS_CLICKHOUSE_DSN_FILE"))
	if err != nil {
		return nil, err
	}
	return ParseOptions(dsn)
}

func ParseOptions(dsn string) (*ch.Options, error) {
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
