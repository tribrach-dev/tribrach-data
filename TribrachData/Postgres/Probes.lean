import Tribrach.StorePlan
import TribrachData.Postgres.Dialect
import TribrachData.Postgres.Facets

/-!
# Probing the catalog

`probePlan` turns migration statements into a run plan that checks the
facet catalog on a real server. For each statement the catalog knows, a
case applies the statements before it, then in a transaction runs the
statement, asks a second session for the strongest lock granted on the
table, asks whether the table was rewritten since just before the
statement, and rolls back. What must be seen is what the catalog says: its
strongest lock mode, and `rewrite` yes or no.

Statements that can't run in a transaction (`CONCURRENTLY`) and statements
the catalog doesn't know are left out, and listed by `unprobed`.
-/

namespace TribrachData.Postgres

open Lean Tribrach StorePlan StoreFacets

/-- A migration file's statements, split on `;`. -/
def strip (s : String) : String :=
  String.ofList ((s.toList.dropWhile Char.isWhitespace).reverse.dropWhile Char.isWhitespace).reverse

def statements (text : String) : List String :=
  (text.splitOn ";").map strip |>.filter (!·.isEmpty)

/-- The table a statement changes: the name after `ALTER TABLE`, or after
`ON` in `CREATE INDEX`. -/
def target (stmt : String) : Option String :=
  let words := (normalize stmt).splitOn " "
  let orig := ((stmt.map fun c => if c.isWhitespace then ' ' else c).splitOn " ").filter (!·.isEmpty)
  let name (i : Nat) := orig[i]?.map fun w => ((w.splitOn "(").head!.splitOn ";").head!
  match words with
  | "ALTER" :: "TABLE" :: _ => name 2
  | "CREATE" :: _ => (words.idxOf? "ON").bind fun i => name (i + 1)
  | _ => none

/-- PostgreSQL's table lock modes, weakest first. -/
def lockModes : List String :=
  ["AccessShareLock", "RowShareLock", "RowExclusiveLock", "ShareUpdateExclusiveLock", "ShareLock",
   "ShareRowExclusiveLock", "ExclusiveLock", "AccessExclusiveLock"]

/-- The catalog's strongest lock mode and rewrite answer for a statement. -/
def expected (major : Nat) (stmt : String) : List String × Option Bool :=
  let vals := (facets.classify "postgres" major stmt).flatMap (·.2)
  let locks := (vals.filter (·.facet == "lock")).map (·.value)
  let strongest := (lockModes.reverse.find? locks.contains).toList
  let rewrite := (vals.find? (·.facet == "rewrite")).map (·.value == "yes")
  (strongest, rewrite)

def probeable (stmt : String) : Bool :=
  !(normalize stmt).contains "CONCURRENTLY"

/-- A run plan probing each statement the catalog knows, for one server
major (the catalog's rules depend on it). -/
def probePlan (major : Nat) (files : List (String × String)) : Plan :=
  let all := files.flatMap fun (f, text) => (statements text).zipIdx 1 |>.map fun (s, i) => (f, i, s)
  let cases := (all.zipIdx 0).filterMap fun ((f, i, s), n) => do
    guard (probeable s)
    let t ← target s
    let (locks, rewrite) := expected major s
    guard (!locks.isEmpty)
    let before := (all.take n).map (·.2.2)
    let c : StorePlan.Case := {
      id := s!"{f}#{i}", about := s
      sessions := ["main", "observer"]
      steps := [
        { action := .sql snapshot },
        { action := .begin },
        { action := .sql s },
        { session := "observer", action := .probe "locks" [Json.str t]
          expect := .value (Json.arr (locks.map Json.str).toArray) }] ++
        (rewrite.map fun r => [{ action := .probe "rewrite" [Json.str t], expect := .value (Json.arr #[Json.bool r]) }]).getD [] ++
        [{ action := .rollback }] }
    some (c, before)
  -- Each case starts from the migrations before it; setup is shared, so a
  -- case's earlier statements run as its first steps.
  { store := "postgres", dialect := dialect.id, servers := s!">={major} <{major + 1}"
    source := some "examples/linter-postgres/migrations"
    claim := {
      section_ := "lock", subject := s!"PostgreSQL {major} catalog"
      statement := "the facet catalog's locks and rewrites are what the server does" }
    setup := []
    cases := cases.map fun (c, before) => { c with steps := before.map (fun s => { action := .sql s }) ++ c.steps } }

/-- Statements the probe plan leaves out, and why. -/
def unprobed (major : Nat) (files : List (String × String)) : List (String × String) :=
  files.flatMap fun (f, text) => (statements text).zipIdx 1 |>.filterMap fun (s, i) =>
    if !probeable s then some (s!"{f}#{i}", "runs outside a transaction")
    else if (target s).isNone then some (s!"{f}#{i}", "changes no existing table")
    else if (expected major s).1.isEmpty then some (s!"{f}#{i}", "not in the catalog")
    else none

end TribrachData.Postgres
