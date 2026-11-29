package postgres

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/tribrach-dev/tribrach-data/table"
)

// A Statement is one step of a migration: SQL to run, or a check the
// app's decoders run over every stored row of a table.
type Statement struct {
	SQL string
	// App, when SQL is empty, is a check PostgreSQL can't enforce, run
	// over the rows of Table.
	App   *table.Check
	Table string
}

// MigrationSQL returns the statements that move tables made by DDL(from)
// to DDL(to) in place (Tribrach.Table.Db.migrate), and the new constraint
// names. Rules a table keeps stay; rules it drops go first, then dropped
// columns and tables; kept constraints are renamed to DDL(to)'s names;
// then, table by table in core's order, new columns (nullable) and new
// rules in core's check order, so PostgreSQL tests them in the order core
// re-inserts rows. Changing a column's kind is not a migration core has.
//
// One difference from core remains: when one migration breaks two new
// rules of a table on different rows, core names the rule the first row
// breaks and PostgreSQL the rule it adds first.
func MigrationSQL(from, to []table.Table) ([]Statement, Names, error) {
	old, _, err := layout(from)
	if err != nil {
		return nil, Names{}, err
	}
	next, names, err := layout(to)
	if err != nil {
		return nil, Names{}, err
	}
	find := func(ls []tableLayout, name string) (tableLayout, bool) {
		for _, l := range ls {
			if l.t.Name == name {
				return l, true
			}
		}
		return tableLayout{}, false
	}
	has := func(l tableLayout, it item) (item, bool) {
		for _, x := range l.items {
			if x.sig() == it.sig() {
				return x, true
			}
		}
		return item{}, false
	}
	var out []Statement
	sql := func(s string) { out = append(out, Statement{SQL: s}) }
	alter := func(t string) string { return "ALTER TABLE " + Ident(t) + " " }

	// Drop removed rules: foreign keys first, since a key one references
	// can't go before it.
	for _, pass := range []func(item) bool{
		func(it item) bool { return it.kind == "fk" },
		func(it item) bool { return it.kind != "fk" },
	} {
		for _, o := range old {
			n, kept := find(next, o.t.Name)
			for _, it := range slices.Backward(o.items) {
				if !pass(it) || it.kind == "app" {
					continue
				}
				if kept {
					if _, same := has(n, it); same {
						continue
					}
				} else if it.kind != "fk" {
					continue // goes with its table
				}
				if it.kind == "notNull" {
					if kept {
						if _, still := n.t.Column(it.col); still {
							sql(alter(o.t.Name) + "ALTER COLUMN " + Ident(it.col) + " DROP NOT NULL")
						}
					}
					continue
				}
				sql(alter(o.t.Name) + "DROP CONSTRAINT " + Ident(it.name))
			}
		}
	}
	for _, o := range old {
		n, kept := find(next, o.t.Name)
		if !kept {
			continue
		}
		for _, c := range o.t.Columns {
			nc, still := n.t.Column(c.Name)
			if !still {
				sql(alter(o.t.Name) + "DROP COLUMN " + Ident(c.Name))
			} else if nc.Kind != c.Kind {
				return nil, names, fmt.Errorf("TRD0501 %s.%s changes kind from %s to %s, which a migration doesn't do; Lean: Tribrach.Table.Db.migrate; fix: add a new column and backfill it", o.t.Name, c.Name, c.Kind, nc.Kind)
			}
		}
	}
	for _, o := range slices.Backward(old) {
		if _, kept := find(next, o.t.Name); !kept {
			sql("DROP TABLE " + Ident(o.t.Name))
		}
	}
	// Rename kept constraints, through a temporary name so no two clash.
	type rename struct{ table, from, to string }
	var renames []rename
	for _, o := range old {
		n, kept := find(next, o.t.Name)
		if !kept {
			continue
		}
		for _, it := range o.items {
			if it.name == "" {
				continue
			}
			if x, same := has(n, it); same && x.name != it.name {
				renames = append(renames, rename{o.t.Name, it.name, x.name})
			}
		}
	}
	for i, r := range renames {
		sql(alter(r.table) + "RENAME CONSTRAINT " + Ident(r.from) + " TO " + Ident(fmt.Sprintf("tribrach migrating %d", i)))
	}
	for i, r := range renames {
		sql(alter(r.table) + "RENAME CONSTRAINT " + Ident(fmt.Sprintf("tribrach migrating %d", i)) + " TO " + Ident(r.to))
	}
	// New tables, columns and rules, in core's order.
	for _, n := range next {
		o, kept := find(old, n.t.Name)
		if !kept {
			sql(n.create())
			continue
		}
		for i, c := range n.t.Columns {
			if _, was := o.t.Column(c.Name); !was {
				sql(alter(n.t.Name) + "ADD COLUMN " + n.cols[i])
			}
		}
		for _, it := range n.items {
			if _, same := has(o, it); same {
				continue
			}
			switch it.kind {
			case "notNull":
				sql(alter(n.t.Name) + "ALTER COLUMN " + Ident(it.col) + " SET NOT NULL")
			case "app":
				c := it.chk
				out = append(out, Statement{App: &c, Table: n.t.Name})
			default:
				sql(alter(n.t.Name) + "ADD CONSTRAINT " + Ident(it.name) + " " + it.def)
			}
		}
	}
	return out, names, nil
}

// Migrate moves the store to new tables in place, in a savepoint: either
// every statement runs, or a refusal (the rule an old row breaks) or an
// error comes back and the store is as it was. The store's connection
// must be able to begin a transaction (a pgx.Conn, pool or Tx).
func (s *Store) Migrate(ctx context.Context, tables []table.Table) error {
	b, ok := s.conn.(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	})
	if !ok {
		return fmt.Errorf("TRD0502 the store's connection can't begin a transaction; Lean: Tribrach.Table.Db.migrate; fix: pass a pgx.Conn, pgxpool.Pool or pgx.Tx to postgres.New")
	}
	stmts, names, err := MigrationSQL(s.tables, tables)
	if err != nil {
		return err
	}
	next, err := New(s.conn, tables)
	if err != nil {
		return err
	}
	tx, err := b.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	after := &Store{tx, tables, names, next.app}
	for _, st := range stmts {
		if st.App != nil {
			t, _ := table.Find(tables, st.Table)
			rows, err := after.rows(ctx, t)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if !st.App.Holds(r) {
					return table.Refusal{Reason: "check", Detail: st.App.ID}
				}
			}
			continue
		}
		if _, err := tx.Exec(ctx, st.SQL); err != nil {
			return after.translate("the migration", err, false)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	*s = *next
	return nil
}
