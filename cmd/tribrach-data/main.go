// Command tribrach-data works with core's table descriptions.
//
//	tribrach-data postgres ddl TABLES.json    print CREATE TABLE statements
//	tribrach-data postgres split TABLES.json  list which checks the store
//	                                          enforces and which the app's
//	                                          decoders must run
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
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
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
