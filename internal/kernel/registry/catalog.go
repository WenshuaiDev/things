package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/WenshuaiDev/things/internal/infra/postgres"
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

// Install registers this binary's declarations together after schema migration.
// Concurrent inserts of identical versions are safe, conflicts roll back the whole registration.
func (a *Assembly) Install(ctx context.Context, db *postgres.DB) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.Session(ctx)
		// Editions can visit their common modules in different orders.
		if err := tx.Exec("LOCK TABLE platform.registry_entries IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		for _, d := range a.modules {
			for _, r := range d.records() {
				if err := r.publish(tx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (r record) publish(tx *gorm.DB) error {
	if err := tx.Exec("INSERT INTO platform.registry_entries (kind,id,owner_module) VALUES (?,?,?) ON CONFLICT DO NOTHING", r.kind, r.id, r.owner).Error; err != nil {
		return err
	}
	body, err := json.Marshal(r.body)
	if err != nil {
		return err
	}
	if err := tx.Exec("INSERT INTO platform.registry_versions (kind,id,version,definition) VALUES (?,?,?,?::jsonb) ON CONFLICT DO NOTHING", r.kind, r.id, r.version, string(body)).Error; err != nil {
		return err
	}
	_, err = r.read(tx, body)
	return err
}

func (r record) read(tx *gorm.DB, expected []byte) ([]byte, error) {
	var body []byte
	var owner string
	var matches bool
	err := tx.Raw(`SELECT e.owner_module, v.definition, v.definition=?::jsonb
 FROM platform.registry_entries e JOIN platform.registry_versions v USING (kind,id)
 WHERE e.kind=? AND e.id=? AND v.version=?`, string(expected), r.kind, r.id, r.version).Row().Scan(&owner, &body, &matches)
	key := r.kind + " " + r.id + "@" + r.version
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("registry %s missing; run platform migrate", key)
	}
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", key, err)
	}
	if owner != r.owner || !matches {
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
				body, err := json.Marshal(r.body)
				if err != nil {
					return err
				}
				stored, err := r.read(tx, body)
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
