package parking

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// A Claim is one tribrach.evidence.v1 claim.
type Claim struct {
	Subject   string   `json:"subject"`
	Statement string   `json:"statement"`
	Level     string   `json:"level"`
	Source    string   `json:"source"`
	Scope     string   `json:"scope,omitempty"`
	Trace     []string `json:"trace,omitempty"`
}

// Report writes the results as tribrach.evidence.v1, with the section and
// subjects core's example report uses for the same claims, so `lake exe
// report diff` matches them. The host claim replays core's host vectors
// against Persist, which needs no database. A database failure leaves a claim unknown:
// it shows nothing about the rules. A wrong outcome refutes it.
func Report(results []CaseResult, server string) ([]byte, error) {
	claims := []Claim{
		replayClaim(results, server),
		queryClaim(results, server, "paid", "Stored sessions' authorizations match their amount and currency, which spans two rows and no constraint holds."),
		queryClaim(results, server, "priced", "Stored sessions' expiry and charge follow from the zone and length, which spans columns and no constraint holds."),
	}
	host := hostClaim()
	order := []string{"refuted", "unknown", "assumed", "observed", "tested", "checked", "proved"}
	level := "proved"
	for _, c := range append(slices.Clone(claims), host) {
		if slices.Index(order, c.Level) < slices.Index(order, level) {
			level = c.Level
		}
	}
	doc := map[string]any{
		"format": "tribrach.evidence.v1",
		"title":  "Verification report: persisted parking sessions on PostgreSQL",
		"level":  level,
		"sections": []map[string]any{
			{"name": "In a database", "claims": claims},
			{"name": "In host code", "claims": []Claim{host}},
		},
	}
	return json.MarshalIndent(doc, "", "  ")
}

func failures(results []CaseResult) (wrong, failed []string) {
	for _, r := range results {
		if r.Err != nil {
			failed = append(failed, fmt.Sprintf("%s: database error: %v", r.ID, r.Err))
		} else if r.Mismatch != "" {
			wrong = append(wrong, fmt.Sprintf("%s: %s", r.ID, r.Mismatch))
		}
	}
	return wrong, failed
}

func replayClaim(results []CaseResult, server string) Claim {
	c := Claim{Subject: "replay", Source: "tribrach-data postgres replay of exported/parking.tables.json",
		Statement: "A real database reaches the same rows, or refuses the same step for the same reason, on every case.",
		Scope:     fmt.Sprintf("%d cases on %s", len(results), server)}
	wrong, failed := failures(results)
	switch {
	case len(wrong) > 0:
		c.Level, c.Trace = "refuted", wrong
	case len(failed) > 0:
		c.Level, c.Trace = "unknown", failed
	default:
		c.Level = "tested"
	}
	return c
}

func queryClaim(results []CaseResult, server, name, statement string) Claim {
	c := Claim{Subject: name, Statement: statement, Source: "tribrach-data invariant query after each model case"}
	var broken, failed []string
	n := 0
	for _, r := range results {
		if r.Err != nil && strings.HasPrefix(r.ID, "model.") {
			failed = append(failed, fmt.Sprintf("%s: database error: %v", r.ID, r.Err))
		}
		if r.Broken == nil {
			continue
		}
		n++
		for _, id := range r.Broken[name] {
			broken = append(broken, fmt.Sprintf("%s: session %s", r.ID, id))
		}
	}
	c.Scope = fmt.Sprintf("%d model cases on %s", n, server)
	switch {
	case len(broken) > 0:
		c.Level, c.Trace = "refuted", broken
	case len(failed) > 0 || n == 0:
		c.Level, c.Trace = "unknown", failed
	default:
		c.Level = "tested"
	}
	return c
}
