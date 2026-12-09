// Package postgres provides the business database pool and use-case transaction boundary.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/connection"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Config struct {
	DSN     string
	MaxOpen int
}

// ConfigFor selects one pool budget per database-using role.
func ConfigFor(role string) (Config, error) {
	return ConfigFrom(role, os.LookupEnv)
}

func ConfigFrom(role string, lookup func(string) (string, bool)) (Config, error) {
	var limit int
	switch role {
	case "migrate":
		limit = 1
	case "api", "pipeline", "worker":
		limit = 8
	default:
		return Config{}, fmt.Errorf("unknown PostgreSQL role %q", role)
	}
	key := "THINGS_POSTGRES_" + strings.ToUpper(role) + "_MAX_OPEN"
	if value, set := lookup(key); set {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("%s must be a positive integer", key)
		}
		limit = n
	}
	value, _ := lookup("THINGS_POSTGRES_DSN")
	path, _ := lookup("THINGS_POSTGRES_DSN_FILE")
	dsn, err := connection.Secret("THINGS_POSTGRES_DSN", value, path)
	if err != nil {
		return Config{}, err
	}
	if _, err := pgx.ParseConfig(dsn); err != nil {
		return Config{}, errors.New("invalid PostgreSQL connection configuration")
	}
	return Config{DSN: dsn, MaxOpen: limit}, nil
}

type DB struct {
	orm  *gorm.DB
	pool *sql.DB
}

func Open(ctx context.Context, config Config) (*DB, error) {
	if config.MaxOpen < 1 || config.DSN == "" {
		return nil, errors.New("PostgreSQL requires a DSN and a positive pool limit")
	}
	pg, err := pgx.ParseConfig(config.DSN)
	if err != nil {
		// Parse errors can include the supplied password.
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	for key := range pg.RuntimeParams {
		if strings.EqualFold(key, "timezone") {
			delete(pg.RuntimeParams, key)
		}
	}
	pg.RuntimeParams["timezone"] = "UTC"
	pool := stdlib.OpenDB(*pg, stdlib.OptionAfterConnect(func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{
			Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
		})
		return nil
	}))
	pool.SetMaxOpenConns(config.MaxOpen)
	pool.SetMaxIdleConns(config.MaxOpen)
	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	orm, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &DB{orm: orm, pool: pool}, nil
}

func (db *DB) SQL() *sql.DB { return db.pool }

func (db *DB) Close() error { return db.pool.Close() }

type transactionKey struct{ db *DB }

// Session is the data adapter's entry point for both GORM and raw SQL.
func (db *DB) Session(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(transactionKey{db}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return db.orm.WithContext(ctx)
}

// WithinTx passes the same transaction to every participating repository via ctx.
func (db *DB) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	key := transactionKey{db}
	if ctx.Value(key) != nil {
		return fn(ctx)
	}
	return db.orm.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, key, tx))
	})
}
