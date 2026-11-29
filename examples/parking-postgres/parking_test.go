package parking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/tribrach-dev/tribrach-data/postgres"
	"github.com/tribrach-dev/tribrach-data/table"
)

func connect(t *testing.T) *pgx.Conn {
	t.Helper()
	url := os.Getenv("TRIBRACH_POSTGRES_URL")
	if url == "" {
		if os.Getenv("TRIBRACH_REQUIRE_POSTGRES") != "" {
			t.Fatal("TRD0401 TRIBRACH_POSTGRES_URL is not set")
		}
		t.Skip("TRIBRACH_POSTGRES_URL is not set")
	}
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// TestRecoverySchedules: PostgreSQL ends every crash schedule with the
// keyed model's rows, and its unique keys refuse both faulty writes.
func TestRecoverySchedules(t *testing.T) {
	conn := connect(t)
	results, err := RunRecovery(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("no recovery cases")
	}
	for _, r := range results {
		if r.Err != nil || r.Mismatch != "" {
			t.Errorf("%s: %v %s", r.ID, r.Err, r.Mismatch)
		}
	}
}

// TestCommitIsAtomic injects a crash inside the commit transaction: the
// schedule's last writes (authorization, session, request done) run in a
// transaction that dies before COMMIT, and the store must show none of
// them. Core's model takes a commit's writes landing together as an
// assumption; this is the database half.
func TestCommitIsAtomic(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	s, err := RecoverySpec()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Cases, func(c table.Case) bool { return c.ID == "schedule.no-crash" })
	if i < 0 {
		t.Fatal("no schedule.no-crash")
	}
	c := s.Cases[i]
	start := table.Case{ID: c.ID + ".start", Steps: c.Steps[:1]}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := postgres.ReplayIn(ctx, tx, s, start); err != nil {
		t.Fatal(err)
	}
	store, err := postgres.New(tx, s.Tables)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string][]table.Row{}
	for _, tb := range s.Tables {
		before[tb.Name], _ = store.Rows(ctx, tb.Name)
	}
	commit, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inner, err := postgres.New(commit, s.Tables)
	if err != nil {
		t.Fatal(err)
	}
	for k, step := range c.Steps[1 : len(c.Steps)-1] {
		if step.Insert != "" {
			err = inner.Insert(ctx, step.Insert, step.Row)
		} else {
			err = inner.Delete(ctx, step.Delete, step.Key)
		}
		if err != nil {
			t.Fatalf("write %d: %v", k, err)
		}
	}
	// the worker dies here, before the last write and COMMIT
	if err := commit.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tb := range s.Tables {
		after, err := store.Rows(ctx, tb.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(after, before[tb.Name], func(a, b table.Row) bool { return fmt.Sprint(a) == fmt.Sprint(b) }) {
			t.Errorf("%s: a crashed commit left %v, want %v", tb.Name, after, before[tb.Name])
		}
	}
}

// TestMigrationCases: PostgreSQL migrates as core does in every phase of
// version 2's expand and contract, with old and new writers.
func TestMigrationCases(t *testing.T) {
	conn := connect(t)
	results, err := RunMigration(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("no migration cases")
	}
	for _, r := range results {
		if r.Err != nil || r.Mismatch != "" {
			t.Errorf("%s: %v %s", r.ID, r.Err, r.Mismatch)
		}
	}
}

// TestCases: every case agrees with core, and no stored session breaks an
// invariant.
func TestCases(t *testing.T) {
	conn := connect(t)
	results, err := Run(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 19 {
		t.Errorf("%d cases, want 19", len(results))
	}
	for _, r := range results {
		if r.Err != nil {
			t.Errorf("%s: %v", r.ID, r.Err)
		}
		if r.Mismatch != "" {
			t.Errorf("%s: %s", r.ID, r.Mismatch)
		}
		for name, ids := range r.Broken {
			if len(ids) > 0 {
				t.Errorf("%s: %s broken by %v", r.ID, name, ids)
			}
		}
	}
}

// TestQueriesCatchWhatConstraintsMiss stores rows every constraint accepts
// but that break the two cross-row invariants, and checks the queries find
// them. This is why they are queries: the tables can't hold them.
func TestQueriesCatchWhatConstraintsMiss(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	s, err := Spec()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := postgres.ReplayIn(ctx, tx, s, table.Case{ID: "empty"}); err != nil {
		t.Fatal(err)
	}
	store, err := postgres.New(tx, s.Tables)
	if err != nil {
		t.Fatal(err)
	}
	start := int64(1795721400)
	rows := []struct {
		table string
		row   table.Row
	}{
		{"authorizations", table.Row{"id": "auth-1", "amount": int64(300), "currency": "CAD"}},
		// 60 minutes in A1 is 500, but the authorization is for 300: breaks paid only
		{"sessions", table.Row{"id": "s-1", "zone": "A1", "plate": "AB12CD", "starts_at": start,
			"expires_at": start + 3600, "charged": int64(500), "currency": "CAD", "auth": "auth-1"}},
		{"authorizations", table.Row{"id": "auth-2", "amount": int64(125), "currency": "CAD"}},
		// 20 minutes is no valid length: breaks priced
		{"sessions", table.Row{"id": "s-2", "zone": "A1", "plate": "AB12CD", "starts_at": start,
			"expires_at": start + 1200, "charged": int64(125), "currency": "CAD", "auth": "auth-2"}},
	}
	for _, r := range rows {
		if err := store.Insert(ctx, r.table, r.row); err != nil {
			t.Fatalf("%s %v: %v", r.table, r.row["id"], err)
		}
	}
	for name, want := range map[string][]string{"paid": {"s-1"}, "priced": {"s-2"}} {
		got, err := Broken(ctx, tx, Queries()[name])
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: found %v, want %v", name, got, want)
		}
	}
}

// TestDatabaseErrorIsNotARefusal: a database failure comes back as an
// error, never as one of core's refusals, and leaves claims unknown.
func TestDatabaseErrorIsNotARefusal(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	s, err := Spec()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "CREATE SCHEMA tribrach_empty; SET LOCAL search_path TO tribrach_empty"); err != nil {
		t.Fatal(err)
	}
	store, err := postgres.New(tx, s.Tables) // the tables were never created
	if err != nil {
		t.Fatal(err)
	}
	err = store.Insert(ctx, "authorizations", table.Row{"id": "auth-1", "amount": int64(300), "currency": "CAD"})
	var refusal table.Refusal
	if err == nil || errors.As(err, &refusal) {
		t.Fatalf("got %v, want a database error", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	results, err := Run(cancelled, conn)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Level    string `json:"level"`
		Sections []struct {
			Claims []Claim `json:"claims"`
		} `json:"sections"`
	}
	out, _ := Report(results, nil, nil, "PostgreSQL")
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Level != "unknown" {
		t.Errorf("a failed database gives %s, want unknown", doc.Level)
	}
}

// TestReportRefutes: a wrong outcome refutes the replay claim, and a
// stored session breaking an invariant refutes that invariant's claim.
func TestReportRefutes(t *testing.T) {
	results := []CaseResult{
		{ID: "model.a", Broken: map[string][]string{"paid": {"s-1"}, "priced": nil}},
		{ID: "constraint.b", Mismatch: "core says refuses step 1, the database stores 2 rows"},
	}
	migration := []CaseResult{{ID: "contract.v1-writer"}, {ID: "rollback.loses-answers", Err: errors.New("connection reset")}}
	out, err := Report(results, migration, nil, "PostgreSQL")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sections []struct {
			Claims []Claim `json:"claims"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range doc.Sections[0].Claims {
		got[c.Subject] = c.Level
	}
	want := map[string]string{"replay": "refuted", "migration replay": "unknown", "recovery replay": "unknown", "paid": "refuted", "priced": "tested"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s, want %s", k, got[k], v)
		}
	}
}
