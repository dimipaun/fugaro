package localcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// keyFact is the two lines the release behind wrote for the key fact, at the
// indentation a `batch:` block's own fields carry. BR23 retires the fact and
// the field, and a machine that has not run `fugaro update` still holds one, so
// this fixture is what TestABlockWithRetiredFactsStillLoads parses.
func keyFact() string {
	return "  seal_key:\n" +
		"    version: projects/my-project/locations/us-central1/keyRings/fugaro-batch/cryptoKeys/seal-key/cryptoKeyVersions/1\n" +
		"    public_key: |\n" +
		"      -----BEGIN PUBLIC KEY-----\n" +
		"      bm90IGEga2V5\n" +
		"      -----END PUBLIC KEY-----\n"
}

// batchWith parses a config whose `batch:` block is the smallest valid one plus
// extra lines the caller wrote at that block's indentation.
func batchWith(extra string) (*Config, error) {
	const block = "  machine_type: e2-standard-4\n" +
		"  boot_image: projects/my-project/global/images/family/fugaro-base-1\n" +
		"  network: projects/my-project/global/networks/fugaro-runs\n" +
		"  subnetwork: projects/my-project/regions/us-central1/subnetworks/fugaro-runs\n" +
		"  socket_gid: 412\n" +
		"  task_timeout: 6h\n"
	const head = "version: 1\nname: aurora\ngcp_project: my-project\nregion: us-central1\nruns_bucket: my-runs\n"
	return Parse([]byte(head + "batch:\n" + block + extra))
}

// launchFacts are the lines earlier releases wrote for the image, the account
// and the secrets, with a value in each that the deleted fields' checks refused:
// a retired key is dropped whatever it holds.
const launchFacts = "  image: not an image\n" +
	"  service_account: not-an-account\n" +
	"  secrets:\n    NPM: not-a-secret-name\n"

// TestABlockWithRetiredFactsStillLoads: a local file still naming any retired
// key loads without it, keeps the rest of the block, and publishes none of them.
// The machine that holds one is the one that has not run `fugaro update` yet.
func TestABlockWithRetiredFactsStillLoads(t *testing.T) {
	lc, err := batchWith("  opt_in: in\n" + launchFacts + keyFact())
	if err != nil {
		t.Fatalf("a block still carrying retired keys did not load: %v", err)
	}
	if lc.Batch == nil || !lc.Batch.OptedIn() || lc.Batch.SocketGID != 412 || lc.Batch.MachineType != "e2-standard-4" {
		t.Fatalf("the retired keys took the rest of the block with them: %+v", lc.Batch)
	}
	out, err := lc.Shared().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range RetiredBatchFacts {
		if strings.Contains(string(out), " "+key+":") {
			t.Errorf("the retired key %s came back through a publish:\n%s", key, out)
		}
	}
	// Only the retired keys are let through: the reader stays strict.
	if _, err := batchWith("  imagee: x\n"); err == nil {
		t.Error("a key the block never had was accepted")
	}
}

// TestTheOptInFactStaysWhereItMoved: the opt-in fact survived the rename (the
// key fact's half of batch_sealkey.go is what BR23 deleted, and the opt-in fact
// moved to batch.go), and its three states are still told apart — a withdrawal
// is a WRITTEN value (R15), so an installation that opted out is not one that
// never opted in. A fourth spelling is refused where the block is written.
func TestTheOptInFactStaysWhereItMoved(t *testing.T) {
	if _, err := os.Stat(filepath.Join(".", "batch.go")); err != nil {
		t.Fatalf("the opt-in fact's file moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(".", "batch_sealkey.go")); err == nil {
		t.Fatal("the retired file batch_sealkey.go is still here")
	}
	for _, tc := range []struct {
		name     string
		extra    string
		optedIn  bool
		withdrew bool
	}{
		{"absent", "", false, false},
		{"in", "  opt_in: in\n", true, false},
		{"withdrawn", "  opt_in: withdrawn\n", false, true},
	} {
		lc, err := batchWith(tc.extra)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := lc.Batch.OptedIn(); got != tc.optedIn {
			t.Fatalf("%s: OptedIn=%v, want %v", tc.name, got, tc.optedIn)
		}
		if got := lc.Batch.OptInWithdrawn(); got != tc.withdrew {
			t.Fatalf("%s: OptInWithdrawn=%v, want %v", tc.name, got, tc.withdrew)
		}
	}
	if _, err := batchWith("  opt_in: yes\n"); err == nil {
		t.Fatal("a fourth spelling of the opt-in fact was accepted")
	}
}
