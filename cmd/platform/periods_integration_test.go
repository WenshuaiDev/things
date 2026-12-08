//go:build postgres_integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/WenshuaiDev/things/internal/infra/postgres"
)

const insertPeriod = `INSERT INTO fixture_periods.assignments(object_id,attrs,observed_at,valid_during)
	VALUES (?::uuid, ?::jsonb, ?, tstzrange(?, ?, '[)'))`

func checkBusinessTypes(t *testing.T, db *postgres.DB, dsn string) {
	t.Helper()
	ctx := t.Context()
	local := time.FixedZone("UTC+8", 8*60*60)
	start := time.Date(2026, 12, 8, 12, 0, 0, 123456000, local)
	end := start.Add(time.Hour)
	var object string
	if err := db.Session(ctx).Raw("SELECT uuidv7()::text").Row().Scan(&object); err != nil {
		t.Fatal(err)
	}
	var id pgtype.UUID
	payload := json.RawMessage(`{"type":"test","value":23}`)
	if err := db.Session(ctx).Raw(insertPeriod+" RETURNING id", object, payload, start, start, end).Row().Scan(&id); err != nil {
		t.Fatal(err)
	}
	if !id.Valid || id.Bytes[6]>>4 != 7 {
		t.Fatalf("not a UUIDv7: %v", id)
	}
	var readID pgtype.UUID
	var raw json.RawMessage
	var observed, lower, upper time.Time
	var left, right bool
	var zone string
	err := db.Session(ctx).Raw(`SELECT id,attrs,observed_at,lower(valid_during),upper(valid_during),
		lower_inc(valid_during),upper_inc(valid_during),current_setting('TimeZone')
		FROM fixture_periods.assignments WHERE id=?`, id).Row().Scan(&readID, &raw, &observed, &lower, &upper, &left, &right, &zone)
	if err != nil {
		t.Fatal(err)
	}
	var attrs struct {
		Type  string
		Value int
	}
	if err := json.Unmarshal(raw, &attrs); err != nil {
		t.Fatal(err)
	}
	if readID != id || attrs.Type != "test" || attrs.Value != 23 || zone != "UTC" || observed.Location() != time.UTC || lower.Location() != time.UTC || upper.Location() != time.UTC || !observed.Equal(start) || !lower.Equal(start) || !upper.Equal(end) || !left || right {
		t.Fatalf("unexpected database values: %v %s %s %s %s [%t,%t] %s", readID, raw, observed, lower, upper, left, right, zone)
	}
	t.Logf("UUIDv7 %s, JSONB %s, UTC interval [%s, %s)", id.String(), raw, lower.Format(time.RFC3339Nano), upper.Format(time.RFC3339Nano))

	// Keep the first write uncommitted while a second database session attempts its insert.
	for _, overlap := range []bool{false, true} {
		t.Run(map[bool]string{false: "adjacent", true: "overlap"}[overlap], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			other := openTestDB(t, dsn)
			var key string
			if err := db.Session(ctx).Raw("SELECT uuidv7()::text").Row().Scan(&key); err != nil {
				t.Fatal(err)
			}
			secondStart := end
			if overlap {
				secondStart = end.Add(-time.Minute)
			}
			result := make(chan error, 1)
			err := db.WithinTx(ctx, func(first context.Context) error {
				if err := db.Session(first).Exec(insertPeriod, key, payload, start, start, end).Error; err != nil {
					return err
				}
				var pid int
				if err := db.Session(first).Raw("SELECT pg_backend_pid()").Row().Scan(&pid); err != nil {
					return err
				}
				go func() {
					result <- other.WithinTx(ctx, func(second context.Context) error {
						if err := other.Session(second).Exec("SET LOCAL application_name='period-writer'").Error; err != nil {
							return err
						}
						return other.Session(second).Exec(insertPeriod, key, payload, start, secondStart, nil).Error
					})
				}()
				if overlap {
					blockedBy(t, db.SQL(), "period-writer", pid)
					return nil
				}
				return <-result
			})
			if err != nil {
				t.Fatal(err)
			}
			want := 2
			if overlap {
				err := <-result
				var constraint *pgconn.PgError
				if !errors.As(err, &constraint) || constraint.Code != "23P01" {
					t.Fatalf("want PostgreSQL exclusion violation, got %v", err)
				}
				want = 1
			}
			if n := number(t, db.SQL(), "SELECT count(*) FROM fixture_periods.assignments WHERE object_id=$1", key); n != want {
				t.Fatalf("committed periods=%d, want %d", n, want)
			}
			if !overlap {
				var boundary time.Time
				var openEnded bool
				err := db.Session(ctx).Raw(`SELECT lower(valid_during),upper_inf(valid_during)
					FROM fixture_periods.assignments WHERE object_id=? AND valid_during @> ?::timestamptz`, key, end).Row().Scan(&boundary, &openEnded)
				if err != nil || !boundary.Equal(end) || !openEnded {
					t.Fatalf("boundary %s, open=%t: %v", boundary, openEnded, err)
				}
			}
		})
	}
	// A raw bulk write uses the same transaction entry and repository session.
	err = db.WithinTx(ctx, func(tx context.Context) error {
		result := db.Session(tx).Exec("INSERT INTO fixture_catalog.entries(code) VALUES (?), (?)", "batch-a", "batch-b")
		if result.Error == nil && result.RowsAffected != 2 {
			return fmt.Errorf("bulk insert wrote %d rows", result.RowsAffected)
		}
		return result.Error
	})
	if err != nil {
		t.Fatal(err)
	}
}
