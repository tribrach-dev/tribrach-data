package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/tribrach-dev/tribrach-data/table"
)

// A Beginner starts a transaction: pgx.Conn and pgxpool.Pool have it.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// ReplayIn creates the tables in a fresh schema inside tx and runs one
// case's steps. It returns the rows of every table, or the refused step.
// An error is the database's, never a refusal. The caller owns tx: roll it
// back to leave nothing behind, or query the rows first.
func ReplayIn(ctx context.Context, tx pgx.Tx, s *table.Spec, c table.Case) (table.Outcome, error) {
	if _, err := tx.Exec(ctx, "CREATE SCHEMA tribrach_case; SET LOCAL search_path TO tribrach_case"); err != nil {
		return table.Outcome{}, err
	}
	store, err := Create(ctx, tx, s.Tables)
	if err != nil {
		return table.Outcome{}, err
	}
	for i, step := range c.Steps {
		switch {
		case step.Insert != "":
			err = store.Insert(ctx, step.Insert, step.Row)
		case step.Migrate != "":
			if tables, ok := s.Version(step.Migrate); ok {
				err = store.Migrate(ctx, tables)
			} else {
				err = table.Refusal{Reason: "unknown-version", Detail: step.Migrate}
			}
		default:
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
	for _, tb := range store.Tables() {
		rows, err := store.Rows(ctx, tb.Name)
		if err != nil {
			return table.Outcome{}, err
		}
		out.Rows[tb.Name] = rows
	}
	return out, nil
}

// Replay runs one case in a transaction that is rolled back, so cases
// can't see each other.
func Replay(ctx context.Context, db Beginner, s *table.Spec, c table.Case) (table.Outcome, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return table.Outcome{}, err
	}
	defer tx.Rollback(ctx)
	return ReplayIn(ctx, tx, s, c)
}

// Same reports whether two outcomes agree: the same tables with the same
// rows, or the same refusal. Core lists rows in insertion order; SQL
// tables have no order, so rows compare in primary-key order.
func Same(s *table.Spec, a, b table.Outcome) bool {
	if (a.Rows == nil) != (b.Rows == nil) {
		return false
	}
	if a.Rows == nil {
		return reflect.DeepEqual(a.Refused, b.Refused)
	}
	if len(a.Rows) != len(b.Rows) {
		return false
	}
	for name, rows := range a.Rows {
		other, ok := b.Rows[name]
		if !ok {
			return false
		}
		tb, _ := tableFor(s, name)
		if !reflect.DeepEqual(byKey(tb, rows), byKey(tb, other)) {
			return false
		}
	}
	return true
}

// tableFor finds a table by name in the spec's tables or, after a
// migration, in one of its versions. Only its primary key is used.
func tableFor(s *table.Spec, name string) (table.Table, bool) {
	if t, ok := s.Named(name); ok {
		return t, true
	}
	for _, v := range s.Versions {
		if t, ok := table.Find(v.Tables, name); ok {
			return t, true
		}
	}
	return table.Table{}, false
}

// Check replays a case and says how the database's outcome differs from
// the case's, if it does.
func Check(ctx context.Context, db Beginner, s *table.Spec, c table.Case) error {
	got, err := Replay(ctx, db, s, c)
	if err != nil {
		return fmt.Errorf("%s: %w", c.ID, err)
	}
	if !Same(s, got, c.Outcome) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(c.Outcome)
		return fmt.Errorf("TRD0403 %s: %s\n want %s\n got  %s", c.ID, c.About, w, g)
	}
	return nil
}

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
