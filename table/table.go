// Package table reads core's table descriptions (Tribrach.Table, written to
// tests/conformance/tables.json) and checks rows against them. It is the
// half of an adapter that every store shares: the checks a store can't
// enforce are run here, by the app's decoders, before a row reaches the
// store (Tribrach.Table.split).
package table

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"

	"github.com/tribrach-dev/tribrach-go/wire"
)

// A Spec is a tables file: neutral tables and, in core's conformance file,
// cases of steps with the outcome every store must reach.
type Spec struct {
	Format       string   `json:"format"`
	Tables       []Table  `json:"tables"`
	Capabilities []string `json:"capabilities"`
	Cases        []Case   `json:"cases"`
	// Versions are the tables a migrate step moves to, by name.
	Versions []Version `json:"versions,omitempty"`
}

// A Version is a named set of tables a migration moves to.
type Version struct {
	Name   string  `json:"name"`
	Tables []Table `json:"tables"`
}

// A Table is Tribrach.Table: columns, named checks and keys.
type Table struct {
	Name        string       `json:"name"`
	Columns     []Column     `json:"columns"`
	Checks      []Check      `json:"checks"`
	PrimaryKey  []string     `json:"primaryKey"`
	Unique      [][]string   `json:"unique"`
	ForeignKeys []ForeignKey `json:"foreignKeys"`
}

// Column kinds (Tribrach.Table.Kind). An instant is seconds since
// 1970-01-01T00:00:00Z and an int is signed 64-bit; both are integers.
const (
	Bool    = "bool"
	Int     = "int"
	Text    = "text"
	Instant = "instant"
	JSON    = "json"
)

type Column struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Nullable bool   `json:"nullable"`
	Doc      string `json:"doc,omitempty"`
}

// A Check is one named rule on one column (Tribrach.Table.Check). Needs is
// the capability a store must have to enforce it.
type Check struct {
	ID       string         `json:"id"`
	Column   string         `json:"column"`
	Kind     string         `json:"kind"`
	Needs    string         `json:"needs"`
	Min      *int64         `json:"min,omitempty"`
	Max      *int64         `json:"max,omitempty"`
	N        int64          `json:"n,omitempty"`
	Values   []string       `json:"values,omitempty"`
	Value    any            `json:"value,omitempty"`
	Pattern  string         `json:"pattern,omitempty"`
	Regex    string         `json:"regex,omitempty"`
	Calendar bool           `json:"calendar,omitempty"`
	Tree     *wire.Tree     `json:"tree,omitempty"`
	Schema   map[string]any `json:"schema,omitempty"`
}

// Delete rules (Tribrach.Table.OnDelete).
const (
	Restrict = "restrict"
	Cascade  = "cascade"
	SetNull  = "setNull"
)

type ForeignKey struct {
	Columns    []string `json:"columns"`
	Table      string   `json:"table"`
	RefColumns []string `json:"refColumns"`
	OnDelete   string   `json:"onDelete"`
}

// A Row maps column names to values: nil, bool, int64, string, or for a
// JSON column any JSON value (numbers as int64 when whole, else
// json.Number).
type Row map[string]any

// A Step inserts a row, deletes the row with a primary key, or migrates to
// another version's tables.
type Step struct {
	Insert string `json:"insert,omitempty"`
	Delete string `json:"delete,omitempty"`
	// Migrate names the version a migration moves to
	// (Tribrach.Table.Db.migrate).
	Migrate string `json:"migrate,omitempty"`
	Row     Row    `json:"row,omitempty"`
	Key     Row    `json:"key,omitempty"`
}

// A Refusal says which step a store refused and why. Reason is one of
// check (Detail: the check's id), primary-key, unique (Detail: the
// columns), foreign-key (cols->table), restrict (child.cols->table),
// unknown-column (the column), unknown-table (the table) and
// unknown-version (the version).
type Refusal struct {
	Step   int    `json:"step"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

func (r Refusal) Error() string { return fmt.Sprintf("refused: %s %s", r.Reason, r.Detail) }

// An Outcome is either the rows of every table or the refused step.
type Outcome struct {
	Rows    map[string][]Row `json:"rows,omitempty"`
	Refused *Refusal         `json:"refused,omitempty"`
}

type Case struct {
	ID      string  `json:"id"`
	About   string  `json:"about"`
	Steps   []Step  `json:"steps"`
	Outcome Outcome `json:"outcome"`
}

// Read parses a tables file. Numbers in rows become int64 (or json.Number
// when not whole), so values compare exactly.
func Read(data []byte) (*Spec, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var s Spec
	if err := d.Decode(&s); err != nil {
		return nil, fmt.Errorf("TRD0101 the tables file can't be read: %w; fix: export it again from Lean (Tribrach.Table)", err)
	}
	for i := range s.Cases {
		c := &s.Cases[i]
		for j := range c.Steps {
			c.Steps[j].Row = Row(Normalize(map[string]any(c.Steps[j].Row)).(map[string]any))
			c.Steps[j].Key = Row(Normalize(map[string]any(c.Steps[j].Key)).(map[string]any))
		}
		for name, rows := range c.Outcome.Rows {
			for k, r := range rows {
				c.Outcome.Rows[name][k] = Row(Normalize(map[string]any(r)).(map[string]any))
			}
		}
	}
	normalizeChecks(s.Tables)
	for _, v := range s.Versions {
		normalizeChecks(v.Tables)
	}
	return &s, nil
}

func normalizeChecks(tables []Table) {
	for i := range tables {
		for j := range tables[i].Checks {
			ch := &tables[i].Checks[j]
			ch.Value = Normalize(ch.Value)
			if ch.Schema != nil {
				ch.Schema = Normalize(ch.Schema).(map[string]any)
			}
		}
	}
}

// Version finds a version's tables by name.
func (s *Spec) Version(name string) ([]Table, bool) {
	for _, v := range s.Versions {
		if v.Name == name {
			return v.Tables, true
		}
	}
	return nil, false
}

// Find finds a table by name in a list of tables.
func Find(tables []Table, name string) (Table, bool) {
	for _, t := range tables {
		if t.Name == name {
			return t, true
		}
	}
	return Table{}, false
}

// Normalize turns json.Number into int64 where the number is whole and
// fits in 64 bits,
// recursively, so decoded values compare with ==.
func Normalize(v any) any {
	switch x := v.(type) {
	case json.Number:
		// 2, 2.0 and 2e0 are the same whole number, as in core (asInt?).
		if r, ok := new(big.Rat).SetString(string(x)); ok && r.IsInt() && r.Num().IsInt64() {
			return r.Num().Int64()
		}
		return x
	case map[string]any:
		if x == nil {
			return map[string]any(nil)
		}
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = Normalize(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = Normalize(e)
		}
		return out
	}
	return v
}

// Named finds a table by name.
func (s *Spec) Named(name string) (Table, bool) { return Find(s.Tables, name) }

// Column finds a column by name.
func (t Table) Column(name string) (Column, bool) {
	for _, c := range t.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return Column{}, false
}

// Split sends each check to the store, if it has the capability the check
// needs, or to the app's decoders (Tribrach.Table.split). Together the two
// halves accept exactly the rows the table accepts (split_iff in core).
func Split(checks []Check, capabilities []string) (store, app []Check) {
	for _, c := range checks {
		if slices.Contains(capabilities, c.Needs) {
			store = append(store, c)
		} else {
			app = append(app, c)
		}
	}
	return store, app
}

// UnknownColumn returns the first column of row that the table doesn't
// have, in sorted order, so the answer doesn't depend on map order.
func (t Table) UnknownColumn(row Row) (string, bool) {
	var names []string
	for k := range row {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		if _, ok := t.Column(k); !ok {
			return k, true
		}
	}
	return "", false
}

// FirstBroken returns the first check, in table order, that the row breaks.
func FirstBroken(checks []Check, row Row) (Check, bool) {
	for _, c := range checks {
		if !c.Holds(row) {
			return c, true
		}
	}
	return Check{}, false
}

// Holds reports whether the row passes the check
// (Tribrach.Table.Check.holds). Every check but notNull passes on null.
func (c Check) Holds(row Row) bool {
	v := row[c.Column]
	if c.Kind == "notNull" {
		return v != nil
	}
	if v == nil {
		return true
	}
	n, isInt := v.(int64)
	s, isStr := v.(string)
	switch c.Kind {
	case "range":
		return isInt && (c.Min == nil || *c.Min <= n) && (c.Max == nil || n <= *c.Max)
	case "multipleOf":
		return isInt && c.N != 0 && n%c.N == 0
	case "length":
		l := int64(len([]rune(s)))
		return isStr && (c.Min == nil || *c.Min <= l) && (c.Max == nil || l <= *c.Max)
	case "pattern":
		return isStr && c.patternHolds(s)
	case "oneOf":
		return isStr && slices.Contains(c.Values, s)
	case "equals":
		return v == c.Value
	case "shape":
		return Shape(c.Schema, v)
	}
	return false
}

func (c Check) patternHolds(s string) bool {
	if p, ok := wire.PatternByName(c.Pattern); ok && p.Regex == c.Regex {
		return p.Check(s)
	}
	if c.Tree == nil {
		return false
	}
	return c.Tree.Match(s) && (!c.Calendar || (wire.RealDate(s) && wire.UTCYearInRange(s)))
}
