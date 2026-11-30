package parking

import (
	"testing"

	"github.com/tribrach-dev/tribrach-go/replay"
)

// The Go store layer answers and stores exactly what the model does on
// every request in core's host vectors.
func TestStoreMatchesModel(t *testing.T) {
	replay.Run(t, "core/parking.vectors.json", func() replay.Harness { return &storeHarness{} })
}

// The report's host claim reads the same replay.
func TestHostClaim(t *testing.T) {
	if c := hostClaim(); c.Level != "tested" {
		t.Fatalf("host claim is %s: %v", c.Level, c.Trace)
	}
}
