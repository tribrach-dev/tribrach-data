// Package parking replays core's persisted parking sessions example
// (tribrach/examples/parking-postgres) against PostgreSQL and reports what
// it found as tribrach.evidence.v1 claims.
//
// Core proves the model keeps every stored session paid, priced and
// uniquely identified, and exports the rows the model stores plus rows a
// faulty writer might send, and the cases of version 2's expand and
// contract migrations. Here each case runs on a real database, which must
// reach the same rows or refuse the same step for the same reason.
// Two invariants span rows or columns, so no constraint holds them; after
// each model case a query looks for stored sessions that break them.
package parking

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/tribrach-dev/tribrach-data/postgres"
	"github.com/tribrach-dev/tribrach-data/table"
)

//go:embed core/parking.tables.json
var tablesJSON []byte

//go:embed core/parking-migrate.tables.json
var migrateJSON []byte

//go:embed core/recovery/parking-recovery.tables.json
var recoveryJSON []byte

// Spec reads the embedded tables and cases.
func Spec() (*table.Spec, error) { return table.Read(tablesJSON) }

// MigrationSpec reads the version 2 migration's cases: version 1 and 2
// writers mixed with the expand, contract and rollback migrations.
func MigrationSpec() (*table.Spec, error) { return table.Read(migrateJSON) }

// RecoverySpec reads the crash schedules: the writes core's keyed recovery
// design makes when workers crash at each boundary and clients retry, and
// two faulty writes the store must refuse.
func RecoverySpec() (*table.Spec, error) { return table.Read(recoveryJSON) }

// Zone rates in cents per 15 minutes, as in core's Parking.Meters.zones.
var rates = map[string]int{"A1": 125, "B2": 75, "C3": 50}

// Queries find stored sessions that break an invariant no constraint can
// hold. Each returns the ids of the sessions that break it.
func Queries() map[string]string {
	var lengths, cases []string
	for i := 1; i <= 16; i++ {
		lengths = append(lengths, fmt.Sprint(900*i))
	}
	for _, z := range []string{"A1", "B2", "C3"} {
		cases = append(cases, fmt.Sprintf("WHEN '%s' THEN %d", z, rates[z]))
	}
	return map[string]string{
		// paid: the authorization's amount and currency are the session's.
		"paid": `SELECT s.id FROM sessions s JOIN authorizations a ON a.id = s.auth
			WHERE a.amount <> s.charged OR a.currency <> s.currency ORDER BY s.id`,
		// priced: a valid length, and the zone's rate for it.
		"priced": `SELECT s.id FROM sessions s
			WHERE s.expires_at - s.starts_at NOT IN (` + strings.Join(lengths, ", ") + `)
			OR s.charged <> (CASE s.zone ` + strings.Join(cases, " ") + ` END) * ((s.expires_at - s.starts_at) / 900)
			ORDER BY s.id`,
	}
}

// Broken runs a query and returns the ids it finds.
func Broken(ctx context.Context, tx pgx.Tx, query string) ([]string, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// A CaseResult is what one case did on the database.
type CaseResult struct {
	ID string
	// Mismatch says how the outcome differed from core's; empty if it agreed.
	Mismatch string
	// Err is a database failure, which says nothing about the rules.
	Err error
	// Broken lists, per invariant query, the sessions breaking it (model
	// cases only).
	Broken map[string][]string
}

// Run replays every case. Model cases (ids starting "model.") also run the
// invariant queries on the rows they stored.
func Run(ctx context.Context, db postgres.Beginner) ([]CaseResult, error) {
	s, err := Spec()
	if err != nil {
		return nil, err
	}
	var out []CaseResult
	for _, c := range s.Cases {
		out = append(out, runCase(ctx, db, s, c))
	}
	return out, nil
}

// RunMigration replays every migration case: PostgreSQL runs the ALTER
// statements postgres.MigrationSQL writes for each phase.
func RunMigration(ctx context.Context, db postgres.Beginner) ([]CaseResult, error) {
	s, err := MigrationSpec()
	if err != nil {
		return nil, err
	}
	var out []CaseResult
	for _, c := range s.Cases {
		out = append(out, runCase(ctx, db, s, c))
	}
	return out, nil
}

// RunRecovery replays every crash schedule.
func RunRecovery(ctx context.Context, db postgres.Beginner) ([]CaseResult, error) {
	s, err := RecoverySpec()
	if err != nil {
		return nil, err
	}
	var out []CaseResult
	for _, c := range s.Cases {
		out = append(out, runCase(ctx, db, s, c))
	}
	return out, nil
}

func runCase(ctx context.Context, db postgres.Beginner, s *table.Spec, c table.Case) CaseResult {
	res := CaseResult{ID: c.ID}
	tx, err := db.Begin(ctx)
	if err != nil {
		res.Err = err
		return res
	}
	defer tx.Rollback(ctx)
	got, err := postgres.ReplayIn(ctx, tx, s, c)
	if err != nil {
		res.Err = err
		return res
	}
	if !postgres.Same(s, got, c.Outcome) {
		res.Mismatch = fmt.Sprintf("%s: core says %s, the database %s", c.About, describe(c.Outcome), describe(got))
	}
	if strings.HasPrefix(c.ID, "model.") && got.Rows != nil {
		res.Broken = map[string][]string{}
		for name, q := range Queries() {
			ids, err := Broken(ctx, tx, q)
			if err != nil {
				res.Err = err
				return res
			}
			res.Broken[name] = ids
		}
	}
	return res
}

func describe(o table.Outcome) string {
	if o.Refused != nil {
		return fmt.Sprintf("refuses step %d (%s %s)", o.Refused.Step, o.Refused.Reason, o.Refused.Detail)
	}
	n := 0
	for _, rows := range o.Rows {
		n += len(rows)
	}
	return fmt.Sprintf("stores %d rows", n)
}
