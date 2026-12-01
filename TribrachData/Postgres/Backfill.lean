import Tribrach.StorePlan
import ParkingStore.Backfill
import TribrachData.Postgres.Dialect

/-!
# A backfill under concurrent writes, on PostgreSQL

Core's `Parking.Backfill` models a chunked backfill of a new column
(`new = old / 60`) while the application keeps inserting and extending
sessions, in two designs: **naive** (the UPDATE writes what the chunk read,
and version 1 writers still run) and **guarded** (dual writes, and the
UPDATE only touches rows whose version is the one it read). It proves the
guarded design keeps every row's new column empty or exactly `f old`, and
shows the naive one losing an update and its marker passing an unfilled
row.

This plan replays the model's schedules as SQL, one transaction per
operation, as a worker and the application would issue them:

* `insert` and `extend` are the application's statements (filling `new`
  too under dual writes);
* `read` selects the chunk's ids, old values and versions, and must see
  what the model's snapshot holds;
* `write` is one UPDATE from what was read, with `AND ver = read ver` in
  the guarded design;
* `advance` stores the progress marker; `crash` issues nothing.

Each case ends by reading the table and the marker, which must be the
model's final state. So a naive case passing means PostgreSQL really loses
the update the model says it loses, and a guarded case passing means the
version guard really keeps it, on a real server.
-/

namespace TribrachData.Postgres

open Lean Tribrach StorePlan Parking.Backfill

namespace BackfillPlan

def f (old : Nat) : Nat := old / 60

def table : String := "backfill_sessions"

def setup : List String := [
  s!"CREATE TABLE {table} (id integer PRIMARY KEY, old integer NOT NULL, new integer, ver integer NOT NULL)",
  "CREATE TABLE backfill_progress (marker integer NOT NULL)",
  "INSERT INTO backfill_progress (marker) VALUES (0)"]

def n (k : Nat) : Json := Lean.toJson k

def opt : Option Nat → Json
  | some k => n k
  | none => .null

def rowJson (id : Nat) (r : Row) : Json :=
  Json.mkObj [("id", n id), ("old", n r.old), ("new", opt r.new), ("ver", n r.ver)]

/-- The statement an operation issues in state `st`, if any. -/
def sqlOf (d : Design) (chunk : Nat) (st : State) : Op → List StorePlan.Step
  | .insert o =>
    let a := Action.sql s!"INSERT INTO {table} (id, old, new, ver) VALUES ($1, $2, $3, 0)" [n st.nextId, n o, opt (appNew f d o)]
    [{ action := a }]
  | .extend id o =>
    if d.dualWrite then
      [{ action := .sql s!"UPDATE {table} SET old = $2, new = $3, ver = ver + 1 WHERE id = $1" [n id, n o, n (f o)] }]
    else
      [{ action := .sql s!"UPDATE {table} SET old = $2, ver = ver + 1 WHERE id = $1" [n id, n o] }]
  | .read =>
    let e := min (st.marker + chunk) st.nextId
    let seen := (List.range e).filterMap fun id =>
      if st.marker ≤ id then (st.rows id).map fun r => Json.mkObj [("id", n id), ("old", n r.old), ("ver", n r.ver)] else none
    let a := Action.sql s!"SELECT id, old, ver FROM {table} WHERE id >= $1 AND id < $2 ORDER BY id" [n st.marker, n e]
    [{ action := a, expect := .rows seen }]
  | .write =>
    let vals := (List.range st.chunkEnd).filterMap fun id =>
      (st.snap id).map fun (o, v) => Json.mkObj [("id", n id), ("new", n (f o)), ("ver", n v)]
    let guard := if d.guarded then " AND t.ver = (x->>'ver')::integer" else ""
    let q := s!"UPDATE {table} t SET new = (x->>'new')::integer FROM jsonb_array_elements($1::jsonb) x " ++
      s!"WHERE t.id = (x->>'id')::integer{guard}"
    [{ action := .sql q [Json.arr vals.toArray] }]
  | .advance => [{ action := .sql "UPDATE backfill_progress SET marker = $1" [n st.chunkEnd] }]
  | .crash => []

/-- An operation's statements, then the next state; an operation the model
skips (out of turn) issues nothing. -/
def stepsOf (d : Design) (chunk : Nat) (ops : List Op) : List StorePlan.Step × State :=
  ops.foldl (fun (acc, st) op => match step f d chunk op st with
    | some st' => (acc ++ sqlOf d chunk st op, st')
    | none => (acc, st)) ([], {})

def caseOf (id about : String) (d : Design) (chunk : Nat) (ops : List Op) : StorePlan.Case :=
  let (steps, st) := stepsOf d chunk ops
  let rows := (List.range st.nextId).filterMap fun i => (st.rows i).map (rowJson i)
  { id, about
    steps := steps ++ [
      { action := .sql s!"SELECT id, old, new, ver FROM {table} ORDER BY id", expect := .rows rows },
      { action := .sql "SELECT marker FROM backfill_progress", expect := .rows [Json.mkObj [("marker", n st.marker)]] }] }

/-- Two sessions backfilled in chunks of one, with a crash and a retried
chunk. -/
def retried : List Op :=
  [.insert 3600, .insert 1800, .read, .write, .crash, .read, .write, .advance, .read, .write, .advance]

def cases : List StorePlan.Case := [
  caseOf "naive.lost-update" "naive: an extension between a chunk's read and its write is overwritten with the old length (naive_lost_update)"
    naive 10 lostUpdate,
  caseOf "naive.marker-lies" "naive: a version 1 writer's row lands after the chunk, so the marker passes every id it saw while a row has no value (naive_marker_lies)"
    naive 1 (lostUpdate ++ [.insert 1800]),
  caseOf "guarded.no-lost-update" "guarded: the same schedule; the writer filled the row and the version guard skips it"
    guarded 10 lostUpdate,
  caseOf "guarded.late-insert" "guarded: a row inserted after the chunk is filled by its writer"
    guarded 1 (lostUpdate ++ [.insert 1800]),
  caseOf "guarded.retried-chunk" "guarded: a crash after a chunk's write and the retried chunk leave the same values"
    guarded 1 retried,
  caseOf "naive.retried-chunk" "naive: with no concurrent write, a retried chunk is harmless too"
    naive 1 retried]

end BackfillPlan

def backfill : StorePlan.Plan :=
  { store := "postgres", dialect := dialect.id, servers := dialect.servers
    source := some "tribrach examples/parking-postgres (Parking.Backfill)"
    claim := { section_ := "Stores", subject := "parking.backfill.v1 on postgres.v1"
               statement := "PostgreSQL loses and keeps updates exactly where core's backfill model says, for both designs" }
    setup := BackfillPlan.setup, cases := BackfillPlan.cases }

-- The model's own claims, as the plan's expected final rows.
#guard (BackfillPlan.stepsOf naive 10 lostUpdate).2.rows 0 = some ⟨7200, some 60, 1⟩
#guard (BackfillPlan.stepsOf guarded 10 lostUpdate).2.rows 0 = some ⟨7200, some 120, 1⟩

end TribrachData.Postgres
