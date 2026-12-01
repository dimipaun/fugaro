package cli

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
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
const mountsDropRefusal = "drops acme/sandbox's model mounts claude-oauth-token"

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

// TestAnUpdateStopsBeforeTerraformWhileARepositoryIsNotReady is D3012's stop
// itself: the update of a repository whose deployed job still mounts a model
// key, and whose bundle does not serve it, stops before the Terraform step and
// names the one person who can settle it.
func TestAnUpdateStopsBeforeTerraformWhileARepositoryIsNotReady(t *testing.T) {
	notReadyRig(t, "api-key", true)

	out, errOut, err := executeStdin(t, "", "update", "--repo", "--no-build")
	if err == nil {
		t.Fatalf("an update of a repository whose model mounts this release takes away, whose credentials service's bundle serves nothing, ran to its end (stdout:\n%s\nstderr:\n%s): the apply takes the mount off a job whose runs still read the key, and the repository would have no mount left to fall back to (D3012, R10)", out, errOut)
	}
	got := err.Error()
	if !strings.Contains(got, mountsDropRefusal) {
		t.Fatalf("the update stopped with %q, want D3012's refusal: the message has to say the mounts this apply would take away, the state the bundle is in, and that nothing has been applied", got)
	}
	if !strings.Contains(got, "project owner") || !strings.Contains(got, "must run") {
		t.Errorf("the refusal is %q: it has to name the one person who can settle it — a project owner's own update, which is the run that copies the keys into the service's bundle (D3006) — or the reader has no command to run", got)
	}
}

// TestTheStoppedUpdateChangesNothing is the other half of D3012's answer: the
// stop leaves the repository exactly as it is, so every repository keeps
// running on its mounts. Nothing of the root is written, planned or applied,
// and the local config's own records are as the machine left them.
func TestTheStoppedUpdateChangesNothing(t *testing.T) {
	r := notReadyRig(t, "api-key", true)
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--no-build")
	text := out + errOut + ErrorText(err)
	if err == nil {
		t.Fatalf("the update ran to its end, and this test is about the state it leaves when it stops\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d: the state is the person's to settle in their own run\n%s", got, ExitUserError, text)
	}
	if n := len(r.ran(t, "plan")); n != 0 {
		t.Errorf("the stopped update planned %d time(s): %q — the stop is before the Terraform step, so the root is neither read nor planned (D3012)", n, r.calls(t))
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("the stopped update applied %d time(s): %q — nothing has been applied, so nothing of the repository changes while its bundle is not ready (D3012)", n, r.calls(t))
	}
	// The record the machine left: the switch still reads this repository as
	// served, so the run that can read the bundle reads the same state and the
	// fallback the stop is about is still the one the record names.
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !lc.Repos["acme/sandbox"].CredentialsServiceOn() {
		t.Errorf("the stopped update rewrote the repository's record in the local config:\n%s", readFileString(t, r.cfg))
	}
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

	out, errOut, err := executeStdin(t, "", "update", "--repo", "--no-build")
	if err != nil && strings.Contains(err.Error(), mountsDropRefusal) {
		t.Fatalf("an update of a `vertex` repository stopped on the model mounts (%v): its spec drops no model mount — nothing of its is taken away — so D3012's stop has nothing to judge, and a gate that stops it stops every update of such a repository (F41)", err)
	}
	if err != nil {
		t.Fatalf("an update of a `vertex` repository failed for another reason: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
}
