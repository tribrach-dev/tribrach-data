import Tribrach.StorePlanGen
import ParkingStore.Export
import TribrachData.Postgres.Dialect

/-!
# The parking example on PostgreSQL

Core's `examples/parking-postgres` stores parking sessions and payment
authorizations, proves the stored rows keep the business invariants, and
exports its cases: model cases (the rows `Parking.Store.persist` writes for
some requests) and constraint cases (rows a faulty writer might send). This
plan runs them on PostgreSQL with the dialect, so a real server is held to
the same rows and refusals.
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

def parking : Except String StorePlan.Plan :=
  dialect.planOf Parking.Store.tables (Export.cases.map fun c => (c.id, c.about, c.steps))
    { section_ := "Stores", subject := "parking.store.v1 on postgres.v1"
      statement := "PostgreSQL stores the parking example's rows and refuses its faulty writes as core does" }
    (source := some "tribrach examples/parking-postgres (Export.cases)")

#guard parking.toBool

end TribrachData.Postgres
