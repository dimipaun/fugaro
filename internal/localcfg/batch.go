package localcfg

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// The fact the `batch:` block carries about a Cloud Batch installation's
// identity (docs/batch-run-identity/reconciliation.md, R2, R3, R13): the
// OPT-IN FACT, which is whether this installation has asked for the compute
// root that creates the key.
//
// It is published with the block so a launcher who is not an operator receives
// it, and it is written by no settings command: it is the installation's fact
// and not a machine's preference, which is why the settings registry lists it
// with `update` as its owner and with no flag. It is an OPERATOR's, written by
// selecting the backend (R2) and by opting out (R16).
//
// **The block's other identity fact — the key fact — is retired** (R21, BR23):
// a launcher no longer mints and a Batch run no longer opens anything, so the
// Cloud KMS key version and its public key went with the old carrier. The field
// is deleted and a block that still carries one is read without it
// (foldRetiredBatchFacts), because the machine that holds one is the machine
// that has not run `fugaro update` yet.
//
// **The opt-in fact has three states** and not two (R15, D3110, D3111): absent
// — nobody has opted this installation in, which is what a block written by
// `fugaro setup --provision-batch` on a machine that never chose Batch says —
// `in`, which is what the operator's own command writes — and `withdrawn`,
// which is a WRITTEN value and not an absence, so that an update can tell an
// installation that opted out from one that never opted in.

// The opt-in fact's two written states. Anything else — including an empty
// string — is refused by validateBatch rather than read as "absent", because a
// misspelling that meant a third state would be an installation whose root is
// applied for a reason nobody wrote down.
const (
	// BatchOptInOn is the opt-in: this installation's `fugaro update` applies
	// the compute root, and a launch of it is admitted (R2).
	BatchOptInOn = "in"
	// BatchOptInWithdrawn is the opt-out (D3111, R16): the root is applied with
	// the grants off, and a registration is refused before a job exists (R17).
	BatchOptInWithdrawn = "withdrawn"
)

// OptedIn reports whether this installation's operator has opted it in
// (D3110 as amended): the published block says `in`. A nil Batch block, an
// absent fact and a withdrawn one are all "not in", which is the answer every
// caller of this method wants — what an update applies, and what a launch is
// refused on, differ only in the sentence they print.
func (b *Batch) OptedIn() bool { return b != nil && b.OptIn == BatchOptInOn }

// OptInWithdrawn reports whether the fact is the WRITTEN withdrawal (R16): an
// installation that opted out is told apart from one that never opted in,
// because R16's launch refusal and R17's deploy input name it.
func (b *Batch) OptInWithdrawn() bool { return b != nil && b.OptIn == BatchOptInWithdrawn }

// NeverOptedIn reports whether the block holds no fact at all.
func (b *Batch) NeverOptedIn() bool { return !b.OptedIn() && !b.OptInWithdrawn() }

// validateBatchOptIn holds the opt-in fact to its spelling. It is called from
// validateBatch, and it checks the SPELLING only: which compute root this
// installation's project holds is a cloud fact, and R3's rule is that no launch
// reads the cloud to decide anything.
func validateBatchOptIn(bad func(string, ...any), b *Batch) {
	switch b.OptIn {
	case "", BatchOptInOn, BatchOptInWithdrawn:
	default:
		bad("batch.opt_in %q must be %q, %q, or left out: the fact has three states and a fourth spelling is one no reader of the published block could answer", b.OptIn, BatchOptInOn, BatchOptInWithdrawn)
	}
}

// retiredBatchKeyFact is the key fact's name in the config file's own text: the
// name and never a Go field, because the field is deleted with the rest of the
// release (R21, BR23).
const retiredBatchKeyFact = "seal_key"

// foldRetiredBatchFacts drops the one fact the `batch:` block no longer carries
// — the key fact `fugaro update` wrote before a run's identity came from the
// claims service (R21, BR23) — from the document, so that a block an un-updated
// machine still holds loads. The block's reader is strict (Parse's
// KnownFields), so a key the block no longer declares would be refused rather
// than ignored, and the machine that has not run `fugaro update` is exactly the
// machine whose file still names it.
//
// It works on the parsed YAML tree like the version folds: the rewrite is one
// key of one block, the comments and the rest of the document are nobody's
// business here, and a file whose batch block is not a mapping is left for the
// typed decode to refuse with its own message.
func foldRetiredBatchFacts(data []byte) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return data, nil // not YAML at all: the typed decode says so, in its own words
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	block := mappingValue(root.Content[0], "batch")
	if block == nil || block.Kind != yaml.MappingNode {
		return data, nil
	}
	kept := block.Content[:0]
	dropped := false
	for i := 0; i+1 < len(block.Content); i += 2 {
		if block.Content[i].Value == retiredBatchKeyFact {
			dropped = true
			continue
		}
		kept = append(kept, block.Content[i], block.Content[i+1])
	}
	if !dropped {
		return data, nil
	}
	block.Content = kept
	out, err := yaml.Marshal(&root)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	return out, nil
}
