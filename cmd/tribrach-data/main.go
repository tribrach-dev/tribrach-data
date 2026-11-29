// Command tribrach-data works with core's table descriptions.
//
//	tribrach-data postgres ddl TABLES.json    print CREATE TABLE statements
//	tribrach-data postgres split TABLES.json  list which checks the store
//	                                          enforces and which the app's
//	                                          decoders must run
//	tribrach-data postgres migrate TABLES.json FROM TO
//	                                          print the statements that move
//	                                          one version's tables to
//	                                          another's ("tables" is the
//	                                          file's own tables)
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tribrach-dev/tribrach-data/postgres"
	"github.com/tribrach-dev/tribrach-data/table"
)

const usage = `usage:
  tribrach-data postgres ddl TABLES.json
  tribrach-data postgres split TABLES.json
  tribrach-data postgres migrate TABLES.json FROM TO
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	ok := len(args) >= 2 && args[0] == "postgres" &&
		((len(args) == 3 && (args[1] == "ddl" || args[1] == "split")) || (len(args) == 5 && args[1] == "migrate"))
	if !ok {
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
	version := func(name string) ([]table.Table, bool) {
		if name == "tables" {
			return spec.Tables, true
		}
		return spec.Version(name)
	}
	switch args[1] {
	case "migrate":
		from, ok1 := version(args[3])
		to, ok2 := version(args[4])
		if !ok1 || !ok2 {
			fmt.Fprintf(errOut, "TRD0503 no version %q or %q in %s; Lean: Tribrach.Table.runStepsIn; fix: name one of its versions, or tables\n", args[3], args[4], args[2])
			return 1
		}
		stmts, _, err := postgres.MigrationSQL(from, to)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		for _, st := range stmts {
			if st.App != nil {
				fmt.Fprintf(out, "-- app: every %s row must pass %s\n", st.Table, st.App.ID)
			} else {
				fmt.Fprintln(out, st.SQL+";")
			}
		}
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
