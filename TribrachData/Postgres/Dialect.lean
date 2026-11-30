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
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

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
    locks := "SELECT mode FROM pg_locks WHERE locktype = 'relation' AND relation = $1::regclass AND granted ORDER BY mode"
    rewrite := "SELECT pg_relation_filenode($1::regclass)"
    invalidIndexes := "SELECT indexrelid::regclass::text FROM pg_index WHERE NOT indisvalid ORDER BY 1" } }

#guard dialect.issues.isEmpty

end TribrachData.Postgres
