package batch

import (
	"fmt"

	"github.com/dimipaun/fugaro/internal/backend"
)

// SealKey is the installation's seal-key fact as the block carries it
// (batch-run-identity R13): the Cloud KMS key version's name and that version's
// public key, which is the whole of what `fugaro update` records in the
// installation's `batch:` block. The private half never leaves Cloud KMS.
//
// **Nothing on Batch wraps to it** (BR1, D3101 as amended): a Batch launch
// carries its run's identity as the ticket of the credentials service that
// creates the job (internal/credsvc's launch_start.go), and the seal it does not carry is
// the budget token's, which is refused below rather than wrapped. So this type
// is the shape of the option BRS's batch.go declares (Options.SealKey) and no
// more: no launch of this backend reads either half.
//
// Both halves are strings because that is what the block carries (the setting
// is a written value, not a parsed one) and this type only carries it: how a
// public key is spelled in the block is the key-release contract's business,
// not this seam's.
type SealKey struct {
	// VersionName is the Cloud KMS key version the block names, as a full
	// resource name.
	VersionName string
	// PublicKey is that version's public key, in the block's own spelling.
	PublicKey string
}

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
