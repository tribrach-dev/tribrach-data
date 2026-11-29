package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// riskSchema makes a schema with a small table, committed so other
// connections see it, and drops it when the test ends.
func riskSchema(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	ctx := context.Background()
	schema := fmt.Sprintf("tribrach_risk_%d", time.Now().UnixNano())
	setup := []string{
		"CREATE SCHEMA " + schema,
		"CREATE TABLE " + schema + ".zones (id text PRIMARY KEY)",
		"CREATE TABLE " + schema + ".sessions (id text PRIMARY KEY, zone text, plate varchar(10), charged int, notes text)",
		"CREATE TABLE " + schema + ".queue (session text)",
		"INSERT INTO " + schema + ".zones VALUES ('a1'), ('b2')",
		"INSERT INTO " + schema + ".sessions VALUES ('s1', 'a1', 'AB12', 500, null), ('s2', 'b2', 'AB12', 300, 'x')",
		"INSERT INTO " + schema + ".queue VALUES ('s1')",
	}
	for _, s := range setup {
		if _, err := conn.Exec(ctx, s); err != nil {
			t.Fatal(s, err)
		}
	}
	t.Cleanup(func() { conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	return schema
}

func serverMajor(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	var n string
	if err := conn.QueryRow(context.Background(), "SHOW server_version_num").Scan(&n); err != nil {
		t.Fatal(err)
	}
	v, _ := strconv.Atoi(n)
	return v / 10000
}

var lockNames = map[string]string{
	"AccessShareLock": AccessShare, "RowShareLock": RowShare, "RowExclusiveLock": RowExclusive,
	"ShareUpdateExclusiveLock": ShareUpdateExclusive, "ShareLock": Share,
	"ShareRowExclusiveLock": ShareRowExclusive, "ExclusiveLock": Exclusive, "AccessExclusiveLock": AccessExclusive,
}

// catalogCases are statements on riskSchema's tables, run in a
// transaction. The table names are unqualified; search_path points at
// the schema.
var catalogCases = []string{
	`ALTER TABLE sessions ADD COLUMN ev_charging boolean`,
	`ALTER TABLE sessions ADD COLUMN level int DEFAULT 3`,
	`ALTER TABLE sessions ADD COLUMN token float DEFAULT random()`,
	`ALTER TABLE sessions ADD COLUMN n bigint GENERATED ALWAYS AS IDENTITY`,
	`ALTER TABLE sessions DROP COLUMN notes`,
	`ALTER TABLE sessions ALTER COLUMN charged TYPE bigint`,
	`ALTER TABLE sessions ALTER COLUMN plate TYPE varchar(20)`,
	`ALTER TABLE sessions ALTER COLUMN zone SET NOT NULL`,
	`ALTER TABLE sessions ALTER COLUMN zone DROP NOT NULL`,
	`ALTER TABLE sessions ALTER COLUMN charged SET DEFAULT 0`,
	`ALTER TABLE sessions ADD CONSTRAINT charged_pos CHECK (charged > 0)`,
	`ALTER TABLE sessions ADD CONSTRAINT charged_pos CHECK (charged > 0) NOT VALID`,
	`ALTER TABLE sessions ADD CONSTRAINT zone_fk FOREIGN KEY (zone) REFERENCES zones (id)`,
	`ALTER TABLE sessions ADD CONSTRAINT zone_fk FOREIGN KEY (zone) REFERENCES zones (id) NOT VALID`,
	`ALTER TABLE sessions ADD CONSTRAINT plate_id UNIQUE (id, plate)`,
	`ALTER TABLE sessions DROP CONSTRAINT sessions_pkey`,
	`ALTER TABLE sessions RENAME CONSTRAINT sessions_pkey TO sessions_key`,
	`CREATE INDEX sessions_zone ON sessions (zone)`,
	`CREATE TABLE receipts (id text PRIMARY KEY, session text REFERENCES sessions (id))`,
	`DROP TABLE queue`,
}

// TestLocksMatchCatalog runs each statement in a transaction and reads the
// table locks it holds from pg_locks: the strongest on each table must be
// the catalog's.
func TestLocksMatchCatalog(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	schema := riskSchema(t, conn)
	major := serverMajor(t, conn)
	for _, sql := range catalogCases {
		t.Run(sql, func(t *testing.T) {
			f := Classify(sql, major)
			if !f.Known() {
				t.Fatalf("not classified: %s", f.Unknown)
			}
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+schema); err != nil {
				t.Fatal(err)
			}
			// Names by oid, read before the statement: a dropped table is
			// gone from pg_class afterwards, but its lock is still held.
			names := map[uint32]string{}
			nrows, err := tx.Query(ctx, `SELECT c.oid, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = $1 AND c.relkind IN ('r', 'p')`, schema)
			if err != nil {
				t.Fatal(err)
			}
			for nrows.Next() {
				var oid uint32
				var rel string
				if err := nrows.Scan(&oid, &rel); err != nil {
					t.Fatal(err)
				}
				names[oid] = rel
			}
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
			rows, err := tx.Query(ctx, `SELECT l.relation, l.mode, coalesce(c.relname, '') FROM pg_locks l
				LEFT JOIN pg_class c ON c.oid = l.relation AND c.relkind IN ('r', 'p')
				LEFT JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE l.pid = pg_backend_pid() AND l.locktype = 'relation' AND (n.nspname = $1 OR c.oid IS NULL)`, schema)
			if err != nil {
				t.Fatal(err)
			}
			held := map[string]string{}
			for rows.Next() {
				var oid uint32
				var mode, rel string
				if err := rows.Scan(&oid, &mode, &rel); err != nil {
					t.Fatal(err)
				}
				if old, ok := names[oid]; ok {
					rel = old
				}
				if rel == "" {
					continue // an index, a sequence or a catalog
				}
				m := lockNames[mode]
				if slices.Index(lockOrder, m) > slices.Index(lockOrder, held[rel]) {
					held[rel] = m
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			for _, l := range f.Locks {
				if held[l.Table] != l.Mode {
					t.Errorf("%s: catalog says %s, PostgreSQL %d holds %q", l.Table, l.Mode, major, held[l.Table])
				}
			}
			for rel, mode := range held {
				if !slices.ContainsFunc(f.Locks, func(l Lock) bool { return l.Table == rel }) && blocksWrites(mode) {
					t.Errorf("%s: PostgreSQL holds %s, which the catalog doesn't list", rel, mode)
				}
			}
		})
	}
}

// TestRewritesMatchCatalog: a statement rewrites the table exactly when
// its file node changes. For a type change the catalog says "unless binary
// coercible"; the two cases show both sides.
func TestRewritesMatchCatalog(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	schema := riskSchema(t, conn)
	major := serverMajor(t, conn)
	coercible := map[string]bool{`ALTER TABLE sessions ALTER COLUMN plate TYPE varchar(20)`: true}
	for _, sql := range catalogCases {
		if !strings.HasPrefix(sql, "ALTER TABLE sessions") {
			continue
		}
		t.Run(sql, func(t *testing.T) {
			f := Classify(sql, major)
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+schema); err != nil {
				t.Fatal(err)
			}
			var before, after uint32
			if err := tx.QueryRow(ctx, "SELECT pg_relation_filenode('sessions')").Scan(&before); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
			if err := tx.QueryRow(ctx, "SELECT pg_relation_filenode('sessions')").Scan(&after); err != nil {
				t.Fatal(err)
			}
			rewrote := before != after
			want := f.Work == Rewrite || (f.Work == RewriteUnlessCoercible && !coercible[sql])
			if rewrote != want {
				t.Errorf("catalog work %q, PostgreSQL %d rewrote: %v", f.Work, major, rewrote)
			}
		})
	}
}

// TestConcurrentlyOutsideTransaction: the catalog says CREATE INDEX
// CONCURRENTLY can't run in a transaction block, and PostgreSQL agrees.
func TestConcurrentlyOutsideTransaction(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	schema := riskSchema(t, conn)
	sql := "CREATE INDEX CONCURRENTLY sessions_plate ON " + schema + ".sessions (plate)"
	if f := Classify(sql, serverMajor(t, conn)); f.InTransaction {
		t.Fatal("catalog allows it in a transaction")
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, sql)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "25001" {
		t.Fatalf("got %v, want active_sql_transaction (25001)", err)
	}
}

// TestInterruptedConcurrentIndex: a concurrent unique index build that
// fails part way (two rows share the key) leaves an INVALID index;
// InvalidIndexes reports it with the fix, and the fix clears it.
func TestInterruptedConcurrentIndex(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	schema := riskSchema(t, conn)
	_, err := conn.Exec(ctx, "CREATE UNIQUE INDEX CONCURRENTLY sessions_plate ON "+schema+".sessions (plate)")
	if err == nil {
		t.Fatal("the build should fail on duplicate plates")
	}
	got, err := InvalidIndexes(ctx, conn, schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Index != "sessions_plate" || got[0].Table != "sessions" {
		t.Fatalf("invalid indexes %v, want sessions_plate on sessions", got)
	}
	if msg := got[0].String(); !strings.Contains(msg, "DROP INDEX CONCURRENTLY") {
		t.Errorf("diagnostic doesn't give the fix: %s", msg)
	}
	if _, err := conn.Exec(ctx, "DROP INDEX CONCURRENTLY "+schema+".sessions_plate"); err != nil {
		t.Fatal(err)
	}
	if got, _ := InvalidIndexes(ctx, conn, schema); len(got) != 0 {
		t.Errorf("still invalid after the fix: %v", got)
	}
}

// TestLockQueue: a short, metadata-only ALTER TABLE still blocks the
// application when it has to wait. A long transaction holds ACCESS SHARE;
// the ALTER queues for ACCESS EXCLUSIVE; a plain SELECT then queues behind
// the ALTER and times out. With lock_timeout the ALTER gives up instead,
// and the SELECT runs.
func TestLockQueue(t *testing.T) {
	ctx := context.Background()
	reader, ddl, app := connect(t), connect(t), connect(t)
	schema := riskSchema(t, reader)
	alter := "ALTER TABLE " + schema + ".sessions ADD COLUMN ev_charging boolean"
	if f := Classify(alter, serverMajor(t, reader)); f.Work != None || f.Strongest() != AccessExclusive {
		t.Fatalf("catalog: %s %s, want a metadata-only change under ACCESS EXCLUSIVE", f.Work, f.Strongest())
	}
	long, err := reader.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer long.Rollback(ctx)
	if _, err := long.Exec(ctx, "SELECT count(*) FROM "+schema+".sessions"); err != nil {
		t.Fatal(err)
	}

	// Without lock_timeout: the ALTER waits, and the application's read
	// waits behind it.
	done := make(chan error, 1)
	go func() {
		_, err := ddl.Exec(ctx, "SET lock_timeout = '3s'; "+alter)
		done <- err
	}()
	waitForLockWait(t, app, ddl)
	if _, err := app.Exec(ctx, "SET statement_timeout = '300ms'"); err != nil {
		t.Fatal(err)
	}
	_, err = app.Exec(ctx, "SELECT count(*) FROM "+schema+".sessions")
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "57014" {
		t.Errorf("the application's read: got %v, want it to wait behind the ALTER and time out (57014)", err)
	}
	<-done // the ALTER gives up after 3s

	// With a short lock_timeout the ALTER fails fast and nothing queues.
	_, err = ddl.Exec(ctx, "SET lock_timeout = '100ms'; "+alter)
	if !errors.As(err, &pg) || pg.Code != "55P03" {
		t.Errorf("the ALTER with lock_timeout: got %v, want lock_not_available (55P03)", err)
	}
	if _, err := app.Exec(ctx, "SELECT count(*) FROM "+schema+".sessions"); err != nil {
		t.Errorf("the application's read after the ALTER gave up: %v", err)
	}
}

// waitForLockWait waits until conn's backend is waiting for a lock.
func waitForLockWait(t *testing.T, watcher, waiting *pgx.Conn) {
	t.Helper()
	pid := waiting.PgConn().PID()
	for i := 0; i < 100; i++ {
		var n int
		err := watcher.QueryRow(context.Background(),
			"SELECT count(*) FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock'", pid).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the ALTER never waited for its lock")
}

// TestUnknownIsNotSafe: statements the catalog doesn't describe are
// unknown, never assumed safe.
func TestUnknownIsNotSafe(t *testing.T) {
	for _, sql := range []string{
		"VACUUM FULL sessions",
		"ALTER TABLE sessions SET TABLESPACE fast",
		"ALTER TABLE sessions ALTER COLUMN zone SET STATISTICS 100",
		"CLUSTER sessions USING sessions_pkey",
		"ALTER TABLE sessions ADD COLUMN x int, SET LOGGED",
		"ALTER TABLE sessions ADD COLUMN at timestamptz DEFAULT my_function()",
	} {
		if v := Classify(sql, 16).Verdict(); v != "unknown" {
			t.Errorf("%s: %s, want unknown", sql, v)
		}
	}
	if v := Classify("ALTER TABLE sessions ADD COLUMN x int", 12).Verdict(); v != "unknown" {
		t.Errorf("a major outside the catalog: %s, want unknown", v)
	}
}

func TestSplitStatements(t *testing.T) {
	got := SplitStatements("ALTER TABLE a ADD COLUMN b text DEFAULT 'x;y'; -- c;\nCREATE TABLE \"d;\" (e int);\nSELECT $$f;g$$")
	want := []string{"ALTER TABLE a ADD COLUMN b text DEFAULT 'x;y'", "CREATE TABLE \"d;\" (e int)", "SELECT $$f;g$$"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// TestNotNullAfterValidCheck: the documented pattern for making a column
// required without a blocking scan.
func TestNotNullAfterValidCheck(t *testing.T) {
	fs := ClassifyAll(`ALTER TABLE sessions ADD CONSTRAINT ev_nn CHECK (ev_charging IS NOT NULL) NOT VALID;
ALTER TABLE sessions VALIDATE CONSTRAINT ev_nn;
ALTER TABLE sessions ALTER COLUMN ev_charging SET NOT NULL;
ALTER TABLE sessions ALTER COLUMN zone SET NOT NULL`, 16)
	var got []string
	for _, f := range fs {
		got = append(got, f.Verdict())
	}
	if want := []string{"assumed", "assumed", "assumed", "refuted"}; !slices.Equal(got, want) {
		t.Errorf("verdicts %v, want %v", got, want)
	}
	// Without the VALIDATE the check proves nothing about old rows.
	fs = ClassifyAll(`ALTER TABLE sessions ADD CONSTRAINT ev_nn CHECK (ev_charging IS NOT NULL) NOT VALID;
ALTER TABLE sessions ALTER COLUMN ev_charging SET NOT NULL`, 16)
	if v := fs[1].Verdict(); v != "refuted" {
		t.Errorf("SET NOT NULL after a NOT VALID check: %s, want refuted", v)
	}
}
