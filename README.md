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

## Example: persisted parking sessions

`examples/parking-postgres` replays core's `examples/parking-postgres`
export on PostgreSQL: the rows core's model stores for some requests, and
rows a faulty writer might send. Two invariants span rows or columns, so no
constraint holds them: a session's authorization has its amount and
currency, and its expiry and charge follow from its zone and length. After
each model case a query looks for stored sessions that break them.

```sh
TRIBRACH_POSTGRES_URL=postgres://… go run ./examples/parking-postgres/cmd/parking-report
```

prints a `tribrach.evidence.v1` report with the claims core's own report
leaves `unknown`, now `tested`, or `refuted` with the failing cases. A
database failure leaves a claim `unknown`: it says nothing about the
rules.

### Backfill under concurrent writes

`backfill.go` runs core's backfill model (`ParkingStore/Backfill.lean`) as
SQL: a worker fills a new column chunk by chunk (read, one UPDATE, a
marker in its own transaction) while the application inserts and extends
sessions. The tests show on PostgreSQL what core finds by search and
proves:

- an unguarded UPDATE puts an extension's old length back (the lost
  update); with `WHERE version = $read` it doesn't;
- a guarded UPDATE racing an open extension waits for the row, re-checks
  its WHERE against the committed row and skips it (READ COMMITTED);
- a worker that dies before storing the marker is resumed by the next one,
  which writes the chunk again harmlessly and finishes;
- after the marker reaches the end, a version 1 writer still running
  leaves rows the validation query finds (`Unvalidated`), so `Contract`
  refuses (`TRD0701`); `SET NOT NULL` alone would catch the missing value
  but not the stale one.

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
| TRD0403 | A case's outcome on the database differs from core's |
| TRD0701 | A backfilled column isn't validated, so it can't be made required |

## Licence

Apache-2.0. See [LICENSE](LICENSE) and [CONTRIBUTING.md](CONTRIBUTING.md).
