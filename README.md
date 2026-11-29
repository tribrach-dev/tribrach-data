# tribrach-data

The data pack for [Tribrach](https://github.com/tribrach-dev/tribrach):
store adapters, operation replay against real stores, and data contracts.
Pre-alpha; nothing is released yet.

## PostgreSQL adapter

Core describes tables in Lean (`Tribrach.Table`): columns, named checks,
keys and foreign keys with delete rules, and the reference behaviour of
inserts and deletes. The `postgres` package creates those tables in
PostgreSQL and runs the same steps there. It only translates: PostgreSQL's
integrity errors become core's refusals (`check` with the check's id,
`primary-key`, `unique`, `foreign-key`, `restrict`, `unknown-column`).

```go
spec, _ := table.Read(data)                       // a tables file from Lean
store, _ := postgres.Create(ctx, conn, spec.Tables)
err := store.Insert(ctx, "sessions", row)          // nil, a table.Refusal, or a database error
```

**Who enforces what.** `postgres.Capabilities` lists what the store
enforces: not null, ranges, multiples, lengths (in code points), allowed
values, constants, keys, delete rules, and every core pattern except the
calendar ones, as `CHECK (col COLLATE "C" ~ regex)`. Everything else (a
calendar pattern such as `instant`, a pattern core doesn't name, the shape of
a JSON column) is run in Go before the row is sent (`table.Split`, core's
`split`). Core proves the two halves together accept exactly the rows the
table accepts.

```sh
go run ./cmd/tribrach-data postgres ddl   tables.json   # CREATE TABLE statements
go run ./cmd/tribrach-data postgres split tables.json   # which checks run where
```

**Conformance.** `go test ./postgres` runs every case of core's
`tests/conformance/tables.json` against a real database and must reach the
same rows, or refuse the same step for the same reason. It also checks each
pattern the store claims against core's `patterns.json`. Set
`TRIBRACH_POSTGRES_URL` to run it; CI uses a PostgreSQL 16 service
container.

Known limits, each a store fact rather than a rule:

- SQL tables have no row order, so rows compare in primary-key order
  (core lists them in insertion order).
- When one row breaks several checks, the decoder half runs first and the
  store reports `NOT NULL` before its `CHECK`s, so the check named can
  differ from core's first; the reason is the same. Core's cases break one
  check at a time.
- PostgreSQL `text` can't hold U+0000; such a value is an error
  (`TRD0304`), not a refusal.

## DDL operational risk

A migration can keep every data rule and still stop the application: a
statement may lock the table against reads and writes while it rewrites or
scans it, refuse to run in a transaction block, or leave an invalid index
behind when it fails. `postgres.Classify` (and `ClassifyAll` for a file)
says, per statement and per PostgreSQL major (13 to 17), which table locks
it takes, whether it rewrites, scans or only changes metadata, whether it
may run in a transaction block, and what a failure leaves. A statement the
catalog doesn't describe is `unknown`, never safe.

```sh
go run ./cmd/tribrach-data postgres risk 16 migration.sql   # tribrach.evidence.v1
```

Each statement becomes a claim that it "runs while the application serves
traffic": `refuted` when it holds a lock that blocks writes for a scan or
rewrite (`SET NOT NULL`, a valid `CHECK` or foreign key, `CREATE INDEX`, a
volatile default, most type changes), `assumed` when it locks only briefly
(it still queues every later query while it waits, so it rests on
`lock_timeout` and no long transactions), `unknown` otherwise. `ClassifyAll`
follows the usual safe sequence: `CHECK (col IS NOT NULL) NOT VALID`, then
`VALIDATE CONSTRAINT`, then `SET NOT NULL` without a scan.

The facts come from PostgreSQL's documentation; `go test ./postgres` checks
them on a real server: the locks each statement holds (from `pg_locks`),
which statements rewrite the table (its file node changes), that `CREATE
INDEX CONCURRENTLY` can't run in a transaction block, that a failed
concurrent build leaves an `INVALID` index (`postgres.InvalidIndexes`
reports it with the fix, `TRD0601`), and the lock queue: a metadata-only
`ALTER TABLE` waiting behind a long transaction makes a plain `SELECT` time
out, and with `lock_timeout` it gives up instead. Lock duration, table size
and replication lag are runtime facts this doesn't measure.

## Diagnostics

| Code | Meaning |
| --- | --- |
| TRD0101 | The tables file can't be read |
| TRD0201 | A column kind PostgreSQL has no type for |
| TRD0202 | A check with no SQL form |
| TRD0203 | An unknown delete rule |
| TRD0301 | PostgreSQL refused to create a table |
| TRD0302 | A step names a table the store doesn't have |
| TRD0303 | A delete on a table without a primary key |
| TRD0304 | Text holding U+0000 |
| TRD0305 | A value of the wrong kind for its column |
| TRD0306 | A database error that isn't one of core's refusals |
| TRD0401 | Tests need `TRIBRACH_POSTGRES_URL` (CI sets `TRIBRACH_REQUIRE_POSTGRES`) |
| TRD0402 | `postgres/testdata/tables.sql` is out of date |

## Licence

Apache-2.0. See [LICENSE](LICENSE) and [CONTRIBUTING.md](CONTRIBUTING.md).
