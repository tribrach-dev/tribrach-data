package postgres

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/tables.sql")

// TestDDLGolden keeps the statements for core's neutral tables in
// testdata/tables.sql, so a change to the SQL shows in review.
func TestDDLGolden(t *testing.T) {
	stmts, _, err := DDL(readSpec(t).Tables)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(stmts, ";\n\n") + ";\n"
	if *update {
		if err := os.WriteFile("testdata/tables.sql", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/tables.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("TRD0402 testdata/tables.sql is out of date; fix: go test ./postgres -run TestDDLGolden -update")
	}
}

// TestMigrationGolden keeps the statements that move core's neutral tables
// to each of its versions in testdata/migrate.sql.
func TestMigrationGolden(t *testing.T) {
	s := readSpec(t)
	var b strings.Builder
	for _, v := range s.Versions {
		stmts, _, err := MigrationSQL(s.Tables, v.Tables)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString("-- tables -> " + v.Name + "\n")
		for _, st := range stmts {
			if st.App != nil {
				b.WriteString("-- app: every " + st.Table + " row must pass " + st.App.ID + "\n")
			} else {
				b.WriteString(st.SQL + ";\n")
			}
		}
		b.WriteString("\n")
	}
	got := b.String()
	if *update {
		if err := os.WriteFile("testdata/migrate.sql", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/migrate.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("TRD0402 testdata/migrate.sql is out of date; fix: go test ./postgres -run TestMigrationGolden -update")
	}
}
