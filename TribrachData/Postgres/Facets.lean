import Tribrach.StoreFacets

/-!
# PostgreSQL facets

What matters operationally about a schema change on PostgreSQL
(`tribrach.store-facets.v1`):

* `facets`: the properties a migration review cares about, each with the
  statement a `tested` claim makes and the safer form when there is one;
* `rules`: a keyword catalog for when no server is at hand. A lock value is
  the strongest lock mode PostgreSQL grants on the changed table while the
  statement runs, as `pg_locks` names it, and `rewrite` is whether the
  table's storage is rewritten. The probe plan in
  `examples/linter-postgres` checks both on each supported server;
* `linters`: squawk's rules mapped onto the facets, and where its JSON
  report keeps each finding, so a project's squawk run becomes evidence.

The catalog matches keywords, not a parse, so it describes the usual form
of each statement. For example, a column type change is listed as a
rewrite, though a binary-coercible change (such as `varchar(10)` to `text`)
isn't one; the probes are the check for a project's actual statements.
-/

namespace TribrachData.Postgres

open Tribrach StoreFacets

def facets : StoreFacets := {
  facets := [
    { id := "lock", statement := "each statement takes the lock the catalog lists for it, and no stronger one" },
    { id := "rewrite", statement := "no statement rewrites a whole table"
      safer := some "add a new column, backfill it in batches, then switch over" },
    { id := "blocks-reads", statement := "no statement blocks reads (ACCESS EXCLUSIVE) for longer than a catalog change"
      safer := some "split the change so the long part runs under a weaker lock" },
    { id := "blocks-writes", statement := "no statement blocks writes while it scans or builds"
      safer := some "use the online form (CONCURRENTLY, or NOT VALID then VALIDATE)" },
    { id := "validation", statement := "new constraints don't scan existing rows while blocking writes"
      safer := some "add the constraint NOT VALID, then VALIDATE CONSTRAINT in a later step" },
    { id := "online-index", statement := "indexes build without blocking writes"
      safer := some "CREATE INDEX CONCURRENTLY, outside a transaction" },
    { id := "required-column", statement := "new NOT NULL columns can be added to tables that already have rows"
      safer := some "add the column with a constant DEFAULT, or nullable, backfill, then SET NOT NULL" },
    { id := "lock-timeout", statement := "statements that take strong locks set lock_timeout first, so they can't queue behind long transactions"
      safer := some "SET lock_timeout = '2s' before the statement" },
    { id := "statement-timeout", statement := "slow statements run under a statement_timeout"
      safer := some "SET statement_timeout before the statement" },
    { id := "rerunnable", statement := "a migration that fails part way can be run again"
      safer := some "use IF NOT EXISTS / IF EXISTS, or run the migration in one transaction" }]
  rules := [
    { id := "add-column", store := "postgres", keywords := ["ALTER TABLE", "ADD COLUMN"]
      excluding := ["DEFAULT", "NOT NULL"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"rewrite", "no"⟩] },
    { id := "add-required-column", store := "postgres", keywords := ["ALTER TABLE", "ADD COLUMN", "NOT NULL"]
      excluding := ["DEFAULT"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"rewrite", "no"⟩, ⟨"required-column", "fails-on-rows"⟩] },
    { id := "add-column-default", store := "postgres", since := some 11, keywords := ["ALTER TABLE", "ADD COLUMN", "DEFAULT"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"rewrite", "no"⟩] },
    { id := "add-column-default-before-11", store := "postgres", before := some 11
      keywords := ["ALTER TABLE", "ADD COLUMN", "DEFAULT"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"rewrite", "yes"⟩] },
    { id := "create-index", store := "postgres", keywords := ["CREATE", "INDEX"], excluding := ["CONCURRENTLY"]
      values := [⟨"lock", "ShareLock"⟩, ⟨"online-index", "no"⟩] },
    { id := "create-index-concurrently", store := "postgres", keywords := ["CREATE", "INDEX", "CONCURRENTLY"]
      values := [⟨"lock", "ShareUpdateExclusiveLock"⟩, ⟨"online-index", "yes"⟩] },
    { id := "add-check", store := "postgres", keywords := ["ALTER TABLE", "ADD CONSTRAINT", "CHECK"]
      excluding := ["NOT VALID"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"validation", "in-place"⟩] },
    { id := "add-check-not-valid", store := "postgres", keywords := ["ALTER TABLE", "ADD CONSTRAINT", "CHECK", "NOT VALID"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"validation", "deferred"⟩] },
    { id := "add-foreign-key", store := "postgres", keywords := ["ALTER TABLE", "ADD CONSTRAINT", "FOREIGN KEY"]
      excluding := ["NOT VALID"]
      values := [⟨"lock", "ShareRowExclusiveLock"⟩, ⟨"validation", "in-place"⟩] },
    { id := "validate-constraint", store := "postgres", keywords := ["ALTER TABLE", "VALIDATE CONSTRAINT"]
      values := [⟨"lock", "ShareUpdateExclusiveLock"⟩, ⟨"validation", "online"⟩] },
    { id := "alter-column-type", store := "postgres", keywords := ["ALTER TABLE", "ALTER COLUMN", "TYPE"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"rewrite", "yes"⟩] },
    { id := "set-not-null", store := "postgres", keywords := ["ALTER TABLE", "ALTER COLUMN", "SET NOT NULL"]
      values := [⟨"lock", "AccessExclusiveLock"⟩, ⟨"rewrite", "no"⟩, ⟨"validation", "in-place"⟩] }]
  linters := [
    { tool := "squawk", versions := ">=2.74 <3", store := "postgres"
      -- squawk numbers lines from 0.
      report := { file := "file", line := "line", rule := "rule_name", message := "message", lineBase := 0 }
      rules := [
        ⟨"adding-required-field", ["required-column"]⟩,
        ⟨"adding-not-nullable-field", ["validation", "blocks-reads"]⟩,
        ⟨"adding-foreign-key-constraint", ["validation", "blocks-writes"]⟩,
        ⟨"constraint-missing-not-valid", ["validation", "blocks-writes"]⟩,
        ⟨"require-concurrent-index-creation", ["online-index", "blocks-writes"]⟩,
        ⟨"changing-column-type", ["rewrite", "blocks-reads"]⟩,
        ⟨"require-lock-timeout", ["lock-timeout"]⟩,
        ⟨"require-statement-timeout", ["statement-timeout"]⟩,
        ⟨"prefer-robust-stmts", ["rerunnable"]⟩] }] }

#guard facets.issues.isEmpty

end TribrachData.Postgres
