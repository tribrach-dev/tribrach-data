# tribrach-data

The data pack for [Tribrach](https://github.com/tribrach-dev/tribrach):
what Tribrach knows about real stores, as data. Pre-alpha; nothing is
released yet.

It holds no drivers. It is a Lean package on core that writes, per store:

- `stores/<store>/dialect.json`: how the store spells core's tables and
  reports refusals (`tribrach.store-dialect.v1`);
- `stores/<store>/facets.json`: the operational facets of schema changes, a
  statement catalog, and mappings from existing migration linters onto the
  facets (`tribrach.store-facets.v1`);
- `stores/<store>/plans/*.json`: run plans (`tribrach.store-plan.v1`) made
  by core's plan generator from core's own cases.

The language instruments run the plans. tribrach-go's `tribrach-run` runs
them on PostgreSQL; CI here runs every plan on each supported server and
fails if any case disagrees with core.

| Store | Dialect | Facets and linters | Plans |
| --- | --- | --- | --- |
| PostgreSQL 13 to 17 | `stores/postgres/dialect.json` | `stores/postgres/facets.json`: 10 facets, 12 catalog rules, squawk 2.74 | `tables.json`: core's table suite, 48 cases; `parking.json`: core's parking example, 19 cases; `recovery.json`: its crash and retry schedules, 11 cases; `backfill.json`: its backfill model's schedules, 6 cases; `fills.json`: core's fill suite, 17 cases; `parking-fills.json`: the parking example's minutes, clamped and grace fills, 19 cases; `feed.json`: the event-feed example's shortest race trace, replayed, 3 cases; `charge.json`: the payment-retry example's double charge, 3 cases; `ledger.json`: the ledger-ids example's skipped id, 3 cases; `subscriptions.json`: the parking-subscriptions example's three renewal races and their fix, 6 cases |

Fill plans ask a real server what core's `Tribrach.Conform` answers in
Lean: for each row, the store computes the backfill's value (which must be
core's) and accepts or refuses the new column's checks exactly where core
does, including the rows each case declares must be refused. The dialect's
`fills` templates are its claim that PostgreSQL computes core's expressions;
`max` and `min` test for null first, since `GREATEST` and `LEAST` skip nulls.

`feed.json` is exact reproduction. Core's `examples/event-feed` searches
every interleaving of two writers and a feed consumer, and finds the
shortest one where the consumer skips an entry when numbers come from a
sequence. The plan replays that trace statement by statement, one
connection per operation, so every server reproduces the bug the same way:
`sequence.skips-entry` passes only if PostgreSQL loses entry 1 as the model
does. `locked-counter.same-schedule` replays the same schedule on the fix,
where the second writer's update must block until the first commits, and
then the consumer must get both entries. The example's `REPRO.md` tells
the story.

`charge.json`, `ledger.json` and `subscriptions.json` do the same for more of core's repros,
through one shared replayer (`TribrachData/Postgres/Schedule.lean`): a
design says which statements each step issues, and every expected row
comes from the model.

- `charge.json` (`examples/payment-retry`): two copies of a request with
  the same idempotency key. `check-then-insert.charges-twice` passes only
  if PostgreSQL ends with two charges; on `unique-key.same-schedule` the
  retry's `INSERT … ON CONFLICT DO NOTHING` must block until the first
  commit, then insert nothing.
- `ledger.json` (`examples/ledger-ids`): a rejected posting and a posting.
  `sequence.skips-id` passes only if the ledger ends with id 2 and no id 1;
  on `locked-counter.same-schedule` the posting's update must block until
  the rollback, then take id 1. `sequence.one-at-a-time` shows the
  sequence skips with no concurrency at all.
- `subscriptions.json` (`examples/parking-subscriptions`): a monthly
  renewal that reads the agreement, then charges, raced by a retry, a
  cancel and a withdrawal of consent. `renew.double-charge`,
  `renew.charge-after-cancel` and `renew.charge-without-consent` pass only
  if PostgreSQL ends charged twice, after the cancel, or without consent;
  on each `locked.*.same-schedule` the renewal reads with
  `SELECT … FOR UPDATE`, the other statement must block until its commit,
  and the agreement is charged once.

Findings (`tribrach.findings.v1`) are what a DBA reads before a change.
`stores/postgres/findings/parking.findings.json` is core's parking
backfill findings with PostgreSQL's read-only count and sample queries
(from the dialect's `counts` templates) and each remedy's SQL. The fill
plans run the same queries before every change and check they count
exactly the rows core's new table refuses. To count a real database and
get each finding's verdict there, use tribrach-go's `tribrach-count`:

```sh
cd store/postgres   # in tribrach-go
go run ./cmd/tribrach-count -url "$DATABASE_URL" -database staging \
  -findings ../../../tribrach-data/stores/postgres/findings/parking.findings.json -out staging.counts.json
```

On a table holding one session from the app, one that ends as it starts
and one that expires at the end of 9999, it reports `sessions.minutes`
blocked (2 of 3 rows) and `sessions.grace_until` blocked (1 of 3).

`examples/linter-postgres` works the linter path end to end: squawk's
report on a set of migrations becomes evidence claims and statement findings, and a probe plan
checks the catalog's locks and rewrites on each server.

## Working on it

```sh
lake build
lake exe stores          # check the committed files
lake exe stores write    # rewrite them after changing a dialect or the core pin
```

Core is pinned in `lakefile.toml` (`lake update tribrach` after changing the
rev); the runner is pinned in `tools/TRIBRACH_GO_REV`. To run a plan
yourself, from a tribrach-go checkout:

```sh
cd store/postgres
go run ./cmd/tribrach-run -url "$DATABASE_URL" \
  -dialect ../../../tribrach-data/stores/postgres/dialect.json \
  -plan ../../../tribrach-data/stores/postgres/plans/tables.json
```

Formats come from core first; this repository never defines its own.
