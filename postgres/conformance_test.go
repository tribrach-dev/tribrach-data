package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/tribrach-dev/tribrach-data/table"
)

// connect opens the database in TRIBRACH_POSTGRES_URL. Without it the
// tests skip, unless TRIBRACH_REQUIRE_POSTGRES is set (as in CI).
func connect(t *testing.T) *pgx.Conn {
	t.Helper()
	url := os.Getenv("TRIBRACH_POSTGRES_URL")
	if url == "" {
		if os.Getenv("TRIBRACH_REQUIRE_POSTGRES") != "" {
			t.Fatal("TRD0401 TRIBRACH_POSTGRES_URL is not set; fix: start PostgreSQL and set it, e.g. postgres://postgres@localhost:5432/postgres")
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

func readSpec(t *testing.T) *table.Spec {
	t.Helper()
	data, err := os.ReadFile("../conformance/testdata/core/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := table.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	if s.Format != "tribrach.tables.v1" {
		t.Fatalf("format %q", s.Format)
	}
	return s
}

// run plays one case in its own schema inside a transaction that is rolled
// back, so cases can't see each other.
func run(ctx context.Context, conn *pgx.Conn, s *table.Spec, c table.Case) (table.Outcome, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return table.Outcome{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "CREATE SCHEMA tribrach_case; SET LOCAL search_path TO tribrach_case"); err != nil {
		return table.Outcome{}, err
	}
	store, err := Create(ctx, tx, s.Tables)
	if err != nil {
		return table.Outcome{}, err
	}
	for i, step := range c.Steps {
		if step.Insert != "" {
			err = store.Insert(ctx, step.Insert, step.Row)
		} else {
			err = store.Delete(ctx, step.Delete, step.Key)
		}
		if r, ok := err.(table.Refusal); ok {
			r.Step = i
			return table.Outcome{Refused: &r}, nil
		}
		if err != nil {
			return table.Outcome{}, fmt.Errorf("step %d: %w", i, err)
		}
	}
	out := table.Outcome{Rows: map[string][]table.Row{}}
	for _, tb := range s.Tables {
		rows, err := store.Rows(ctx, tb.Name)
		if err != nil {
			return table.Outcome{}, err
		}
		out.Rows[tb.Name] = rows
	}
	return out, nil
}

// byKey orders rows by primary key. Core lists rows in insertion order;
// SQL tables have no order, so both sides are compared in key order.
func byKey(t table.Table, rows []table.Row) []table.Row {
	rows = slices.Clone(rows)
	if rows == nil {
		rows = []table.Row{}
	}
	key := func(r table.Row) string {
		var parts []string
		for _, k := range t.PrimaryKey {
			parts = append(parts, fmt.Sprintf("%020v", r[k]))
		}
		return strings.Join(parts, "\x00")
	}
	slices.SortFunc(rows, func(a, b table.Row) int { return strings.Compare(key(a), key(b)) })
	return rows
}

// TestTablesConformance runs every case of core's tables.json against
// PostgreSQL: the same rows, or the same step refused for the same reason.
func TestTablesConformance(t *testing.T) {
	s := readSpec(t)
	conn := connect(t)
	ctx := context.Background()
	for _, c := range s.Cases {
		t.Run(c.ID, func(t *testing.T) {
			got, err := run(ctx, conn, s, c)
			if err != nil {
				t.Fatal(err)
			}
			want := c.Outcome
			if want.Rows != nil {
				for _, tb := range s.Tables {
					want.Rows[tb.Name] = byKey(tb, want.Rows[tb.Name])
					got.Rows[tb.Name] = byKey(tb, got.Rows[tb.Name])
				}
			}
			if !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Errorf("%s\n want %s\n got  %s", c.About, w, g)
			}
		})
	}
}
