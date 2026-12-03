import Tribrach.FillPlan
import Tribrach.FillSuite
import ParkingStore.Minutes
import TribrachData.Postgres.Dialect

/-!
# Backfills on PostgreSQL

Run plans made by core's `fillPlanOf` from fill sets: for each row, insert
it into the old table, add the new column, run the fill as one UPDATE, read
the value back and add the new column's checks one by one. A passing plan
means the server computes each fill's value as core's `Expr.eval` does and
accepts or refuses the filled row exactly where core does, including the
rows each case declares must be refused.

* `fills`: core's neutral fill suite (core's `tests/conformance/fill.json`),
  which covers every expression constructor, nulls, division by zero and
  truncation on negatives.
* `parkingFills`: the parking example's minutes, clamped minutes and grace
  fills (`Parking.Store.Minutes.fillSets`), on its `sessions` table.
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

def fills : Except String StorePlan.Plan :=
  dialect.fillPlanOf FillSuite.sets
    { section_ := "Stores", subject := "fills on postgres.v1"
      statement := "PostgreSQL computes core's fill expressions and accepts or refuses the filled rows as core does" }
    (source := some "tribrach tests/conformance/fill.json (Tribrach.FillSuite)")

def parkingFills : Except String StorePlan.Plan :=
  dialect.fillPlanOf Parking.Store.Minutes.fillSets
    { section_ := "Stores", subject := "parking.fills.v1 on postgres.v1"
      statement := "PostgreSQL fills the parking example's new session columns and accepts or refuses each row as core does" }
    (source := some "tribrach examples/parking-postgres (Parking.Store.Minutes.fillSets)")

#guard fills.toBool
#guard parkingFills.toBool

end TribrachData.Postgres
