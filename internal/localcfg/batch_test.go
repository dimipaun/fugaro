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
// this fixture is what TestAnOldBlockWithAKeyFactStillLoads parses.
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
	const block = "  image: us-central1-docker.pkg.dev/my-project/fugaro/fugaro:1\n" +
		"  machine_type: e2-standard-4\n" +
		"  boot_image: projects/my-project/global/images/family/fugaro-base-1\n" +
		"  network: projects/my-project/global/networks/fugaro-runs\n" +
		"  subnetwork: projects/my-project/regions/us-central1/subnetworks/fugaro-runs\n" +
		"  service_account: fugaro-batch@my-project.iam.gserviceaccount.com\n" +
		"  socket_gid: 412\n" +
		"  task_timeout: 6h\n"
	const head = "version: 1\nname: aurora\ngcp_project: my-project\nregion: us-central1\nruns_bucket: my-runs\n"
	return Parse([]byte(head + "batch:\n" + block + extra))
}

// TestAnOldBlockWithAKeyFactStillLoads: a `batch:` block a machine of the
// release behind still holds names the retired key fact, and it loads — the
// reader drops that one key rather than refusing the block (R21, BR23). The
// machine's file is `fugaro update`'s to rewrite in place, and until it does, a
// file that carries the fact is read rather than refused, the rule that holds
// for a block still carrying `batch.secrets`.
func TestAnOldBlockWithAKeyFactStillLoads(t *testing.T) {
	lc, err := batchWith("  opt_in: in\n" + keyFact())
	if err != nil {
		t.Fatalf("a block still carrying the retired key fact did not load: %v", err)
	}
	if lc.Batch == nil {
		t.Fatal("the block was dropped with the retired fact")
	}
	if !lc.Batch.OptedIn() {
		t.Fatalf("the opt-in fact reads %q and the block says %q", lc.Batch.OptIn, BatchOptInOn)
	}
	// The retired key is dropped and not carried: what a reader gets has no
	// field for it and nothing to read, which is what makes it unrepublishable
	// to a machine that never held one.
	out, err := lc.Shared().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "seal_key") {
		t.Errorf("the retired key fact came back through a publish:\n%s", out)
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
