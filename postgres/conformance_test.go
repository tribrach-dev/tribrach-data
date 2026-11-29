package postgres

import (
	"context"
	"os"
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

// TestTablesConformance runs every case of core's tables.json against
// PostgreSQL: the same rows, or the same step refused for the same reason.
func TestTablesConformance(t *testing.T) {
	s := readSpec(t)
	conn := connect(t)
	ctx := context.Background()
	for _, c := range s.Cases {
		t.Run(c.ID, func(t *testing.T) {
			if err := Check(ctx, conn, s, c); err != nil {
				t.Error(err)
			}
		})
	}
}
