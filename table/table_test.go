package table

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/tribrach-dev/tribrach-go/wire"
)

func readSpec(t *testing.T) *Spec {
	t.Helper()
	data, err := os.ReadFile("../conformance/testdata/core/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestChecksAgreeWithCore runs every check in Go, whichever half it would
// go to: each inserted row breaks exactly the check core's outcome names
// (first in table order), or none. A migrate step switches to its
// version's tables.
func TestChecksAgreeWithCore(t *testing.T) {
	s := readSpec(t)
	for _, c := range s.Cases {
		tables := s.Tables
		for i, step := range c.Steps {
			if r := c.Outcome.Refused; r != nil && r.Step < i {
				break
			}
			if step.Migrate != "" {
				if v, ok := s.Version(step.Migrate); ok {
					tables = v
				}
				continue
			}
			if step.Insert == "" {
				continue
			}
			tb, ok := Find(tables, step.Insert)
			if !ok && c.Outcome.Refused != nil && c.Outcome.Refused.Reason == "unknown-table" {
				continue
			}
			if !ok {
				t.Fatalf("%s: no table %s", c.ID, step.Insert)
			}
			got, broken := FirstBroken(tb.Checks, step.Row)
			r := c.Outcome.Refused
			if r != nil && r.Step == i && r.Reason == "check" {
				if !broken || got.ID != r.Detail {
					t.Errorf("%s step %d: core refuses %s, Go finds %q", c.ID, i, r.Detail, got.ID)
				}
			} else if broken && (r == nil || r.Step > i || r.Reason != "unknown-column") {
				t.Errorf("%s step %d: Go breaks %s, core doesn't", c.ID, i, got.ID)
			}
		}
	}
}

// TestSplitCoversEveryCheck: whatever a store claims, the two halves hold
// every check once (Tribrach.Table.split_mem).
func TestSplitCoversEveryCheck(t *testing.T) {
	s := readSpec(t)
	for _, caps := range [][]string{nil, s.Capabilities, {"notNull", "range"}} {
		for _, tb := range s.Tables {
			store, app := Split(tb.Checks, caps)
			if len(store)+len(app) != len(tb.Checks) {
				t.Errorf("%s: %d + %d checks, want %d", tb.Name, len(store), len(app), len(tb.Checks))
			}
		}
	}
}

// TestShapeAgreesWithWire reads every case of core's wire.json with Shape:
// an input reads without error exactly when Shape accepts it.
func TestShapeAgreesWithWire(t *testing.T) {
	data, err := os.ReadFile("../conformance/testdata/core/wire.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			ID     string         `json:"id"`
			Schema map[string]any `json:"schema"`
			Input  string         `json:"input"`
			Error  any            `json:"error"`
		} `json:"cases"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&file); err != nil {
		t.Fatal(err)
	}
	for _, c := range file.Cases {
		v, err := wire.Parse([]byte(c.Input))
		if err != nil {
			if c.Error == nil {
				t.Errorf("%s: input doesn't parse but core reads it", c.ID)
			}
			continue
		}
		schema := Normalize(c.Schema).(map[string]any)
		if got := Shape(schema, Normalize(v)); got != (c.Error == nil) {
			t.Errorf("%s: Shape says %v, core's error is %v", c.ID, got, c.Error)
		}
	}
}
