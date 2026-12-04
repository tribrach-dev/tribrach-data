import Tribrach.StorePlan
import Subscription
import TribrachData.Postgres.Dialect
import TribrachData.Postgres.Schedule

/-!
# The subscription renewal's races, replayed on PostgreSQL

Core's `examples/parking-subscriptions` finds three shortest races for a
monthly renewal that reads the agreement and then charges: a retried
renewal charges twice, and a cancellation or a withdrawal of consent lands
between the read and the charge. This plan replays each trace as SQL, one
connection per operation, on one agreement row:

* `renew.double-charge`, `renew.charge-after-cancel`,
  `renew.charge-without-consent`: read then charge. Each passes only if
  PostgreSQL ends exactly where the model does: charged twice, charged
  after the cancel, charged after consent was withdrawn;
* `locked.*.same-schedule`: the same schedules on the fix, where the
  renewal reads with `SELECT … FOR UPDATE`. The other operation's statement
  must block until the renewal commits, and the agreement is charged once,
  before the cancel or withdrawal.

Every expected row comes from the model.
-/

namespace TribrachData.Postgres

open Lean Tribrach StorePlan Cards Schedule

namespace SubscriptionPlan

open Subscription

def agr : Json := Json.str "agr-1001"

def setup : List String := [
  "CREATE TABLE agreements (id text PRIMARY KEY, active boolean NOT NULL, consent boolean NOT NULL, charges integer NOT NULL, paid boolean NOT NULL, grace boolean NOT NULL, after_cancel boolean NOT NULL, without_consent boolean NOT NULL)",
  "INSERT INTO agreements VALUES ('agr-1001', true, true, 0, false, false, false, false)"]

def readRow (s : Subscription.State) : Json :=
  Json.mkObj [("active", Json.bool s.active), ("consent", Json.bool s.consent),
    ("charges", Lean.toJson s.charges)]

def chargeSql : String :=
  "UPDATE agreements SET charges = charges + 1, paid = true, grace = false, after_cancel = after_cancel OR NOT active, without_consent = without_consent OR NOT consent WHERE id = $1"

/-- The statement of a one-step operation, in its own transaction. -/
def oneStepSql : Subscription.Op → String
  | .cancel => "UPDATE agreements SET active = false WHERE id = $1"
  | .withdraw => "UPDATE agreements SET consent = false WHERE id = $1"
  | .decline => "UPDATE agreements SET grace = true WHERE id = $1 AND active AND consent AND charges = 0"
  | .renew => "SELECT 1"

/-- The statements of both designs; only the renewal's read differs. -/
def stmtOf (lock : Bool) : Subscription.Op → Option Phase → Subscription.State → Option Stmt
  | .renew, some none, s =>
    some { before := [.begin]
           main := .sql ("SELECT active, consent, charges FROM agreements WHERE id = $1" ++
             (if lock then " FOR UPDATE" else "")) [agr]
           rows := some [readRow s] }
  | .renew, some (some true), _ => some { before := [.sql chargeSql [agr]], main := .commit }
  | .renew, some (some false), _ => some { main := .commit }
  | o, some _, _ => some { main := .sql (oneStepSql o) [agr] }
  | _, none, _ => none

def readDesign : Design Subscription.Op Subscription.State (Option Phase) :=
  ⟨readThenCharge.begin, readThenCharge.next, readThenCharge.waits, stmtOf false⟩
def lockedDesign : Design Subscription.Op Subscription.State (Option Phase) :=
  ⟨lockedAgreement.begin, lockedAgreement.next, lockedAgreement.waits, stmtOf true⟩

def opSession : Subscription.Op → String
  | .renew => "renew" | .decline => "decline" | .cancel => "cancel" | .withdraw => "withdraw"

/-- Sessions by operation; a second renewal is the retry. -/
def session (ops : List Subscription.Op) (k : Nat) : String :=
  match ops[k]? with
  | some .renew => if (ops.take k).contains .renew then "retry" else "renew"
  | some o => opSession o
  | none => "?"

def finalRow (s : Subscription.State) : Json :=
  Json.mkObj [("active", Json.bool s.active), ("consent", Json.bool s.consent),
    ("charges", Lean.toJson s.charges), ("paid", Json.bool s.paidMonth),
    ("after_cancel", Json.bool s.afterCancel), ("without_consent", Json.bool s.withoutConsent)]

/-- A case: the replay, then the agreement as the store holds it. -/
def caseOf (id about : String) (D : Design Subscription.Op Subscription.State (Option Phase))
    (ops : List Subscription.Op) (sched : List Nat) : StorePlan.Case :=
  let r := replay D ops (session ops) {} sched
  { id, about, sessions := (List.range ops.length).map (session ops) ++ ["check"]
    steps := r.steps ++ [
      { session := "check"
        action := .sql "SELECT active, consent, charges, paid, after_cancel, without_consent FROM agreements WHERE id = $1" [agr]
        expect := .rows [finalRow r.st] }] }

def noRace : Race model := { kind := .stuck, start := {}, ops := [], trace := [], final := {} }

/-- The search's shortest race for read then charge with these operations. -/
def race (ops : List Subscription.Op) : Race model :=
  ((Subscription.setup.raceReport concurrency readThenCharge).races.find? (·.ops == ops)).getD noRace

def raceCases (name about fixed : String) (ops : List Subscription.Op) : List StorePlan.Case :=
  let r := race ops
  let sched := schedule r.trace
  [caseOf s!"renew.{name}" s!"read then charge: the search's shortest trace. {about}" readDesign r.ops sched,
   caseOf s!"locked.{name}.same-schedule" s!"locked agreement: the same schedule. {fixed}" lockedDesign r.ops sched]

def cases : List StorePlan.Case :=
  raceCases "double-charge"
    "Both renewals read an uncharged agreement before either charges, so it is charged twice"
    "The retry's read waits for the renewal's commit, then sees the charge and charges nothing"
    [.renew, .renew] ++
  raceCases "charge-after-cancel"
    "The cancel commits between the renewal's read and its charge, so a cancelled agreement is charged"
    "The cancel waits for the renewal's commit, so the charge comes before it"
    [.renew, .cancel] ++
  raceCases "charge-without-consent"
    "Consent is withdrawn between the renewal's read and its charge, so the charge has no consent"
    "The withdrawal waits for the renewal's commit, so the charge comes before it"
    [.renew, .withdraw]

end SubscriptionPlan

def subscriptions : StorePlan.Plan :=
  { store := "postgres", dialect := dialect.id, servers := dialect.servers
    source := some "tribrach examples/parking-subscriptions (Subscription.readThenCharge, Subscription.lockedAgreement)"
    claim := { section_ := "Stores", subject := "parking-subscriptions on postgres.v1"
               statement := "PostgreSQL charges a monthly renewal twice, after a cancel or without consent exactly where core's parking-subscriptions model says, on the search's shortest traces, and once on the locked agreement" }
    setup := SubscriptionPlan.setup, cases := SubscriptionPlan.cases }

-- Each race the plan replays was found, and is the one its REPRO page tells.
#guard [[Subscription.Op.renew, .renew], [.renew, .cancel], [.renew, .withdraw]].all
  fun ops => (SubscriptionPlan.race ops).ops == ops

end TribrachData.Postgres
