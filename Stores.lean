import TribrachData

/-!
Writes or checks every generated file. From the repository root:

* `lake exe stores` checks the committed files;
* `lake exe stores write` rewrites them.

Files under `stores/` come from the Lean alone. The linter example's
expected files also read the example's migrations and its committed squawk
report (`examples/linter-postgres/squawk.json`, which CI regenerates with
the pinned squawk and compares).
-/

open Lean Tribrach TribrachData

def example_ : System.FilePath := "examples/linter-postgres"

/-- The example's migration files, by path relative to the example, in
name order. -/
def migrations : IO (List (String × String)) := do
  let dir := example_ / "migrations"
  let names := ((← dir.readDir).map (·.fileName)).toList.filter (·.endsWith ".sql") |>.mergeSort (· ≤ ·)
  names.mapM fun (n : String) => return (s!"migrations/{n}", ← IO.FS.readFile (dir / n))

/-- The supported majors, which must all get the same probe plan. -/
def majors : List Nat := [13, 14, 15, 16, 17]

def linterFiles : IO (Except String (List (System.FilePath × Json))) := do
  let files ← migrations
  let plans := majors.map fun m => (Postgres.probePlan m files).cases.map (·.steps.length)
  if plans.eraseDups.length != 1 then
    return .error "the catalog gives different probe plans across supported majors; write one plan per major"
  let plan := { Postgres.probePlan 13 files with servers := ">=13 <18" }
  let some squawk := Postgres.facets.linters.find? (·.tool == "squawk") | return .error "no squawk mapping"
  let report ← IO.FS.readFile (example_ / "squawk.json")
  let .ok j := Json.parse report | return .error "squawk.json isn't JSON"
  let .ok findings := squawk.read j | return .error "squawk.json can't be read with the squawk mapping"
  let version := Postgres.strip (← IO.FS.readFile (example_ / "SQUAWK_VERSION"))
  let (sections, unmapped) := squawk.claims Postgres.facets version (files.map (·.1)) findings
  let evidence : Evidence.Report := { title := s!"squawk {version} on examples/linter-postgres", sections }
  return .ok [
    (example_ / "expected" / "probes.plan.json", plan.toJson),
    (example_ / "expected" / "squawk.evidence.json", evidence.toJson),
    (example_ / "expected" / "findings.json", Finding.file s!"squawk {version} on examples/linter-postgres: each flagged statement as a finding"
      none (squawk.findings Postgres.facets version findings)),
    (example_ / "expected" / "notes.json", Json.mkObj [
      ("unmapped", Json.arr (unmapped.map StoreFacets.Finding.toJson).toArray),
      ("unprobed", Json.arr ((Postgres.unprobed 13 files).map fun (s, why) =>
        Json.mkObj [("statement", Json.str s), ("why", Json.str why)]).toArray)])]

def storeFiles : Except String (List (System.FilePath × Json)) := do
  return [
    ("stores/postgres/dialect.json", Postgres.dialect.toJson),
    ("stores/postgres/facets.json", Postgres.facets.toJson),
    ("stores/postgres/plans/tables.json", (← Postgres.tables).toJson),
    ("stores/postgres/plans/parking.json", (← Postgres.parking).toJson),
    ("stores/postgres/plans/recovery.json", (← Postgres.recovery).toJson),
    ("stores/postgres/plans/backfill.json", Postgres.backfill.toJson),
    ("stores/postgres/plans/feed.json", Postgres.feed.toJson),
    ("stores/postgres/plans/charge.json", Postgres.charge.toJson),
    ("stores/postgres/plans/subscriptions.json", Postgres.subscriptions.toJson),
    ("stores/postgres/plans/ledger.json", Postgres.ledger.toJson),
    ("stores/postgres/plans/fills.json", (← Postgres.fills).toJson),
    ("stores/postgres/plans/parking-fills.json", (← Postgres.parkingFills).toJson),
    ("stores/postgres/findings/parking.findings.json", Postgres.parkingFindingsFile)]

def main (args : List String) : IO UInt32 := do
  let lint ← linterFiles
  let fs ← match storeFiles, lint with
    | .ok a, .ok b => pure (a ++ b)
    | .error e, _ | _, .error e => IO.eprintln s!"error: {e}"; return 1
  let mut stale := false
  for (path, j) in fs do
    let text := j.pretty ++ "\n"
    if args == ["write"] then
      if let some dir := path.parent then IO.FS.createDirAll dir
      IO.FS.writeFile path text
      IO.println s!"wrote {path}"
    else if (← (some <$> IO.FS.readFile path).catchExceptions fun _ => pure none) == some text then
      IO.println s!"ok   {path}"
    else
      IO.eprintln s!"{path} is out of date; run `lake exe stores write`"
      stale := true
  return if stale then 1 else 0
