import Tribrach.StorePlan

/-!
# Replaying a searched schedule as SQL

Core's interleaving search (`Tribrach.Interleave`) finds the shortest
interleaving of operations' steps that breaks a rule. This module turns
such a schedule into run-plan steps: one session per operation, each
step's statements in the schedule's order. A design says, for each step,
which statements it issues and which rows the model expects back.

Where the model says a step waits (for a row lock, or a unique key another
transaction holds), the plan expects the statement to block, then awaits it
once the model lets it go, and runs the operation's steps that were
scheduled while it was blocked. After the schedule, every operation that
hasn't finished runs to its end in order, so a trace that stops before a
rollback still ends where the store does.

The store only translates: every expected row comes from the model.
-/

namespace TribrachData.Postgres.Schedule

open Lean Tribrach StorePlan

/-- A step's statements: the ones before, and the one that may wait, with
its rows when it runs. -/
structure Stmt where
  before : List Action := []
  main : Action
  rows : Option (List Json) := none

def Stmt.expect (st : Stmt) : Expect := (st.rows.map Expect.rows).getD .ok

/-- A design's steps (from its `Steps`) and the SQL each one issues. -/
structure Design (Op State L : Type) where
  begin : Op → L
  next : Op → L → State → Option (L × State)
  waits : Op → L → State → Bool
  stmt : Op → L → State → Option Stmt

/-- Replay state: the model's state, each operation's local state,
operations finished or blocked on a statement, how many of each one's
steps are held until it is let go, and the plan steps so far. -/
structure Replay (State L : Type) where
  st : State
  locals : List L
  done : List Nat := []
  blocked : List Nat := []
  held : List (Nat × Nat) := []
  steps : List StorePlan.Step := []

instance {S L : Type} [Inhabited S] : Inhabited (Replay S L) := ⟨{ st := default, locals := [] }⟩

section
variable {Op State L : Type} [Inhabited State]

mutual
/-- Run operation `k`'s next step, or (`awaiting`) await the statement it
blocked on. A step the model says must wait is issued and expected to
block. -/
partial def run (D : Design Op State L) (ops : List Op) (sess : Nat → String)
    (r : Replay State L) (k : Nat) (awaiting : Bool) : Replay State L :=
  match ops[k]?, r.locals[k]? with
  | some o, some l =>
    if r.done.contains k then r else
    match D.stmt o l r.st with
    | none => { r with done := r.done ++ [k] }
    | some stmt =>
      let s := sess k
      let before := stmt.before.map (fun a => ({ session := s, action := a } : StorePlan.Step))
      if !awaiting && D.waits o l r.st then
        { r with blocked := r.blocked ++ [k],
                 steps := r.steps ++ before ++ [{ session := s, action := stmt.main, expect := .blocks 300 }] }
      else
        let issued : List StorePlan.Step :=
          if awaiting then [{ session := s, action := .await, expect := stmt.expect }]
          else before ++ [{ session := s, action := stmt.main, expect := stmt.expect }]
        match D.next o l r.st with
        | none => { r with done := r.done ++ [k] }
        | some (l', st') =>
          release D ops sess { r with st := st', locals := r.locals.set k l', steps := r.steps ++ issued }
  | _, _ => r

/-- Let go every blocked operation the state no longer holds: await its
statement, then run its held steps. -/
partial def release (D : Design Op State L) (ops : List Op) (sess : Nat → String)
    (r : Replay State L) : Replay State L :=
  match r.blocked.find? (fun k => match ops[k]?, r.locals[k]? with
      | some o, some l => !D.waits o l r.st
      | _, _ => false) with
  | none => r
  | some k =>
    let r := run D ops sess { r with blocked := r.blocked.erase k } k true
    let h := ((r.held.find? (·.1 == k)).map (·.2)).getD 0
    let r := { r with held := r.held.filter (·.1 != k) }
    (List.range h).foldl (fun r _ => stepOp D ops sess r k) r

/-- One scheduled step of operation `k`: held while it is blocked. -/
partial def stepOp (D : Design Op State L) (ops : List Op) (sess : Nat → String)
    (r : Replay State L) (k : Nat) : Replay State L :=
  if r.blocked.contains k then
    let h := ((r.held.find? (·.1 == k)).map (·.2)).getD 0
    { r with held := (r.held.filter (·.1 != k)) ++ [(k, h + 1)] }
  else run D ops sess r k false
end

/-- Replay a schedule (operation indices, in order) from `start`, then run
each unfinished operation to its end (at most `fuel` steps each). -/
def replay (D : Design Op State L) (ops : List Op) (sess : Nat → String) (start : State)
    (sched : List Nat) (fuel : Nat := 8) : Replay State L :=
  let r := sched.foldl (stepOp D ops sess) { st := start, locals := ops.map D.begin }
  (List.range ops.length).foldl (fun r k =>
    (List.range fuel).foldl (fun r _ =>
      if r.done.contains k || r.blocked.contains k then r else stepOp D ops sess r k) r) r

end

/-- The steps of a race trace that do something (finishing does nothing). -/
def schedule (trace : List (Nat × String)) : List Nat :=
  (trace.filter fun (_, l) => !l.endsWith "(finished)").map (·.1)

end TribrachData.Postgres.Schedule
