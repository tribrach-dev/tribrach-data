# Linter example: squawk on PostgreSQL migrations

A worked example of turning a migration linter a project already runs into
Tribrach evidence, and of checking the facet catalog on a real server.

`migrations/` holds eleven neutral migrations (two tables, `items` and
`orders`), from risky forms to the safe way to build an index.

## 1. The linter's report becomes claims

`squawk.json` is squawk 2.74.0's own report:

```sh
squawk --reporter json migrations/*.sql > squawk.json
```

`stores/postgres/facets.json` maps squawk's rules onto facets (rewrite,
blocks-reads, blocks-writes, validation, online-index, required-column,
lock-timeout, statement-timeout, rerunnable) and says where squawk's JSON
keeps each finding. Core's `Linter.claims` reads the report with that
mapping alone, with no squawk-specific code, and writes
`expected/squawk.evidence.json` (`tribrach.evidence.v1`). That file has one
claim per facet and migration: refuted when squawk flagged that file for
that facet, with squawk's message and the safer form, and tested otherwise.

For example, `009_column_type.sql` refutes `rewrite` and `blocks-reads`, and
`011_index_the_safe_way.sql` is tested on every facet. Findings whose rule
the mapping doesn't cover (`prefer-bigint-over-int`) are listed in
`expected/notes.json` and make no claim.

The same report, through `Linter.findings`, gives `expected/findings.json`
(`tribrach.findings.v1`): one statement finding per flagged statement,
located by file and line, refuted, needing a decision, with the facet's
safer form as a remedy. tribrach-go's `tribrach-go claims -findings`
writes the same file.

## 2. A real server checks the catalog

The facet catalog says, per statement, the strongest lock PostgreSQL takes
and whether it rewrites the table. `expected/probes.plan.json` is a run
plan that checks it. For each statement the catalog knows, a case applies
the migrations before it, then in a transaction runs the statement and asks
a second session for the strongest lock granted on the table. It also asks
whether the table's storage changed since just before the statement, then
rolls back. CI runs it on PostgreSQL 13 to 17:

```sh
tribrach-run -dialect stores/postgres/dialect.json -plan examples/linter-postgres/expected/probes.plan.json
```

The first run on PostgreSQL 16 corrected the catalog in two places:

- adding a foreign key also takes `AccessShareLock` while it validates;
- a column type change also rebuilds the table's indexes under `ShareLock`.

So the probe now asks for the strongest lock only. Statements that can't
run in a transaction (`CONCURRENTLY`) or change no existing table are left
out, and listed in `expected/notes.json`.

## Regenerating

From the repository root, `lake exe stores write` rewrites `expected/`.
CI reruns squawk at the version in `SQUAWK_VERSION`, fails if its report
differs from `squawk.json`, and fails if `expected/` is stale.
