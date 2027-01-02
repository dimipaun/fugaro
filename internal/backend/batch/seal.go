package batch

import (
	"fmt"

	"github.com/dimipaun/fugaro/internal/backend"
)

// sealedVars is what a launch's secret entries become in the job's variables:
// none, or the refusal of the launch.
//
// The only place this backend could put a secret entry is the job definition's
// plain variables, a standing copy that the launchers, the reaper and the
// credentials service (batch.jobs.get, compute/iam.tf) read back for as long as
// the job is kept, and which may reach the CreateJob audit record. So every one
// is refused (the compute backend plan's P1), and no launch hands it one: a
// run's identity is its ticket. The refusal never quotes the value (R5, R7).
func (b *Backend) sealedVars(entries []backend.EnvVar) (map[string]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	return nil, tokenCarrierRefusal(entries[0].Name)
}

// tokenCarrierRefusal is the one reason a launch that carries the budget token's
// marker is refused, for the sealed entry and the ordinary variable alike
// (run.go's budgetTokenEntry; AB9, D3021). entry is the marker's name and never
// its value, which is the seal key (R7).
func tokenCarrierRefusal(entry string) error {
	return fmt.Errorf("a Batch job cannot carry %s: every variable is readable in the job's definition; nothing was created", entry)
}
