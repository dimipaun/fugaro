package cli

//fugaro:labels settings

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/settings"
)

// TestTheSettingsRegistryHasNoBatchKeyFact: the rows of the block's retired facts
// left the registry with them (BR23, R21), and the block's opt-in row is
// the one that stays. A row nothing writes and no block declares is a read the
// generic path would offer a person for a key no file holds.
func TestTheSettingsRegistryHasNoBatchKeyFact(t *testing.T) {
	for _, key := range []string{"batch.seal_key", "batch.seal_key.public_key", "batch.seal_key.version",
		"batch.image", "batch.service_account", "batch.secrets"} {
		if r, ok := settings.Lookup(key); ok {
			t.Errorf("%s: the registry still carries a retired fact of the batch block (%+v)", key, r)
		}
	}
	for _, r := range settings.Rows() {
		if strings.HasPrefix(r.Key, "batch.seal_key") {
			t.Errorf("%s: a registry row of any spelling, and the key fact is gone (R21)", r.Key)
		}
	}
	r, ok := settings.Lookup("batch.opt_in")
	if !ok {
		t.Fatal("batch.opt_in: no registry row, and the opt-in fact is the row the retirement leaves behind")
	}
	if r.Owner != "update" {
		t.Errorf("batch.opt_in: Owner = %q, want update: the command that writes it is fugaro update (R2, R16)", r.Owner)
	}
	if len(r.Layers) != 2 || r.Layers[0] != settings.LayerLocal || r.Layers[1] != settings.LayerShared {
		t.Errorf("batch.opt_in: Layers = %v, want the block's two layers: an operator writes it locally and fugaro update publishes it (R2, R15)", r.Layers)
	}
}
