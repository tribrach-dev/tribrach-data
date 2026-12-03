import ParkingStore.Findings
import Tribrach.FillPlan
import TribrachData.Postgres.Dialect

/-!
# Findings on PostgreSQL

Core's parking example states its backfill findings without store SQL. Here
they get PostgreSQL's read-only count and sample queries
(`StoreDialect.countQueries`, from the dialect's `counts` templates) and
each remedy's statements (`StoreDialect.remedySql`). The fill plans run the
same queries on every supported server, so a count from `tribrach-count`
uses queries that were checked to count exactly the rows core's new table
refuses.
-/

namespace TribrachData.Postgres

open Tribrach StoreDialect

def parkingFindings : List Finding.Finding :=
  Parking.Store.Findings.findings (fun s => (dialect.countQueries s).toOption)
    (fun s fl => (dialect.remedySql s fl).toOption.getD [])

#guard parkingFindings.all (·.queries.isSome)
#guard (Finding.problems parkingFindings).isEmpty

def parkingFindingsFile : Lean.Json := Finding.file
  "The parking example's backfill findings with PostgreSQL count and sample queries and remedy SQL. Run them on a database with tribrach-go's tribrach-count."
  (some "tribrach examples/parking-postgres (Parking.Store.Findings)") parkingFindings

end TribrachData.Postgres
