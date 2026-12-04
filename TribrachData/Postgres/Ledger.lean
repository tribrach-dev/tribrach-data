import Tribrach.StorePlan
import Ledger
import TribrachData.Postgres.Dialect
import TribrachData.Postgres.Schedule

/-!
# The ledger's skipped id, replayed on PostgreSQL

Core's `examples/ledger-ids` finds the shortest trace in which ledger ids
skip when they come from a sequence: a rejected posting takes id 1 and
rolls back, and a posting takes id 2. This plan replays that trace as SQL,
one connection per posting, then lets the rejected posting roll back:

* `sequence.skips-id`: passes only if PostgreSQL ends with id 2 and no
  id 1, exactly as the model does;
* `locked-counter.same-schedule`: the same schedule on the fix, a counter
  row updated in the posting's transaction. The posting's update must
  block until the rejected posting rolls back, then take id 1;
* `sequence.one-at-a-time`: a rejection, then a posting, one after the
  other. The sequence skips here too: it needs no concurrency.
-/

namespace TribrachData.Postgres

open Lean Tribrach StorePlan Cards Schedule

namespace LedgerPlan

open Ledger

def n (k : Nat) : Json := Lean.toJson k

def setup : List String := [
  "CREATE SEQUENCE ledger_seq",
  "CREATE TABLE ledger_entries (id integer PRIMARY KEY)",
  "CREATE TABLE ledger_counter (next integer NOT NULL)",
  "INSERT INTO ledger_counter (next) VALUES (1)"]

def stmtOf (counter : Bool) : Ledger.Op → Option Phase → Ledger.State → Option Stmt
  | _, some none, s =>
    let take := if counter then Action.sql "UPDATE ledger_counter SET next = next + 1 RETURNING next - 1 AS id"
      else .sql "SELECT nextval('ledger_seq')::integer AS id"
    some { before := [.begin], main := take, rows := some [Json.mkObj [("id", n s.next)]] }
  | .post, some (some i), _ =>
    some { before := [.sql "INSERT INTO ledger_entries (id) VALUES ($1)" [n i]], main := .commit }
  | .reject, some (some _), _ => some { main := .rollback }
  | _, none, _ => none

def sequenceDesign : Design Ledger.Op Ledger.State (Option Phase) :=
  ⟨Ledger.sequence.begin, Ledger.sequence.next, Ledger.sequence.waits, stmtOf false⟩
def counterDesign : Design Ledger.Op Ledger.State (Option Phase) :=
  ⟨Ledger.lockedCounter.begin, Ledger.lockedCounter.next, Ledger.lockedCounter.waits, stmtOf true⟩

def session (ops : List Ledger.Op) (k : Nat) : String :=
  match ops[k]? with
  | some .reject => "rejected"
  | _ => s!"posting{k + 1}"

/-- A case: the replay, then the ids the ledger holds. -/
def caseOf (id about : String) (D : Design Ledger.Op Ledger.State (Option Phase))
    (ops : List Ledger.Op) (sched : List Nat) : StorePlan.Case :=
  let r := replay D ops (session ops) {} sched
  { id, about, sessions := (List.range ops.length).map (session ops) ++ ["auditor"]
    steps := r.steps ++ [
      { session := "auditor", action := .sql "SELECT id FROM ledger_entries ORDER BY id"
        expect := .rows ((sorted r.st.ids).map fun i => Json.mkObj [("id", n i)]) }] }

/-- The search's shortest skip for the sequence with a posting and a
rejection. -/
def race : Race model :=
  match (Ledger.setup.raceReport concurrency Ledger.sequence).races.find? (·.ops == [.post, .reject]) with
  | some r => r
  | none => { kind := .stuck, start := {}, ops := [], trace := [], final := {} }

def sched : List Nat := schedule race.trace

def cases : List StorePlan.Case := [
  caseOf "sequence.skips-id"
    "sequence: the search's shortest trace. The rejected posting takes id 1, the posting takes id 2 and commits, and the rollback doesn't give id 1 back"
    sequenceDesign race.ops sched,
  caseOf "locked-counter.same-schedule"
    "locked counter: the same schedule. The posting's update waits for the rejected posting, whose rollback gives id 1 back, so the posting takes id 1"
    counterDesign race.ops sched,
  caseOf "sequence.one-at-a-time"
    "sequence: a rejection, then a posting, one after the other. The posting still gets id 2: a sequence skips with no concurrency"
    sequenceDesign [.reject, .post] [0, 0, 1, 1]]

end LedgerPlan

def ledger : StorePlan.Plan :=
  { store := "postgres", dialect := dialect.id, servers := dialect.servers
    source := some "tribrach examples/ledger-ids (Ledger.sequence, Ledger.lockedCounter)"
    claim := { section_ := "Stores", subject := "ledger-ids on postgres.v1"
               statement := "PostgreSQL skips or keeps ledger ids exactly where core's ledger-ids model says, on the search's shortest trace" }
    setup := LedgerPlan.setup, cases := LedgerPlan.cases }

-- The trace the plan replays is the one the example's REPRO.md tells.
#guard LedgerPlan.sched == [1, 0, 0]

end TribrachData.Postgres
