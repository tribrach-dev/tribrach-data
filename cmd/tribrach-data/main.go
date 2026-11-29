// Command tribrach-data works with core's table descriptions.
//
//	tribrach-data postgres ddl TABLES.json    print CREATE TABLE statements
//	tribrach-data postgres split TABLES.json  list which checks the store
//	                                          enforces and which the app's
//	                                          decoders must run
//	tribrach-data postgres risk MAJOR FILE.sql
//	                                          classify each statement's
//	                                          locks, rewrites and failure
//	                                          residue for a PostgreSQL major
//	                                          version, as tribrach.evidence.v1
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/tribrach-dev/tribrach-data/postgres"
	"github.com/tribrach-dev/tribrach-data/table"
)

const usage = `usage:
  tribrach-data postgres ddl TABLES.json
  tribrach-data postgres split TABLES.json
  tribrach-data postgres risk MAJOR FILE.sql
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	if len(args) == 4 && args[0] == "postgres" && args[1] == "risk" {
		return risk(args[2], args[3], out, errOut)
	}
	if len(args) != 3 || args[0] != "postgres" || (args[1] != "ddl" && args[1] != "split") {
		fmt.Fprint(errOut, usage)
		return 2
	}
	data, err := os.ReadFile(args[2])
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	spec, err := table.Read(data)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	switch args[1] {
	case "ddl":
		stmts, _, err := postgres.DDL(spec.Tables)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		fmt.Fprintln(out, strings.Join(stmts, ";\n\n")+";")
	case "split":
		for _, t := range spec.Tables {
			store, app := table.Split(t.Checks, postgres.Capabilities)
			fmt.Fprintf(out, "%s: %d checks in PostgreSQL, %d in the app's decoders\n", t.Name, len(store), len(app))
			for _, c := range app {
				fmt.Fprintf(out, "  decoder: %s (needs %s)\n", c.ID, c.Needs)
			}
		}
	}
	return 0
}

func risk(majorArg, file string, out, errOut io.Writer) int {
	major, err := strconv.Atoi(majorArg)
	if err != nil {
		fmt.Fprintf(errOut, "TRD0602 %q isn't a PostgreSQL major version; fix: pass one of %v\n", majorArg, postgres.Majors)
		return 2
	}
	sql, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	claims := postgres.RiskClaims(postgres.ClassifyAll(string(sql), major))
	order := []string{"refuted", "unknown", "assumed"}
	level := "assumed"
	for _, c := range claims {
		if slices.Index(order, c.Level) < slices.Index(order, level) {
			level = c.Level
		}
	}
	doc := map[string]any{
		"format": "tribrach.evidence.v1",
		"title":  "DDL operational risk: " + file,
		"level":  level,
		"sections": []map[string]any{
			{"name": fmt.Sprintf("Operational risk on PostgreSQL %d", major), "claims": claims},
		},
	}
	b, _ := json.MarshalIndent(doc, "", "  ")
	fmt.Fprintln(out, string(b))
	return 0
}
