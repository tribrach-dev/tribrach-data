import Tribrach.StoreDialect

/-!
# PostgreSQL

How PostgreSQL spells core's tables (`tribrach.store-dialect.v1`), checked
by running the plans in `stores/postgres/plans` on each supported server.

* Instants are `BIGINT` seconds and JSON columns `JSONB`.
* Patterns go to the server's `~` operator only where its regular
  expressions read core's regex the same way; the calendar patterns
  (`dateTime`, `instant`) also check dates, so they stay with the app.
* Constraints are named explicitly, so refusals map back without depending
  on the server's own naming. A not-null failure is reported by column, as
  `<table>.<column>`.
* Text keys sort with `COLLATE "C"`, which is code-point order for UTF-8.
* Fills: `bigint` arithmetic, and `/` on integers truncates toward zero as
  core's `Expr.eval` does. `GREATEST` and `LEAST` skip nulls, so `max` and
  `min` test for null first: core's value is null when either side is.
* Probes: `locks` gives the strongest lock mode granted on a table, to any
  session. `rewrite` says whether a table's storage was rewritten since the
  session saved `relfilenode`s with `snapshot` (a rewrite gives the table a
  new one), so a plan runs `snapshot` before the statement it probes.
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

/-- What a plan runs, on the session it probes, before a statement whose
rewrite it asks about. -/
def snapshot : String :=
  "CREATE TEMP TABLE tribrach_snapshot AS SELECT oid, relfilenode FROM pg_class WHERE relkind IN ('r', 'p', 'm')"

def dialect : StoreDialect := {
  store := "postgres", id := "postgres.v1", servers := ">=13 <18"
  ident := ⟨"\"", "\"", "\"\""⟩, literal := ⟨"'", "'", "''"⟩
  types := { bool := "BOOLEAN", int := "BIGINT", text := "TEXT", instant := "BIGINT", json := "JSONB" }
  templates := {
    createTable := "CREATE TABLE {table} ({items})", itemSep := ", "
    column := "{column} {type}{notNull}", notNull := " NOT NULL"
    primaryKey := "CONSTRAINT {name} PRIMARY KEY ({columns})"
    unique := "CONSTRAINT {name} UNIQUE ({columns})"
    foreignKey := "CONSTRAINT {name} FOREIGN KEY ({columns}) REFERENCES {refTable} ({refColumns}) ON DELETE {onDelete}"
    check := "CONSTRAINT {name} CHECK ({expr})"
    insert := "INSERT INTO {table} ({columns}) VALUES ({values})", delete := "DELETE FROM {table} WHERE {key}"
    select := "SELECT {columns} FROM {table} ORDER BY {order}", param := "${n}", keyEq := "{column} = {param}"
    orderBy := "{column}", orderText := "{column} COLLATE \"C\""
    listSep := ", ", conj := " AND ", boolFalse := "FALSE", boolTrue := "TRUE" }
  onDelete := { restrict := "RESTRICT", cascade := some "CASCADE", setNull := some "SET NULL" }
  naming := {
    check := "{table}_c{n}", primaryKey := "{table}_pkey", unique := "{table}_u{n}"
    foreignKey := "{table}_f{n}", notNull := "{table}.{column}", maxLength := some 63 }
  checks := {
    range := some ⟨"{column} >= {min}", "{column} <= {max}"⟩
    length := some ⟨"char_length({column}) >= {min}", "char_length({column}) <= {max}"⟩
    multipleOf := some "{column} % {n} = 0"
    pattern := some ⟨["hex8", "hex16", "hex40", "hex64", "slug", "upperAlnum", "ownerRepo", "relPath", "uri",
      "decimal"], "{column} ~ {regex}"⟩
    oneOf := some "{column} IN ({values})"
    equals := some "{column} = {value}" }
  errors := [
    { code := "23514", reason := "check", kind := some "check" },
    { code := "23502", reason := "check", kind := some "notNull" },
    { code := "23505", reason := "primary-key" },
    { code := "23505", reason := "unique" },
    { code := "23503", on := "insert", reason := "foreign-key" },
    { code := "23503", on := "delete", reason := "restrict" },
    { code := "42703", reason := "unknown-column", lookup := false },
    { code := "42P01", reason := "unknown-table", lookup := false }]
  probes := {
    locks := "SELECT mode FROM pg_locks WHERE locktype = 'relation' AND relation = $1::regclass AND granted " ++
      "ORDER BY array_position(ARRAY['AccessShareLock', 'RowShareLock', 'RowExclusiveLock', " ++
      "'ShareUpdateExclusiveLock', 'ShareLock', 'ShareRowExclusiveLock', 'ExclusiveLock', 'AccessExclusiveLock'], mode) DESC LIMIT 1"
    rewrite := "SELECT c.relfilenode <> s.relfilenode FROM pg_class c JOIN tribrach_snapshot s ON s.oid = c.oid " ++
      "WHERE c.oid = $1::regclass"
    invalidIndexes := "SELECT indexrelid::regclass::text FROM pg_index WHERE NOT indisvalid ORDER BY 1" }
  fills := some {
    addColumn := "ALTER TABLE {table} ADD COLUMN {column} {type}"
    update := "UPDATE {table} SET {column} = {expr}"
    addCheck := "ALTER TABLE {table} ADD CONSTRAINT {name} CHECK ({expr})"
    setNotNull := "ALTER TABLE {table} ALTER COLUMN {column} SET NOT NULL"
    add := "({a} + {b})", sub := "({a} - {b})", mul := "({a} * {b})", div := "({a} / {n})"
    max := "(CASE WHEN {a} IS NULL OR {b} IS NULL THEN NULL ELSE GREATEST({a}, {b}) END)"
    min := "(CASE WHEN {a} IS NULL OR {b} IS NULL THEN NULL ELSE LEAST({a}, {b}) END)"
    null := "NULL" }
  counts := some {
    count := "SELECT count(*) AS rows, count(*) FILTER (WHERE {failing}) AS failing FROM {table}"
    sample := "SELECT {columns} FROM {table} WHERE {failing} ORDER BY {order} LIMIT {n}"
    isNull := "{value} IS NULL", fails := "NOT COALESCE({check}, TRUE)", disj := " OR " } }

#guard dialect.issues.isEmpty

end TribrachData.Postgres
