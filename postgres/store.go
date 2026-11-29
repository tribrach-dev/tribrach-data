package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tribrach-dev/tribrach-data/table"
)

// A Conn is what the store needs from a connection: pgx.Conn, pgxpool.Pool
// and pgx.Tx all have it.
type Conn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// A Store runs core's steps against PostgreSQL tables made by DDL.
type Store struct {
	conn   Conn
	tables []table.Table
	names  Names
	// app holds, per table, the checks the app's decoders run.
	app map[string][]table.Check
}

// New makes a store for tables that already exist with the statements DDL
// returns.
func New(conn Conn, tables []table.Table) (*Store, error) {
	_, names, err := DDL(tables)
	if err != nil {
		return nil, err
	}
	app := map[string][]table.Check{}
	for _, t := range tables {
		_, app[t.Name] = table.Split(t.Checks, Capabilities)
	}
	return &Store{conn, tables, names, app}, nil
}

// Create runs DDL's statements and returns a store for the new tables.
func Create(ctx context.Context, conn Conn, tables []table.Table) (*Store, error) {
	stmts, _, err := DDL(tables)
	if err != nil {
		return nil, err
	}
	for _, s := range stmts {
		if _, err := conn.Exec(ctx, s); err != nil {
			return nil, fmt.Errorf("TRD0301 PostgreSQL refused the table: %w; fix: check the database is PostgreSQL 13 or later and the role may create tables", err)
		}
	}
	return New(conn, tables)
}

func (s *Store) table(name string) (table.Table, error) {
	for _, t := range s.tables {
		if t.Name == name {
			return t, nil
		}
	}
	return table.Table{}, table.Refusal{Reason: "unknown-table", Detail: name}
}

// Insert adds a row. A refusal (a broken check, a duplicate key, a missing
// target) comes back as a table.Refusal with Step 0; any other error is
// the database's, not the rules'.
func (s *Store) Insert(ctx context.Context, name string, row table.Row) error {
	t, err := s.table(name)
	if err != nil {
		return err
	}
	if c, bad := t.UnknownColumn(row); bad {
		return table.Refusal{Reason: "unknown-column", Detail: c}
	}
	if c, broken := table.FirstBroken(s.app[name], row); broken {
		return table.Refusal{Reason: "check", Detail: c.ID}
	}
	var cols, marks []string
	var args []any
	for _, c := range t.Columns {
		v, ok := row[c.Name]
		if !ok {
			continue
		}
		cols = append(cols, Ident(c.Name))
		arg, err := encode(c, v)
		if err != nil {
			return err
		}
		args = append(args, arg)
		marks = append(marks, fmt.Sprintf("$%d", len(args)))
	}
	sql := "INSERT INTO " + Ident(name) + " DEFAULT VALUES"
	if len(cols) > 0 {
		sql = "INSERT INTO " + Ident(name) + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
	}
	_, err = s.conn.Exec(ctx, sql, args...)
	return s.translate(name, err, false)
}

// Delete removes the row with this primary key, if there is one, and
// applies the delete rules of every foreign key that references it.
func (s *Store) Delete(ctx context.Context, name string, key table.Row) error {
	t, err := s.table(name)
	if err != nil {
		return err
	}
	var conds []string
	var args []any
	for _, k := range t.PrimaryKey {
		c, _ := t.Column(k)
		arg, err := encode(c, key[k])
		if err != nil {
			return err
		}
		args = append(args, arg)
		conds = append(conds, fmt.Sprintf("%s = $%d", Ident(k), len(args)))
	}
	if len(conds) == 0 {
		return fmt.Errorf("TRD0303 %s has no primary key to delete by; Lean: Tribrach.Table.Db.delete", name)
	}
	_, err = s.conn.Exec(ctx, "DELETE FROM "+Ident(name)+" WHERE "+strings.Join(conds, " AND "), args...)
	return s.translate(name, err, true)
}

// Rows reads every row of a table, ordered by primary key, leaving null
// columns out as core's outcomes do.
func (s *Store) Rows(ctx context.Context, name string) ([]table.Row, error) {
	t, err := s.table(name)
	if err != nil {
		return nil, err
	}
	return s.rows(ctx, t)
}

// Tables are the tables the store has now.
func (s *Store) Tables() []table.Table { return s.tables }

func (s *Store) rows(ctx context.Context, t table.Table) ([]table.Row, error) {
	var sel []string
	for _, c := range t.Columns {
		if c.Kind == table.JSON {
			sel = append(sel, Ident(c.Name)+"::text")
		} else {
			sel = append(sel, Ident(c.Name))
		}
	}
	order := ""
	if len(t.PrimaryKey) > 0 {
		order = " ORDER BY " + idents(t.PrimaryKey)
	}
	rs, err := s.conn.Query(ctx, "SELECT "+strings.Join(sel, ", ")+" FROM "+Ident(t.Name)+order)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []table.Row
	for rs.Next() {
		vals, err := rs.Values()
		if err != nil {
			return nil, err
		}
		r := table.Row{}
		for i, c := range t.Columns {
			v := vals[i]
			if v == nil {
				continue
			}
			if c.Kind == table.JSON {
				d := json.NewDecoder(bytes.NewReader([]byte(v.(string))))
				d.UseNumber()
				var j any
				if err := d.Decode(&j); err != nil {
					return nil, err
				}
				v = table.Normalize(j)
			}
			r[c.Name] = v
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

func encode(c table.Column, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	ok := false
	switch c.Kind {
	case table.Bool:
		_, ok = v.(bool)
	case table.Int, table.Instant:
		_, ok = v.(int64)
	case table.Text:
		var s string
		s, ok = v.(string)
		if ok && strings.ContainsRune(s, 0) {
			return nil, fmt.Errorf("TRD0304 %s holds U+0000, which PostgreSQL text can't store; fix: reject it in the app's decoder", c.Name)
		}
	case table.JSON:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return string(b), nil
	}
	if !ok {
		return nil, fmt.Errorf("TRD0305 %s is a %s column but the value is %T; Lean: Tribrach.Table.Kind; fix: decode the value to the column's kind first", c.Name, c.Kind, v)
	}
	return v, nil
}

// translate turns PostgreSQL's integrity errors into core's refusals by
// constraint name. Anything else is returned as it is.
func (s *Store) translate(name string, err error, deleting bool) error {
	if err == nil {
		return nil
	}
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch pg.Code {
	case "23502": // not_null_violation
		if id, ok := s.names.NotNull[pg.TableName+"."+pg.ColumnName]; ok {
			return table.Refusal{Reason: "check", Detail: id}
		}
	case "23514": // check_violation
		if id, ok := s.names.Checks[pg.ConstraintName]; ok {
			return table.Refusal{Reason: "check", Detail: id}
		}
	case "23505": // unique_violation
		if r, ok := s.names.Keys[pg.ConstraintName]; ok {
			return r
		}
	case "23503", "23001": // foreign_key_violation, restrict_violation
		if r, ok := s.names.ForeignKeys[pg.ConstraintName]; ok {
			if deleting {
				return r[1]
			}
			return r[0]
		}
	}
	return fmt.Errorf("TRD0306 PostgreSQL error on %s that isn't one of core's refusals: %w", name, err)
}
