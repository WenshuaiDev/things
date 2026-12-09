package migrate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
)

// A stable, database-local advisory key shared by every version of the installer.
const lockKey int64 = 0x5468696e67734d47

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type entry struct {
	version              int64
	name, digest, schema string
	schemaExists         bool
}

func history(ctx context.Context, db reader) (map[string][]entry, error) {
	all := make(map[string][]entry)
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('platform.migration_history') IS NOT NULL").Scan(&exists); err != nil || !exists {
		return all, err
	}
	rows, err := db.QueryContext(ctx, `SELECT h.module_id, h.version, h.script_name, h.sha256,
		h.schema_name, n.oid IS NOT NULL FROM platform.migration_history h
		LEFT JOIN pg_catalog.pg_namespace n ON n.nspname::text = h.schema_name ORDER BY h.module_id, h.version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var module string
		var e entry
		if err := rows.Scan(&module, &e.version, &e.name, &e.digest, &e.schema, &e.schemaExists); err != nil {
			return nil, err
		}
		all[module] = append(all[module], e)
	}
	return all, rows.Err()
}

type pending struct {
	scripts     []script
	differences []string
}

// Each module's history must be an exact prefix of the embedded list, including names and digests.
func (p *Plan) inspect(ctx context.Context, db reader) (pending, error) {
	all, err := history(ctx, db)
	if err != nil {
		return pending{}, err
	}
	var work pending
	for _, m := range p.modules {
		applied := all[m.id]
		var current int64
		if len(applied) > 0 {
			current = applied[len(applied)-1].version
		}
		target := m.scripts[len(m.scripts)-1].version
		for i, e := range applied {
			if i >= len(m.scripts) || m.scripts[i].version != e.version {
				return pending{}, fmt.Errorf("module %s current=%d expected=%d: unexpected applied version %d (%s), history is not a prefix of the assembly", m.id, current, target, e.version, e.name)
			}
			s := m.scripts[i]
			if !e.schemaExists || e.schema != s.schema {
				return pending{}, fmt.Errorf("module %s current=%d expected=%d: recorded schema %q present=%t, expected schema %q", m.id, current, target, e.schema, e.schemaExists, s.schema)
			}
			if e.name != s.name || e.digest != s.digest {
				return pending{}, fmt.Errorf("module %s current=%d expected=%d: version %d script mismatch: database %s sha256=%s, embedded %s sha256=%s", m.id, current, target, s.version, e.name, e.digest, s.name, s.digest)
			}
		}
		for _, s := range m.scripts[len(applied):] {
			work.scripts = append(work.scripts, s)
			work.differences = append(work.differences, fmt.Sprintf("module %s current=%d expected=%d: missing %s", m.id, current, target, s.name))
		}
	}
	return work, nil
}

// Check uses one read-only snapshot. An empty database is reported without creating any objects.
func (p *Plan) Check(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	work, err := p.inspect(ctx, tx)
	if err != nil {
		return err
	}
	if len(work.differences) > 0 {
		return errors.New(strings.Join(work.differences, "\n"))
	}
	return tx.Commit()
}

// Apply returns the number of scripts committed by this invocation, including on partial failure.
func (p *Plan) Apply(ctx context.Context, db *sql.DB) (int, error) {
	var count int
	err := WithLock(ctx, db, func(conn *sql.Conn) error {
		var err error
		count, err = p.ApplyLocked(ctx, conn)
		return err
	})
	return count, err
}

// WithLock serializes the full install, including registry checks and publication.
func WithLock(ctx context.Context, db *sql.DB, install func(*sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	// Retire this maintenance session on every exit. A physical disconnect releases its
	// session lock even when cancellation made the result of the lock request uncertain.
	defer func() {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return fmt.Errorf("acquire PostgreSQL migration lock: %w", err)
	}
	return install(conn)
}

// ApplyLocked applies pending scripts on the session supplied by WithLock.
func (p *Plan) ApplyLocked(ctx context.Context, conn *sql.Conn) (int, error) {
	work, err := p.inspect(ctx, conn)
	if err != nil {
		return 0, err
	}
	for i, s := range work.scripts {
		if err := execute(ctx, conn, s); err != nil {
			return i, fmt.Errorf("module %s script %s: %w", s.module, s.name, err)
		}
	}
	return len(work.scripts), nil
}

func execute(ctx context.Context, conn *sql.Conn, s script) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// PostgreSQL parses the whole file inside an atomic PL/pgSQL invocation. Even an
	// accidental COMMIT in module SQL cannot separate its DDL from the history row.
	if _, err := tx.ExecContext(ctx, "SELECT pg_catalog.set_config('things.migration_sql', $1, true)", s.sql); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DO $$ BEGIN EXECUTE pg_catalog.current_setting('things.migration_sql'); END $$"); err != nil {
		return err
	}
	var recorded int
	err = tx.QueryRowContext(ctx, `INSERT INTO platform.migration_history
		(module_id, schema_name, version, script_name, sha256)
		SELECT $1, $2, $3, $4, $5 WHERE EXISTS (SELECT FROM pg_catalog.pg_namespace WHERE nspname::text = $2)
		RETURNING 1`, s.module, s.schema, s.version, s.name, s.digest).Scan(&recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("expected schema %q was not created", s.schema)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
