package parking

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The backfill fixture for core's Parking.Backfill model
// (examples/parking-postgres/ParkingStore/Backfill.lean): version 2 adds
// length_min, computed from the old length_s, and a worker fills old rows
// chunk by chunk (read, write, advance a marker) while the application
// keeps inserting and extending sessions. Core finds by search, and proves
// for the guarded design, that the new column stays right only with dual
// writes and a version-guarded UPDATE. Here the same steps run as SQL on
// PostgreSQL, so the store facts the proof assumes are tested: an UPDATE's
// WHERE is re-checked against a row a concurrent writer changed, a
// marker survives a crash, and the validation query sees every row.

// Exec is what the fixture needs from a connection.
type Exec interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// BackfillSchema creates the fixture's tables in schema.
func BackfillSchema(ctx context.Context, db Exec, schema string) error {
	for _, s := range []string{
		"CREATE SCHEMA " + schema,
		"CREATE TABLE " + schema + ".sessions (id bigint PRIMARY KEY, length_s bigint NOT NULL, length_min bigint, version bigint NOT NULL DEFAULT 0)",
		"CREATE TABLE " + schema + ".backfill_progress (name text PRIMARY KEY, marker bigint NOT NULL)",
	} {
		if _, err := db.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// An App is the application: Dual says whether its writes fill the new
// column (version 2 writers) or not (version 1 writers).
type App struct {
	Schema string
	Dual   bool
}

func (a App) Insert(ctx context.Context, db Exec, id, lengthS int64) error {
	var err error
	if a.Dual {
		_, err = db.Exec(ctx, "INSERT INTO "+a.Schema+".sessions (id, length_s, length_min) VALUES ($1, $2::bigint, $2::bigint / 60)", id, lengthS)
	} else {
		_, err = db.Exec(ctx, "INSERT INTO "+a.Schema+".sessions (id, length_s) VALUES ($1, $2)", id, lengthS)
	}
	return err
}

// Extend changes a session's length, bumping its version.
func (a App) Extend(ctx context.Context, db Exec, id, lengthS int64) error {
	set := "length_s = $2::bigint, version = version + 1"
	if a.Dual {
		set += ", length_min = $2::bigint / 60"
	}
	_, err := db.Exec(ctx, "UPDATE "+a.Schema+".sessions SET "+set+" WHERE id = $1", id, lengthS)
	return err
}

// A Snapshot is what a chunk's read saw: per id, the old value and version.
type Snapshot struct {
	From, To int64 // ids in [From, To)
	Rows     map[int64][2]int64
}

// A Backfill is the worker. Guarded makes its UPDATE check each row's
// version against the snapshot's.
type Backfill struct {
	Schema  string
	Name    string
	Chunk   int64
	Guarded bool
}

// Marker reads the progress marker (0 when there is none).
func (b Backfill) Marker(ctx context.Context, db Exec) (int64, error) {
	var m int64
	err := db.QueryRow(ctx, "SELECT coalesce((SELECT marker FROM "+b.Schema+".backfill_progress WHERE name = $1), 0)", b.Name).Scan(&m)
	return m, err
}

// Read snapshots the next chunk after the marker: up to Chunk ids.
func (b Backfill) Read(ctx context.Context, db Exec) (Snapshot, error) {
	from, err := b.Marker(ctx, db)
	if err != nil {
		return Snapshot{}, err
	}
	rows, err := db.Query(ctx, "SELECT id, length_s, version FROM "+b.Schema+".sessions WHERE id >= $1 AND id < $2 ORDER BY id", from, from+b.Chunk)
	if err != nil {
		return Snapshot{}, err
	}
	defer rows.Close()
	s := Snapshot{From: from, To: from + b.Chunk, Rows: map[int64][2]int64{}}
	for rows.Next() {
		var id, l, v int64
		if err := rows.Scan(&id, &l, &v); err != nil {
			return Snapshot{}, err
		}
		s.Rows[id] = [2]int64{l, v}
	}
	var next int64
	if err := db.QueryRow(ctx, "SELECT coalesce(max(id) + 1, 0) FROM "+b.Schema+".sessions").Scan(&next); err != nil {
		return Snapshot{}, err
	}
	s.To = max(min(s.To, next), from)
	return s, rows.Err()
}

// Write fills the chunk from the snapshot in one statement. Unguarded, it
// writes the snapshot's value whatever happened since; guarded, only rows
// whose version is still the snapshot's.
func (b Backfill) Write(ctx context.Context, db Exec, s Snapshot) (int64, error) {
	if len(s.Rows) == 0 {
		return 0, nil
	}
	var ids, mins, vers []int64
	for id, r := range s.Rows {
		ids, mins, vers = append(ids, id), append(mins, r[0]/60), append(vers, r[1])
	}
	where := "s.id = u.id"
	if b.Guarded {
		where += " AND s.version = u.version"
	}
	tag, err := db.Exec(ctx, `UPDATE `+b.Schema+`.sessions s SET length_min = u.length_min
		FROM unnest($1::bigint[], $2::bigint[], $3::bigint[]) AS u(id, length_min, version)
		WHERE `+where, ids, mins, vers)
	return tag.RowsAffected(), err
}

// Advance stores the marker past the chunk, in its own transaction.
func (b Backfill) Advance(ctx context.Context, db Exec, s Snapshot) error {
	_, err := db.Exec(ctx, "INSERT INTO "+b.Schema+".backfill_progress (name, marker) VALUES ($1, $2) ON CONFLICT (name) DO UPDATE SET marker = excluded.marker", b.Name, s.To)
	return err
}

// Run works chunks until the marker passes every id.
func (b Backfill) Run(ctx context.Context, db Exec) error {
	for {
		s, err := b.Read(ctx, db)
		if err != nil {
			return err
		}
		if s.To <= s.From {
			return nil
		}
		if _, err := b.Write(ctx, db, s); err != nil {
			return err
		}
		if err := b.Advance(ctx, db, s); err != nil {
			return err
		}
	}
}

// Unvalidated is core's validation condition as a query: the ids whose new
// column isn't length_s / 60. Empty means the column can be made required.
func Unvalidated(ctx context.Context, db Exec, schema string) ([]int64, error) {
	rows, err := db.Query(ctx, "SELECT id FROM "+schema+".sessions WHERE length_min IS DISTINCT FROM length_s / 60 ORDER BY id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// Contract makes the new column required, after the validation query
// finds nothing. It refuses otherwise, naming the rows.
func Contract(ctx context.Context, db Exec, schema string) error {
	bad, err := Unvalidated(ctx, db, schema)
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		var ids []string
		for _, id := range bad {
			ids = append(ids, fmt.Sprint(id))
		}
		return fmt.Errorf("TRD0701 the backfill isn't validated: rows %s don't hold length_s / 60; Lean: Parking.Backfill.Validated; fix: stop version 1 writers, run the backfill again, then validate", strings.Join(ids, ", "))
	}
	_, err = db.Exec(ctx, "ALTER TABLE "+schema+".sessions ALTER COLUMN length_min SET NOT NULL")
	return err
}
