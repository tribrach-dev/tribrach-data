import Tribrach.StorePlan
import Charge
import TribrachData.Postgres.Dialect
import TribrachData.Postgres.Schedule

/-!
# The retried payment's race, replayed on PostgreSQL

Core's `examples/payment-retry` finds the shortest interleaving in which
two copies of a request with the same idempotency key charge twice, when
the server looks the key up and then inserts. This plan replays that trace
as SQL, one connection per copy:

* `check-then-insert.charges-twice`: each copy begins, counts charges with
  the key, and inserts one when it finds none. It passes only if
  PostgreSQL ends with two charges, exactly as the model does;
* `unique-key.same-schedule`: the same schedule on the fix, where the key
  has a unique index and each copy claims it first with
  `INSERT … ON CONFLICT (key) DO NOTHING`. The second claim must block
  until the first commits, then insert nothing;
* `check-then-insert.one-at-a-time`: the same copies one after the other,
  where checking first is fine.
-/

namespace TribrachData.Postgres

open Lean Tribrach StorePlan Cards Schedule

namespace ChargePlan

open Charge

def key : Json := Json.str "order-1"

def n (k : Nat) : Json := Lean.toJson k

def setup : List String := [
  "CREATE TABLE charges_plain (id serial PRIMARY KEY, key text NOT NULL)",
  "CREATE TABLE charges_keyed (id serial PRIMARY KEY, key text NOT NULL UNIQUE)"]

def checkStmt : Charge.Op → Option Phase → Charge.State → Option Stmt
  | _, some none, s =>
    some { before := [.begin]
           main := .sql "SELECT count(*)::integer AS n FROM charges_plain WHERE key = $1" [key]
           rows := some [Json.mkObj [("n", n s.charges)]] }
  | _, some (some true), _ => some { main := .commit }
  | _, some (some false), _ =>
    some { before := [.sql "INSERT INTO charges_plain (key) VALUES ($1)" [key]], main := .commit }
  | _, none, _ => none

def uniqueStmt : Charge.Op → Option Phase → Charge.State → Option Stmt
  | _, some none, s =>
    some { before := [.begin]
           main := .sql "INSERT INTO charges_keyed (key) VALUES ($1) ON CONFLICT (key) DO NOTHING RETURNING key" [key]
           rows := some (if s.charges > 0 then [] else [Json.mkObj [("key", key)]]) }
  | _, some (some _), _ => some { main := .commit }
  | _, none, _ => none

def checkDesign : Design Charge.Op Charge.State (Option Phase) :=
  ⟨checkThenInsert.begin, checkThenInsert.next, checkThenInsert.waits, checkStmt⟩
def uniqueDesign : Design Charge.Op Charge.State (Option Phase) :=
  ⟨uniqueKey.begin, uniqueKey.next, uniqueKey.waits, uniqueStmt⟩

def session (k : Nat) : String := if k == 0 then "request" else "retry"

/-- A case: the replay, then the charges the store holds for the key. -/
def caseOf (id about table : String) (D : Design Charge.Op Charge.State (Option Phase))
    (ops : List Charge.Op) (sched : List Nat) : StorePlan.Case :=
  let r := replay D ops session {} sched
  { id, about, sessions := (List.range ops.length).map session ++ ["check"]
    steps := r.steps ++ [
      { session := "check", action := .sql s!"SELECT count(*)::integer AS n FROM {table} WHERE key = $1" [key]
        expect := .rows [Json.mkObj [("n", n r.st.charges)]] }] }

/-- The search's shortest race for check then insert. -/
def race : Race model :=
  match (Charge.setup.raceReport concurrency checkThenInsert).races.find? (·.ops == [.charge, .charge]) with
  | some r => r
  | none => { kind := .stuck, start := {}, ops := [], trace := [], final := {} }

def sched : List Nat := schedule race.trace

def cases : List StorePlan.Case := [
  caseOf "check-then-insert.charges-twice"
    "check then insert: the search's shortest trace. Both copies count the key's charges before either inserts, so both insert and the key is charged twice"
    "charges_plain" checkDesign race.ops sched,
  caseOf "unique-key.same-schedule"
    "unique key: the same schedule. The retry's claim waits for the request's commit, then inserts nothing, so the key is charged once"
    "charges_keyed" uniqueDesign race.ops sched,
  caseOf "check-then-insert.one-at-a-time"
    "check then insert: the same copies one after the other. The retry finds the first charge and returns it"
    "charges_plain" checkDesign race.ops [0, 0, 1, 1]]

end ChargePlan

def charge : StorePlan.Plan :=
  { store := "postgres", dialect := dialect.id, servers := dialect.servers
    source := some "tribrach examples/payment-retry (Charge.checkThenInsert, Charge.uniqueKey)"
    claim := { section_ := "Stores", subject := "payment-retry on postgres.v1"
               statement := "PostgreSQL charges a retried key twice or once exactly where core's payment-retry model says, on the search's shortest trace" }
    setup := ChargePlan.setup, cases := ChargePlan.cases }

-- The race the plan replays is the one the example's REPRO.md tells.
#guard ChargePlan.sched == [0, 1, 0, 1]

end TribrachData.Postgres
