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
`primary-key`, `unique`, `foreign-key`, `restrict`, `unknown-column`,
`unknown-table`).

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
go run ./cmd/tribrach-data postgres migrate tables.json tables expand   # ALTER statements
```

**Migrations.** Core's `Db.migrate` moves a store to new tables: kept
columns keep their values, new ones start null, and every row must pass the
new rules as if inserted again. `store.Migrate` does that in place with
`ALTER TABLE` (`postgres.MigrationSQL`): it drops rules the tables lose,
adds new columns and rules in core's check order, and runs new decoder
checks over the stored rows, all in a savepoint, so a refusal (the rule an
old row breaks) leaves the store as it was. A case's `migrate` step names
one of the tables file's `versions`.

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
- When one migration breaks two new rules of a table on different rows,
  core names the rule the first row breaks, PostgreSQL the rule it adds
  first. A migration never changes a column's kind (`TRD0501`).

## Example: persisted parking sessions

`examples/parking-postgres` replays core's `examples/parking-postgres`
export on PostgreSQL: the rows core's model stores for some requests, and
rows a faulty writer might send. Two invariants span rows or columns, so no
constraint holds them: a session's authorization has its amount and
currency, and its expiry and charge follow from its zone and length. After
each model case a query looks for stored sessions that break them.

It also replays the version 2 migration (EV charging, shipped as expand
then contract with a rollback) with version 1 and 2 writers in each phase:
the ALTER statements must give the rows core's reference store gives, and
be refused where it refuses (a version 2 writer before expand, a version 1
writer after contract, contract while an old session has no answer).

And it replays core's crash schedules for the keyed recovery design
(`ParkingStore/Recovery.lean`): the writes a service makes when workers
crash after starting, after paying or after committing, when clients retry
and when a reconciler settles a request. PostgreSQL must end each with the
model's rows, and its unique keys must refuse a second session or a second
authorization for one request: the store facts core's proofs assume. A
test also kills a commit transaction before COMMIT and checks that none of
its writes land.

```sh
TRIBRACH_POSTGRES_URL=postgres://… go run ./examples/parking-postgres/cmd/parking-report
```

prints a `tribrach.evidence.v1` report with the claims core's own report
leaves `unknown`, now `tested`, or `refuted` with the failing cases. A
database failure leaves a claim `unknown`: it says nothing about the
rules.

## Diagnostics

| Code | Meaning |
| --- | --- |
| TRD0101 | The tables file can't be read |
| TRD0201 | A column kind PostgreSQL has no type for |
| TRD0202 | A check with no SQL form |
| TRD0203 | An unknown delete rule |
| TRD0301 | PostgreSQL refused to create a table |
| TRD0302 | (retired: a step naming a table the store doesn't have is now the `unknown-table` refusal) |
| TRD0303 | A delete on a table without a primary key |
| TRD0304 | Text holding U+0000 |
| TRD0305 | A value of the wrong kind for its column |
| TRD0306 | A database error that isn't one of core's refusals |
| TRD0401 | Tests need `TRIBRACH_POSTGRES_URL` (CI sets `TRIBRACH_REQUIRE_POSTGRES`) |
| TRD0402 | `postgres/testdata/tables.sql` or `migrate.sql` is out of date |
| TRD0403 | A case's outcome on the database differs from core's |
| TRD0501 | A migration changes a column's kind |
| TRD0502 | `Migrate` on a connection that can't begin a transaction |
| TRD0503 | `postgres migrate` names a version the file doesn't have |

## Licence

Apache-2.0. See [LICENSE](LICENSE) and [CONTRIBUTING.md](CONTRIBUTING.md).
