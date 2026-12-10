package cli

//fugaro:labels update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/task"
)

// D3012's stop, in the release that removes the Terraform that mounts a key
// (KS14, docs/keys-through-service). The gate itself is
// internal/cli/update_mounts_gate.go; what is pinned here is when it fires.
//
// The state it fires on is the one an operator's last run left: the
// repository's root was applied with the switch on — so the record says served
// and Go's spec drops every model mount of its jobs (infra's dropModelMounts)
// — while the bundle the runs would fall back on is one this run cannot read,
// or one that does not serve the repository. That run is a coding agent's
// session or a Fugaro run's own process: neither may read the bundle
// (readCredentialsBundle), so the record keeps the machine's last answer and
// the apply would take the mounts away with nothing behind them.
//
// The mutation the tests below hold: a gate keyed on the repository's name, or
// on the record alone, stops a `vertex` repository — whose spec drops nothing —
// and one that lets the plan through takes the mounts away on an answer no
// reading gave.
const mountsDropRefusal = "drops acme/sandbox's model mounts"

// notReadyRig is the state a stopped update starts from: an applied
// installation whose repository root is switched on and whose bundle is
// unreadable — no container at all, which is the state of an installation
// whose owner has never copied a key into the service.
func notReadyRig(t *testing.T, auth string, session bool) *initRig {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	r := credentialsRig(t)
	r.repoReady(t)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	credentialsOutputs(t, r)
	// The record the machine's last run wrote: this repository's root was
	// applied with the service on, so its jobs plan no model mount.
	seedRepoRootVars(t, slug, `{"repo":{"model_secrets_served":"anthropic"}}`)
	markSwitchRepoRecord(t, r.initRig, "acme/sandbox", true)
	if session {
		// A coding agent's session: the bundle is not read, so the record is
		// left as the machine's last run wrote it (D3006).
		t.Setenv("CLAUDECODE", "1")
	}
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", auth, "aurora", "")))
	return r.initRig
}

// TestARepositoryWithNoModelMountNeverStopsTheUpdate is F41's half of D3012: a
// repository that never has a model mount — a `vertex` one, whose runs read no
// credential of the service's — is never stopped, whatever its bundle holds,
// because the apply takes nothing of its away.
func TestARepositoryWithNoModelMountNeverStopsTheUpdate(t *testing.T) {
	// No session marker: the bundle is unread here all the same (nothing has
	// ever been copied into the service), which is exactly the state that stops
	// the `api-key` repository above.
	notReadyRig(t, "vertex", false)

	out, errOut, err := executeStdin(t, "", "update", "--repo")
	if err != nil && strings.Contains(err.Error(), mountsDropRefusal) {
		t.Fatalf("an update of a `vertex` repository stopped on the model mounts (%v): its spec drops no model mount — nothing of its is taken away — so D3012's stop has nothing to judge, and a gate that stops it stops every update of such a repository (F41)", err)
	}
	if err != nil {
		t.Fatalf("an update of a `vertex` repository failed for another reason: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
}
