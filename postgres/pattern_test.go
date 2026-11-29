package postgres

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

type patternCase struct {
	Name     string   `json:"name"`
	Regex    string   `json:"regex"`
	Calendar bool     `json:"calendar"`
	Accept   []string `json:"accept"`
	Reject   []string `json:"reject"`
}

func readPatterns(t *testing.T) []patternCase {
	t.Helper()
	data, err := os.ReadFile("../conformance/testdata/core/patterns.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []patternCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file.Cases
}

// TestPatternCapabilities: the adapter claims exactly core's non-calendar
// patterns.
func TestPatternCapabilities(t *testing.T) {
	for _, p := range readPatterns(t) {
		claimed := slices.Contains(Capabilities, "pattern:"+p.Name)
		if claimed == p.Calendar {
			t.Errorf("pattern:%s claimed=%v but calendar=%v; a regex can't check calendar days", p.Name, claimed, p.Calendar)
		}
	}
}

// TestPatternsInPostgres runs every claimed pattern's CHECK expression on
// core's accepted and rejected strings. Strings holding U+0000 are left
// out: PostgreSQL text can't hold them, and Insert reports TRD0304.
func TestPatternsInPostgres(t *testing.T) {
	conn := connect(t)
	ctx := context.Background()
	for _, p := range readPatterns(t) {
		if !slices.Contains(Capabilities, "pattern:"+p.Name) {
			continue
		}
		for _, want := range []bool{true, false} {
			strs := p.Accept
			if !want {
				strs = p.Reject
			}
			for _, s := range strs {
				if strings.ContainsRune(s, 0) {
					continue
				}
				var got bool
				err := conn.QueryRow(ctx, `SELECT $1::text COLLATE "C" ~ `+Lit(p.Regex), s).Scan(&got)
				if err != nil {
					t.Fatalf("%s: %v", p.Name, err)
				}
				if got != want {
					t.Errorf("pattern:%s on %q: PostgreSQL says %v, core says %v", p.Name, s, got, want)
				}
			}
		}
	}
}
