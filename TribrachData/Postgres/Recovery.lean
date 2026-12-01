import Tribrach.StorePlanGen
import ParkingStore.RecoveryExport
import TribrachData.Postgres.Dialect

/-!
# Crash recovery on PostgreSQL

Core's `examples/parking-postgres` models paying and storing as separate
steps with a crash possible at each boundary, and proves the keyed design
(idempotency key, a request record written first, one commit transaction, a
reconciler) keeps its invariant. It exports the database writes that design
makes on each crash schedule, checked against the model's state, and two
faulty writes the store must refuse (`RecoveryExport.cases`). This plan runs
them on PostgreSQL with the dialect: the server must end with the model's
rows on every schedule and refuse both faulty writes, which is the
"one session per request" assumption the proofs rest on.
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

def recovery : Except String StorePlan.Plan :=
  dialect.planOf RecoveryExport.tables (RecoveryExport.cases.map fun c => (c.id, c.about, c.steps))
    { section_ := "Stores", subject := "parking.recovery.v1 on postgres.v1"
      statement := "PostgreSQL ends with the keyed design's rows on every crash schedule and refuses a second session or authorization for a request" }
    (source := some "tribrach examples/parking-postgres (RecoveryExport.cases)")

#guard recovery.toBool

end TribrachData.Postgres
