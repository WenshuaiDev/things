package clickhouse

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"text/template"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

//go:embed migrations/0000_migration_history.sql
var historyDDL string

//go:embed migrations/0001_scalar_samples.sql
var scalarDDL string

// Each forward migration owns its replayable DDL and the expected table definition
// after that step. New versions are appended in order.
type migration struct {
	file, table     string
	ddl, definition string
}

var schema = [...]migration{
	{"0001_scalar_samples.sql", "scalar_samples", scalarDDL, scalarDDL},
}

const SchemaVersion = len(schema)

func (m migration) digest() string { return fmt.Sprintf("%x", sha256.Sum256([]byte(m.ddl))) }

type topology struct {
	Replicated   bool
	DatabasePath string
}

func (t topology) render(source string) (string, error) {
	tmpl, err := template.New("migration").Option("missingkey=error").Parse(source)
	if err != nil {
		return "", err
	}
	var sqlText strings.Builder
	err = tmpl.Execute(&sqlText, t)
	return sqlText.String(), err
}

// Migrate checks the local history and physical structure on each peer. An interrupted
// install can replay the DDL and record its receipt without replacing a data table.
func Migrate(ctx context.Context, opts *ch.Options, check bool) (int, error) {
	if err := validateOptions(opts); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// These clients serve only this check or migration. The native client's
	// initial greeting uses a socket deadline and does not observe cancellation.
	dial := opts.DialContext
	if dial == nil {
		dialer := &net.Dialer{Timeout: opts.DialTimeout}
		dial = func(call context.Context, addr string) (net.Conn, error) {
			if opts.TLS != nil {
				return (&tls.Dialer{NetDialer: dialer, Config: opts.TLS}).DialContext(call, "tcp", addr)
			}
			return dialer.DialContext(call, "tcp", addr)
		}
	}
	var nodes []driver.Conn
	for _, addr := range opts.Addr {
		options := *opts
		options.DialContext = func(call context.Context, addr string) (net.Conn, error) {
			conn, err := dial(call, addr)
			if err == nil {
				context.AfterFunc(ctx, func() { _ = conn.Close() })
			}
			return conn, err
		}
		options.Addr = []string{addr}
		store, err := Open(ctx, &options)
		if err != nil {
			return 0, fmt.Errorf("ClickHouse %s: %w", addr, err)
		}
		defer store.Close()
		nodes = append(nodes, store.conn)
	}
	layout := topology{Replicated: len(nodes) == 2, DatabasePath: url.PathEscape(opts.Auth.Database)}
	count := 0
	for i, conn := range nodes {
		applied, err := migrateNode(ctx, conn, opts.Auth.Database, layout, check)
		count += applied
		if err != nil {
			return count, fmt.Errorf("ClickHouse %s: %w", opts.Addr[i], err)
		}
	}
	if layout.Replicated {
		return count, checkReplicaSet(ctx, nodes)
	}
	return count, nil
}

func checkReplicaSet(ctx context.Context, nodes []driver.Conn) error {
	type replica struct {
		name, path string
		members    []string
	}
	peers := make([]replica, len(nodes))
	for i, conn := range nodes {
		p := &peers[i]
		err := conn.QueryRow(ctx, `SELECT replica_name,zookeeper_path,arraySort(mapKeys(replica_is_active))
			FROM system.replicas WHERE database=currentDatabase() AND table='scalar_samples'`).Scan(&p.name, &p.path, &p.members)
		if err != nil {
			return err
		}
	}
	names := []string{peers[0].name, peers[1].name}
	slices.Sort(names)
	if names[0] == names[1] || peers[0].path != peers[1].path || !slices.Equal(peers[0].members, names) || !slices.Equal(peers[1].members, names) {
		return fmt.Errorf("expected two distinct peers of one replicated shard, got %v", peers)
	}
	return nil
}

func migrateNode(ctx context.Context, conn driver.Conn, db string, layout topology, check bool) (int, error) {
	var exists uint64
	err := conn.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database=currentDatabase() AND name='timeseries_migrations'").Scan(&exists)
	if err != nil {
		return 0, err
	}
	if exists == 0 && check {
		return 0, missing(0)
	}
	if exists == 0 {
		if err := conn.Exec(ctx, historyDDL); err != nil {
			return 0, err
		}
	}
	if err := checkDefinition(ctx, conn, db, "timeseries_migrations", historyDDL); err != nil {
		return 0, err
	}
	current, err := readHistory(ctx, conn)
	if err != nil {
		return 0, err
	}
	if check && current < SchemaVersion {
		return 0, missing(current)
	}
	applied := 0
	for i := current; i < SchemaVersion; i++ {
		step := schema[i]
		if err := applyStep(ctx, conn, db, layout, i+1, step); err != nil {
			return applied, fmt.Errorf("%s: %w", step.file, err)
		}
		applied++
	}
	// Check the most recent definition for each table, including tables whose
	// migrations were already recorded by another run.
	checked := make(map[string]bool)
	for _, step := range slices.Backward(schema[:]) {
		if checked[step.table] {
			continue
		}
		definition, err := layout.render(step.definition)
		if err != nil {
			return applied, err
		}
		if err := checkDefinition(ctx, conn, db, step.table, definition); err != nil {
			return applied, fmt.Errorf("%s: %w", step.file, err)
		}
		checked[step.table] = true
	}
	if applied > 0 {
		version, err := readHistory(ctx, conn)
		if err != nil {
			return applied, err
		}
		if version != SchemaVersion {
			return applied, missing(version)
		}
	}
	return applied, nil
}

func missing(current int) error {
	return fmt.Errorf("timeseries current=%d expected=%d: missing %s", current, SchemaVersion, schema[current].file)
}

func applyStep(ctx context.Context, conn driver.Conn, db string, layout topology, version int, m migration) error {
	ddl, err := layout.render(m.ddl)
	if err != nil {
		return err
	}
	if err := conn.Exec(ctx, ddl); err != nil {
		return err
	}
	definition, err := layout.render(m.definition)
	if err != nil {
		return err
	}
	if err := checkDefinition(ctx, conn, db, m.table, definition); err != nil {
		return err
	}
	// Include the digest in the token so incompatible concurrent installs remain detectable.
	digest := m.digest()
	write := ch.Context(ctx, ch.WithSettings(ch.Settings{"async_insert": 0, "insert_deduplication_token": fmt.Sprintf("%d/%s", version, digest), "deduplicate_insert": "enable"}))
	return conn.Exec(write, "INSERT INTO timeseries_migrations (version, script, sha256) VALUES (?, ?, ?)", version, m.file, digest)
}

func checkDefinition(ctx context.Context, conn driver.Conn, db, table, ddl string) error {
	// Canonicalize both complete definitions on the same server. This also detects
	// incorrect pre-existing tables during recovery from an interrupted CREATE.
	escaped := strings.NewReplacer("\\", "\\\\", "`", "\\`").Replace(db)
	expected := strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS "+table, "CREATE TABLE `"+escaped+"`."+table, 1)
	var matches bool
	err := conn.QueryRow(ctx, `SELECT formatQuerySingleLine(create_table_query)=formatQuerySingleLine(?)
		FROM system.tables WHERE database=currentDatabase() AND name=?`, expected, table).Scan(&matches)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !matches {
		return fmt.Errorf("%s structure differs from the embedded migration", table)
	}
	return nil
}

func readHistory(ctx context.Context, conn driver.Conn) (int, error) {
	rows, err := conn.Query(ctx, "SELECT DISTINCT version, script, sha256 FROM timeseries_migrations ORDER BY version, script, sha256")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	current := 0
	for rows.Next() {
		var version uint64
		var name, hash string
		if err := rows.Scan(&version, &name, &hash); err != nil {
			return 0, err
		}
		if current >= SchemaVersion || version != uint64(current+1) || name != schema[current].file || hash != schema[current].digest() {
			return 0, fmt.Errorf("unexpected migration history: version=%d script=%s sha256=%s, expected the embedded timeseries migration sequence through %d", version, name, hash, SchemaVersion)
		}
		current++
	}
	return current, rows.Err()
}
