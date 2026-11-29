// Command parking-report replays core's persisted parking cases and the
// version 2 migration cases and crash schedules against
// the PostgreSQL database in TRIBRACH_POSTGRES_URL and prints a
// tribrach.evidence.v1 report. It exits 1 if any claim is refuted.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	parking "github.com/tribrach-dev/tribrach-data/examples/parking-postgres"
)

func main() {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, os.Getenv("TRIBRACH_POSTGRES_URL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "TRD0401 can't reach PostgreSQL:", err, "; fix: set TRIBRACH_POSTGRES_URL")
		os.Exit(2)
	}
	defer conn.Close(ctx)
	var version string
	if err := conn.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	results, err := parking.Run(ctx, conn)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	migration, err := parking.RunMigration(ctx, conn)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	recovery, err := parking.RunRecovery(ctx, conn)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	out, err := parking.Report(results, migration, recovery, "PostgreSQL "+strings.Fields(version)[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println(string(out))
	if strings.Contains(string(out), `"level": "refuted"`) {
		os.Exit(1)
	}
}
