// Package postgres is the PostgreSQL store adapter. It creates core's
// tables (Tribrach.Table) in PostgreSQL with the checks the store can
// enforce, runs inserts and deletes, and translates PostgreSQL's errors
// into core's refusals. Checks the store can't enforce are run by the
// app's decoders first (table.Split). It makes no decisions of its own:
// core's tests/conformance/tables.json says which rows result and which
// step is refused, and this adapter must reach the same.
package postgres

import (
	"fmt"
	"strings"

	"github.com/tribrach-dev/tribrach-data/table"
)

// Capabilities are the checks PostgreSQL enforces here (Tribrach.Table
// Capability). Every core pattern is enforced with a CHECK on the regex
// (PostgreSQL's ~, with the "C" collation so ranges are by code point),
// except calendar patterns: a regex can't say which days exist. Those,
// patterns core doesn't name, and shape checks on JSON columns run in the
// app's decoders. pattern_test.go checks every pattern listed here against
// core's patterns.json in a real database.
var Capabilities = []string{
	"notNull", "range", "multipleOf", "length", "oneOf", "equals",
	"pattern:hex16", "pattern:hex40", "pattern:hex64", "pattern:slug",
	"pattern:upperAlnum", "pattern:ownerRepo", "pattern:relPath",
	"pattern:uri", "pattern:dateTime", "pattern:decimal",
	"primaryKey", "unique", "foreignKey", "cascade", "setNull",
}

// Ident quotes an SQL identifier.
func Ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Lit quotes an SQL string literal (standard_conforming_strings is on by
// default since PostgreSQL 9.1).
func Lit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func columnType(kind string) string {
	switch kind {
	case table.Bool:
		return "boolean"
	case table.Int, table.Instant:
		return "bigint"
	case table.Text:
		return "text"
	case table.JSON:
		return "jsonb"
	}
	return ""
}

// Names maps constraint names back to what core calls them.
type Names struct {
	// Checks maps a CHECK constraint's name to the check's id.
	Checks map[string]string
	// Keys maps a primary or unique key's constraint name to its refusal.
	Keys map[string]table.Refusal
	// ForeignKeys maps a foreign key's constraint name to the refusal for
	// a missing target (on insert) and for a restricted delete.
	ForeignKeys map[string][2]table.Refusal
	// NotNull maps table.column to the column's notNull check id.
	NotNull map[string]string
}

// constraintName fits a name in PostgreSQL's 63 bytes. A leading number
// keeps CHECKs in table order: PostgreSQL tests them alphabetically by
// name, so when a row breaks one check the store names it as core does.
func constraintName(k int, kind, rest string) string {
	n := fmt.Sprintf("%03d %s %s", k, kind, rest)
	for len(n) > 63 {
		r := []rune(n)
		n = string(r[:len(r)-1])
	}
	return n
}

// DDL returns the CREATE TABLE statements for the tables, in order (so a
// foreign key's target comes first), and the constraint names. Checks
// whose capability PostgreSQL lacks are left out: the app's decoders run
// them.
func DDL(tables []table.Table) ([]string, Names, error) {
	names := Names{map[string]string{}, map[string]table.Refusal{},
		map[string][2]table.Refusal{}, map[string]string{}}
	var out []string
	k := 0
	next := func() int { k++; return k }
	for _, t := range tables {
		store, _ := table.Split(t.Checks, Capabilities)
		var parts []string
		for _, c := range t.Columns {
			ty := columnType(c.Kind)
			if ty == "" {
				return nil, names, fmt.Errorf("TRD0201 %s.%s has kind %q, which PostgreSQL has no column type for; Lean: Tribrach.Table.Kind; fix: use bool, int, text, instant or json", t.Name, c.Name, c.Kind)
			}
			parts = append(parts, Ident(c.Name)+" "+ty)
		}
		for _, c := range store {
			if c.Kind == "notNull" {
				names.NotNull[t.Name+"."+c.Column] = c.ID
				continue
			}
			expr, err := checkSQL(c)
			if err != nil {
				return nil, names, fmt.Errorf("TRD0202 %s: %w; Lean: Tribrach.Table.Check", c.ID, err)
			}
			n := constraintName(next(), "check", c.ID)
			names.Checks[n] = c.ID
			parts = append(parts, "CONSTRAINT "+Ident(n)+" CHECK ("+expr+")")
		}
		if len(t.PrimaryKey) > 0 {
			n := constraintName(next(), "pk", t.Name)
			names.Keys[n] = table.Refusal{Reason: "primary-key", Detail: strings.Join(t.PrimaryKey, ",")}
			parts = append(parts, "CONSTRAINT "+Ident(n)+" PRIMARY KEY ("+idents(t.PrimaryKey)+")")
		}
		for _, u := range t.Unique {
			n := constraintName(next(), "unique", t.Name+"."+strings.Join(u, ","))
			names.Keys[n] = table.Refusal{Reason: "unique", Detail: strings.Join(u, ",")}
			parts = append(parts, "CONSTRAINT "+Ident(n)+" UNIQUE ("+idents(u)+")")
		}
		for _, fk := range t.ForeignKeys {
			n := constraintName(next(), "fk", t.Name+"."+strings.Join(fk.Columns, ",")+"->"+fk.Table)
			names.ForeignKeys[n] = [2]table.Refusal{
				{Reason: "foreign-key", Detail: strings.Join(fk.Columns, ",") + "->" + fk.Table},
				{Reason: "restrict", Detail: t.Name + "." + strings.Join(fk.Columns, ",") + "->" + fk.Table},
			}
			rule := map[string]string{table.Restrict: "RESTRICT", table.Cascade: "CASCADE", table.SetNull: "SET NULL"}[fk.OnDelete]
			if rule == "" {
				return nil, names, fmt.Errorf("TRD0203 %s: delete rule %q isn't restrict, cascade or setNull; Lean: Tribrach.Table.OnDelete", n, fk.OnDelete)
			}
			parts = append(parts, "CONSTRAINT "+Ident(n)+" FOREIGN KEY ("+idents(fk.Columns)+") REFERENCES "+
				Ident(fk.Table)+" ("+idents(fk.RefColumns)+") ON DELETE "+rule)
		}
		cols := map[string]bool{}
		for _, c := range store {
			if c.Kind == "notNull" {
				cols[c.Column] = true
			}
		}
		for i, c := range t.Columns {
			if cols[c.Name] {
				parts[i] += " NOT NULL"
			}
		}
		out = append(out, "CREATE TABLE "+Ident(t.Name)+" (\n  "+strings.Join(parts, ",\n  ")+"\n)")
	}
	return out, names, nil
}

func idents(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = Ident(c)
	}
	return strings.Join(q, ", ")
}

// checkSQL writes a check as a CHECK expression. SQL CHECKs pass on null,
// as core's checks do.
func checkSQL(c table.Check) (string, error) {
	col := Ident(c.Column)
	switch c.Kind {
	case "range":
		var conds []string
		if c.Min != nil {
			conds = append(conds, fmt.Sprintf("%s >= %d", col, *c.Min))
		}
		if c.Max != nil {
			conds = append(conds, fmt.Sprintf("%s <= %d", col, *c.Max))
		}
		if len(conds) == 0 {
			return "true", nil
		}
		return strings.Join(conds, " AND "), nil
	case "multipleOf":
		if c.N == 0 {
			return "", fmt.Errorf("multipleOf 0")
		}
		return fmt.Sprintf("%s %% %d = 0", col, c.N), nil
	case "length":
		var conds []string
		if c.Min != nil {
			conds = append(conds, fmt.Sprintf("char_length(%s) >= %d", col, *c.Min))
		}
		if c.Max != nil {
			conds = append(conds, fmt.Sprintf("char_length(%s) <= %d", col, *c.Max))
		}
		if len(conds) == 0 {
			return "true", nil
		}
		return strings.Join(conds, " AND "), nil
	case "pattern":
		return fmt.Sprintf(`%s COLLATE "C" ~ %s`, col, Lit(c.Regex)), nil
	case "oneOf":
		q := make([]string, len(c.Values))
		for i, v := range c.Values {
			q[i] = Lit(v)
		}
		if len(q) == 0 {
			return "false", nil
		}
		return col + " IN (" + strings.Join(q, ", ") + ")", nil
	case "equals":
		switch v := c.Value.(type) {
		case int64:
			return fmt.Sprintf("%s = %d", col, v), nil
		case string:
			return col + " = " + Lit(v), nil
		case bool:
			return fmt.Sprintf("%s = %t", col, v), nil
		}
		return "", fmt.Errorf("equals takes a whole number, a string or a bool, not %T", c.Value)
	}
	return "", fmt.Errorf("no SQL for a %s check", c.Kind)
}
