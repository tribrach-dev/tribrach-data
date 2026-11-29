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
