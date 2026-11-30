import Tribrach.StorePlanGen
import Tribrach.TableSuite
import TribrachData.Postgres.Dialect

/-!
# PostgreSQL plans

Run plans for PostgreSQL made by core's plan generator from core's own
cases. `tables` is core's table suite (the cases in core's
`tests/conformance/tables.json`): a runner that passes it creates core's
tables on a real server and gets every row, refusal, code and constraint
core says it must.
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

def tables : Except String StorePlan.Plan :=
  dialect.planOf TableSuite.tables (TableSuite.cases.map fun c => (c.id, c.about, c.steps))
    { section_ := "Stores", subject := "postgres.v1"
      statement := "PostgreSQL keeps core's table rules: checks, keys, foreign keys and delete rules" }
    (source := some "tribrach tests/conformance/tables.json (Tribrach.TableSuite)")

#guard tables.toBool

end TribrachData.Postgres
