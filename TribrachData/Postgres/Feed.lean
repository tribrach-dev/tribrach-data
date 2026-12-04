import Tribrach.StorePlan
import Feed
import TribrachData.Postgres.Dialect

/-!
# The event feed's race, replayed on PostgreSQL

Core's `examples/event-feed` searches every interleaving of two writers and
a consumer and finds the shortest one where the consumer skips an entry
when numbers come from a sequence. This plan replays that trace as SQL,
one connection per operation, statement by statement in the trace's
order:

* a writer takes a number (`BEGIN`, then `nextval` for the sequence, or
  `UPDATE … RETURNING` on the counter row), then inserts its entry and
  commits;
* the consumer selects the entries after its cursor, which must be the
  ones the model delivers.

Each case ends with a later read and a query for committed entries at or
below the cursor that the consumer never delivered. The model computes
every expected row, so:

* `sequence.skips-entry` passes only if PostgreSQL loses entry 1 exactly as
  the model does: the bug, reproduced on a real server;
* `locked-counter.same-schedule` replays the same schedule on the fixed
  design. Where the model says a step waits for the lock, the plan expects
  the statement to block, then awaits it once the lock holder commits;
* `sequence.one-at-a-time` runs the same operations one after another,
  where the sequence is fine.
-/

namespace TribrachData.Postgres

open Lean Tribrach StorePlan Cards

namespace FeedPlan

open Feed

def n (k : Nat) : Json := Lean.toJson k

def setup : List String := [
  "CREATE SEQUENCE feed_seq",
  "CREATE TABLE feed_entries (n integer PRIMARY KEY)",
  "CREATE TABLE feed_counter (next integer NOT NULL)",
  "INSERT INTO feed_counter (next) VALUES (1)"]

/-- A design's statements for one step: the ones before, and the one that
may wait, with its rows when it runs. -/
structure Stmt where
  before : List Action := []
  main : Action
  rows : Option (List Json) := none

/-- The statements a step issues, given the operation's local state and
the shared state before the step. -/
def stmtOf (counter : Bool) : Feed.Op → Option Phase → Feed.State → Option Stmt
  | .read, some _, s =>
    some { main := .sql "SELECT n FROM feed_entries WHERE n > $1 ORDER BY n" [n s.cursor]
           rows := some ((delivered s).map fun e => Json.mkObj [("n", n e)]) }
  | .append, some none, s =>
    let take := if counter then Action.sql "UPDATE feed_counter SET next = next + 1 RETURNING next - 1 AS n"
      else .sql "SELECT nextval('feed_seq')::integer AS n"
    some { before := [.begin], main := take, rows := some [Json.mkObj [("n", n s.next)]] }
  | .append, some (some e), _ =>
    some { before := [.sql "INSERT INTO feed_entries (n) VALUES ($1)" [n e]], main := .commit }
  | _, _, _ => none

def expectOf (st : Stmt) : Expect := (st.rows.map Expect.rows).getD .ok

/-- A design's steps, as the replay runs them. -/
structure Design where
  begin : Feed.Op → Option Phase
  next : Feed.Op → Option Phase → Feed.State → Option (Option Phase × Feed.State)
  waits : Feed.Op → Option Phase → Feed.State → Bool
  /-- Whether numbers come from the counter row (else the sequence). -/
  counter : Bool

def sequenceDesign : Design := ⟨Feed.sequence.begin, Feed.sequence.next, Feed.sequence.waits, false⟩
def counterDesign : Design := ⟨Feed.lockedCounter.begin, Feed.lockedCounter.next, Feed.lockedCounter.waits, true⟩

/-- Replay state: the model's state, each operation's local state (`none`
once finished), operations blocked on a statement, and how many of each
one's steps are held until it is let go. -/
structure Replay where
  st : Feed.State
  locals : List (Option Phase)
  done : List Nat := []
  blocked : List Nat := []
  held : List (Nat × Nat) := []
  steps : List StorePlan.Step := []

def session (ops : List Feed.Op) (k : Nat) : String :=
  match ops[k]? with
  | some .read => "consumer"
  | _ => s!"writer{k + 1}"

mutual
/-- Run operation `k`'s next step, or (`awaiting`) await the statement it
blocked on. A step the model says must wait is issued and expected to
block. -/
partial def run (D : Design) (ops : List Feed.Op) (r : Replay) (k : Nat) (awaiting : Bool) : Replay :=
  match ops[k]?, r.locals[k]? with
  | some o, some l =>
    if r.done.contains k then r else
    match stmtOf D.counter o l r.st with
    | none => r
    | some stmt =>
      let sess := session ops k
      if !awaiting && D.waits o l r.st then
        { r with blocked := r.blocked ++ [k],
                 steps := r.steps ++ stmt.before.map (fun a => ({ session := sess, action := a } : StorePlan.Step)) ++
                   [{ session := sess, action := stmt.main, expect := .blocks 300 }] }
      else
        let issued : List StorePlan.Step := if awaiting then [{ session := sess, action := .await, expect := expectOf stmt }]
          else stmt.before.map (fun a => ({ session := sess, action := a } : StorePlan.Step)) ++
            [{ session := sess, action := stmt.main, expect := expectOf stmt }]
        match D.next o l r.st with
        | none => { r with done := r.done ++ [k] }
        | some (l', st') =>
          release D ops { r with st := st', locals := r.locals.set k l', steps := r.steps ++ issued }
  | _, _ => r

/-- Let go every blocked operation the state no longer holds: await its
statement, then run its held steps. -/
partial def release (D : Design) (ops : List Feed.Op) (r : Replay) : Replay :=
  match r.blocked.find? (fun k => match ops[k]?, r.locals[k]? with
      | some o, some l => !D.waits o l r.st
      | _, _ => false) with
  | none => r
  | some k =>
    let r := run D ops { r with blocked := r.blocked.erase k } k true
    let h := ((r.held.find? (·.1 == k)).map (·.2)).getD 0
    let r := { r with held := r.held.filter (·.1 != k) }
    (List.range h).foldl (fun r _ => stepOp D ops r k) r

/-- One scheduled step of operation `k`: held while it is blocked. -/
partial def stepOp (D : Design) (ops : List Feed.Op) (r : Replay) (k : Nat) : Replay :=
  if r.blocked.contains k then
    let h := ((r.held.find? (·.1 == k)).map (·.2)).getD 0
    { r with held := (r.held.filter (·.1 != k)) ++ [(k, h + 1)] }
  else run D ops r k false
end

/-- Replay a schedule (operation indices, in order) on a design. -/
def replay (D : Design) (ops : List Feed.Op) (sched : List Nat) : Replay :=
  sched.foldl (stepOp D ops) { st := {}, locals := ops.map D.begin }

/-- A case: the replay, then a later read and the entries the consumer
passed without delivering. -/
def caseOf (id about : String) (D : Design) (ops : List Feed.Op) (sched : List Nat) : StorePlan.Case :=
  let r := replay D ops sched
  let fin := readAll r.st
  let missed := sorted (fin.entries.filter fun e => e ≤ fin.cursor && !fin.seen.contains e)
  { id, about, sessions := (List.range ops.length).map (session ops)
    steps := r.steps ++ [
      { session := "consumer", action := .sql "SELECT n FROM feed_entries WHERE n > $1 ORDER BY n" [n r.st.cursor]
        expect := .rows ((delivered r.st).map fun e => Json.mkObj [("n", n e)]) },
      { session := "consumer"
        action := .sql "SELECT n FROM feed_entries WHERE n <= $1 AND n NOT IN (SELECT value::integer FROM jsonb_array_elements_text($2::jsonb)) ORDER BY n"
          [n fin.cursor, Json.arr (fin.seen.map n).toArray]
        expect := .rows (missed.map fun e => Json.mkObj [("n", n e)]) }] }

/-- The search's shortest race for the sequence design with two appends
and a read. -/
def race : Race model :=
  match (Feed.setup.raceReport concurrency sequence).races.find? (·.ops == [.append, .append, .read]) with
  | some r => r
  | none => { kind := .stuck, start := {}, ops := [], trace := [], final := {} }

/-- The trace's steps that do something (finishing does nothing). -/
def schedule : List Nat := (race.trace.filter fun (_, l) => !l.endsWith "(finished)").map (·.1)

def cases : List StorePlan.Case := [
  caseOf "sequence.skips-entry"
    "sequence: the search's shortest trace. Writer 2 commits entry 2 while writer 1 holds number 1; the consumer reads 2 and moves past 1, which then commits and is never delivered"
    sequenceDesign race.ops schedule,
  caseOf "locked-counter.same-schedule"
    "locked counter: the same schedule. Writer 2's update waits for writer 1's lock, so the entries commit in order and the consumer delivers both"
    counterDesign race.ops schedule,
  caseOf "sequence.one-at-a-time"
    "sequence: the same operations one after another. Run one at a time, the sequence delivers every entry"
    sequenceDesign race.ops (List.range race.ops.length |>.flatMap fun k => [k, k])]

end FeedPlan

def feed : StorePlan.Plan :=
  { store := "postgres", dialect := dialect.id, servers := dialect.servers
    source := some "tribrach examples/event-feed (Feed.sequence, Feed.lockedCounter)"
    claim := { section_ := "Stores", subject := "event-feed on postgres.v1"
               statement := "PostgreSQL skips and delivers feed entries exactly where core's event-feed model says, on the search's shortest trace" }
    setup := FeedPlan.setup, cases := FeedPlan.cases }

-- The race the plan replays is the one the example's REPRO.md tells.
#guard FeedPlan.race.ops == [.append, .append, .read]
#guard FeedPlan.schedule == [0, 1, 1, 2, 0]

end TribrachData.Postgres
