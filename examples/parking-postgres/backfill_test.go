package parking

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func backfillSchema(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	schema := fmt.Sprintf("tribrach_backfill_%d", time.Now().UnixNano())
	if err := BackfillSchema(context.Background(), conn, schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	return schema
}

func lengthMin(t *testing.T, conn *pgx.Conn, schema string, id int64) *int64 {
	t.Helper()
	var m *int64
	if err := conn.QueryRow(context.Background(), "SELECT length_min FROM "+schema+".sessions WHERE id = $1", id).Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestUnguardedWriteLosesExtension is core's naive_lost_update on
// PostgreSQL: a chunk is read, the application extends the session, and
// the chunk's write puts the old length back.
func TestUnguardedWriteLosesExtension(t *testing.T) {
	for _, guarded := range []bool{false, true} {
		t.Run(fmt.Sprintf("guarded=%v", guarded), func(t *testing.T) {
			conn := connect(t)
			ctx := context.Background()
			schema := backfillSchema(t, conn)
			app := App{schema, true}
			bf := Backfill{Schema: schema, Name: "length_min", Chunk: 10, Guarded: guarded}
			if _, err := conn.Exec(ctx, "INSERT INTO "+schema+".sessions (id, length_s) VALUES (0, 3600)"); err != nil {
				t.Fatal(err)
			}
			snap, err := bf.Read(ctx, conn)
			if err != nil {
				t.Fatal(err)
			}
			if err := app.Extend(ctx, conn, 0, 7200); err != nil {
				t.Fatal(err)
			}
			if _, err := bf.Write(ctx, conn, snap); err != nil {
				t.Fatal(err)
			}
			got := *lengthMin(t, conn, schema, 0)
			want := int64(120)
			if !guarded {
				want = 60 // the lost update
			}
			if got != want {
				t.Errorf("length_min %d, want %d", got, want)
			}
		})
	}
}

// TestGuardedWriteWaitsForConcurrentWriter: the extension is still in an
// open transaction when the chunk's UPDATE runs. PostgreSQL makes the
// UPDATE wait on the row, then re-checks its WHERE against the committed
// row (READ COMMITTED), so the version guard skips it. The model takes
// each step as one atomic transition; this is that fact.
func TestGuardedWriteWaitsForConcurrentWriter(t *testing.T) {
	worker, appConn := connect(t), connect(t)
	ctx := context.Background()
	schema := backfillSchema(t, worker)
	bf := Backfill{Schema: schema, Name: "length_min", Chunk: 10, Guarded: true}
	if _, err := worker.Exec(ctx, "INSERT INTO "+schema+".sessions (id, length_s) VALUES (0, 3600), (1, 1800)"); err != nil {
		t.Fatal(err)
	}
	snap, err := bf.Read(ctx, worker)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := appConn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := (App{schema, true}).Extend(ctx, tx, 0, 7200); err != nil {
		t.Fatal(err)
	}
	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := bf.Write(ctx, worker, snap)
		done <- result{n, err}
	}()
	select {
	case r := <-done:
		t.Fatalf("the chunk's UPDATE didn't wait for the open extension: %d rows, %v", r.n, r.err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.n != 1 {
		t.Errorf("the UPDATE wrote %d rows, want 1 (the extended row is skipped)", r.n)
	}
	if got := *lengthMin(t, worker, schema, 0); got != 120 {
		t.Errorf("extended row: length_min %d, want 120", got)
	}
	if got := *lengthMin(t, worker, schema, 1); got != 30 {
		t.Errorf("other row: length_min %d, want 30", got)
	}
}

// TestInterruptedBackfillResumes: the worker writes a chunk and dies
// before storing the marker. A new worker starts from the marker, writes
// that chunk again and finishes; the table validates and the column can
// be made required.
func TestInterruptedBackfillResumes(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	schema := backfillSchema(t, conn)
	for id := int64(0); id < 5; id++ {
		if _, err := conn.Exec(ctx, "INSERT INTO "+schema+".sessions (id, length_s) VALUES ($1, $2)", id, 900*(id+1)); err != nil {
			t.Fatal(err)
		}
	}
	bf := Backfill{Schema: schema, Name: "length_min", Chunk: 2, Guarded: true}
	first, err := bf.Read(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bf.Write(ctx, conn, first); err != nil {
		t.Fatal(err)
	}
	if err := bf.Advance(ctx, conn, first); err != nil {
		t.Fatal(err)
	}
	second, err := bf.Read(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bf.Write(ctx, conn, second); err != nil {
		t.Fatal(err)
	}
	// crash: the marker isn't advanced
	if m, _ := bf.Marker(ctx, conn); m != 2 {
		t.Fatalf("marker %d after the crash, want 2", m)
	}
	if bad, _ := Unvalidated(ctx, conn, schema); !slices.Equal(bad, []int64{4}) {
		t.Fatalf("before resuming, unvalidated %v, want [4]", bad)
	}
	if err := bf.Run(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if m, _ := bf.Marker(ctx, conn); m != 5 {
		t.Errorf("marker %d at the end, want 5", m)
	}
	if err := Contract(ctx, conn, schema); err != nil {
		t.Error(err)
	}
}

// TestValidationCatchesVersion1Writer is core's naive_marker_lies: the
// backfill finishes, then a version 1 writer still running inserts a row
// without the new column. The marker passed every id it saw; the
// validation query finds the row and the contract step refuses.
func TestValidationCatchesVersion1Writer(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	schema := backfillSchema(t, conn)
	if err := (App{schema, true}).Insert(ctx, conn, 0, 3600); err != nil {
		t.Fatal(err)
	}
	bf := Backfill{Schema: schema, Name: "length_min", Chunk: 10, Guarded: true}
	if err := bf.Run(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := (App{schema, false}).Insert(ctx, conn, 1, 1800); err != nil {
		t.Fatal(err)
	}
	if err := (App{schema, false}).Extend(ctx, conn, 0, 7200); err != nil {
		t.Fatal(err)
	}
	bad, err := Unvalidated(ctx, conn, schema)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(bad, []int64{0, 1}) {
		t.Errorf("unvalidated %v, want [0 1] (a stale extension and a missing value)", bad)
	}
	if err := Contract(ctx, conn, schema); err == nil {
		t.Error("contract went through on an unvalidated table")
	}
	// Without the validation query, SET NOT NULL alone catches the
	// missing value but not the stale one.
	_, err = conn.Exec(ctx, "ALTER TABLE "+schema+".sessions ALTER COLUMN length_min SET NOT NULL")
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23502" {
		t.Errorf("SET NOT NULL: %v, want not_null_violation", err)
	}
	if _, err := conn.Exec(ctx, "UPDATE "+schema+".sessions SET length_min = 0 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE "+schema+".sessions ALTER COLUMN length_min SET NOT NULL"); err != nil {
		t.Fatal(err)
	}
	if bad, _ := Unvalidated(ctx, conn, schema); len(bad) == 0 {
		t.Error("a required column with wrong values passes the validation query")
	}
}
