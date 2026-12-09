package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/WenshuaiDev/things/internal/infra/postgres"
	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
	"gorm.io/gorm"
)

// A stable (kind, id) has one owner. Versions are append-only. The executable
// selects its compiled versions, so overlapping processes never replace each
// other's selection or resurrect an old module left in a database.
type record struct {
	kind, id, version, owner string
	body                     any
}

func (d definition) records() []record {
	rows := []record{{"module", d.ID, d.Version, d.ID, d}}
	for _, c := range d.Contributions {
		rows = append(rows, record{"contribution", c.ID, c.Version, d.ID, c})
	}
	return rows
}

// Migrate checks the existing catalog before committing any new SQL. Competing
// installers cannot change either history between this check and publication.
func (a *Assembly) Migrate(ctx context.Context, db *postgres.DB) (int, error) {
	var count int
	err := migrate.WithLock(ctx, db.SQL(), func(conn *sql.Conn) error {
		var entries, versions bool
		err := conn.QueryRowContext(ctx, `SELECT to_regclass('platform.registry_entries') IS NOT NULL,
			to_regclass('platform.registry_versions') IS NOT NULL`).Scan(&entries, &versions)
		if err != nil {
			return err
		}
		if entries != versions {
			return errors.New("incomplete registry catalog")
		}
		if entries {
			if err := a.preflight(ctx, conn); err != nil {
				return err
			}
		}
		count, err = a.plan.ApplyLocked(ctx, conn)
		if err != nil {
			return err
		}
		return a.publish(ctx, conn)
	})
	return count, err
}

// Install publishes declarations to an already migrated database.
func (a *Assembly) Install(ctx context.Context, db *postgres.DB) error {
	return migrate.WithLock(ctx, db.SQL(), func(conn *sql.Conn) error {
		if err := a.preflight(ctx, conn); err != nil {
			return err
		}
		return a.publish(ctx, conn)
	})
}

type catalogReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (a *Assembly) preflight(ctx context.Context, db catalogReader) error {
	for _, d := range a.modules {
		for _, r := range d.records() {
			if _, err := r.lookup(ctx, db, false); err != nil {
				return err
			}
		}
		for _, sub := range d.Subscriptions {
			// The subscription ID names a durable queue. Retiring a module or
			// unbinding its old key does not discard deliveries already queued.
			var owner, event string
			err := db.QueryRowContext(ctx, `SELECT v.id, s->>'event'
				FROM platform.registry_versions v, jsonb_array_elements(v.definition->'subscriptions') s
				WHERE v.kind='module' AND s->>'id'=$1 AND (v.id<>$2 OR s->>'event'<>$3)
				ORDER BY v.id, v.version LIMIT 1`, sub.ID, d.ID, sub.Event).Scan(&owner, &event)
			if err == nil {
				return fmt.Errorf("subscription %s belongs to module %s and event %s; use a new subscription ID for %s/%s", sub.ID, owner, event, d.ID, sub.Event)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	return nil
}

func (a *Assembly) publish(ctx context.Context, conn *sql.Conn) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range a.modules {
		for _, r := range d.records() {
			body, err := json.Marshal(r.body)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO platform.registry_entries (kind,id,owner_module) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", r.kind, r.id, r.owner); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO platform.registry_versions (kind,id,version,definition) VALUES ($1,$2,$3,$4::jsonb) ON CONFLICT DO NOTHING", r.kind, r.id, r.version, string(body)); err != nil {
				return err
			}
			if _, err := r.lookup(ctx, tx, true); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (r record) lookup(ctx context.Context, db catalogReader, required bool) ([]byte, error) {
	expected, err := json.Marshal(r.body)
	if err != nil {
		return nil, err
	}
	var body []byte
	var owner string
	var matches sql.NullBool
	err = db.QueryRowContext(ctx, `SELECT e.owner_module, v.definition, v.definition=$4::jsonb
 FROM platform.registry_entries e LEFT JOIN platform.registry_versions v ON (v.kind,v.id)=(e.kind,e.id) AND v.version=$3
 WHERE e.kind=$1 AND e.id=$2`, r.kind, r.id, r.version, string(expected)).Scan(&owner, &body, &matches)
	key := r.kind + " " + r.id + "@" + r.version
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner == r.owner && !matches.Valid) {
		if !required {
			return nil, nil
		}
		return nil, fmt.Errorf("registry %s missing; run platform migrate", key)
	}
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", key, err)
	}
	if owner != r.owner || !matches.Bool {
		return nil, fmt.Errorf("registry %s: immutable registration conflict (stored owner %s, expected %s)", key, owner, r.owner)
	}
	return body, nil
}

// Open rebuilds an index from a single read-only PostgreSQL snapshot and the
// implementations in this executable. No declarations or state are written here.
func (a *Assembly) Open(ctx context.Context, db *postgres.DB, c Conditions) (*Registry, error) {
	var installed []definition
	err := db.Session(ctx).Transaction(func(tx *gorm.DB) error {
		for _, d := range a.modules {
			for _, r := range d.records() {
				stored, err := r.lookup(ctx, tx.Statement.ConnPool, true)
				if err != nil {
					return err
				}
				if r.kind == "module" {
					var def definition
					if err := json.Unmarshal(stored, &def); err != nil {
						return err
					}
					installed = append(installed, def)
				}
			}
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	return a.index(installed, c), nil
}
