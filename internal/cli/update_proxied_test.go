package cli

//fugaro:labels update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// proxiedRepoRig is the update --repo rig of an installation that publishes a
// policy node and has opted in to the credentials service: the checkout of
// acme/sandbox, an applied installation, and a database address in the local
// config, so the engine reads the node the way a real run does (internal/cli's
// policyReadOnce over budget.rtdb_url). Both halves are needed before any
// entry is judged: with the opt-in off nothing is proxied and nothing
// disagrees (G9, resolveBitbucketProxied).
func proxiedRepoRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r := newInitRig(t)
	r.repoReady(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
	})}
	db := gcpfake.NewRTDB(t)
	r.appendConfig(t, "budget: { mode: off, per_run_usd: 5, rtdb_url: "+db.URL+" }\n")
	r.save(t)
	return r, db
}

// publishProxiedNode writes a node whose bitbucket_token block admits repos
// with proxy: proxy. The block is the one source of the per-repository fact
// (G15), so the tests below read it rather than the local config.
func publishProxiedNode(t *testing.T, db *gcpfake.RTDB, proxy bool, repos ...string) {
	t.Helper()
	publishProxiedNodeAt(t, db, projectpolicy.Version, proxy, repos...)
}

// publishProxiedNodeAt is publishProxiedNode with the node's version chosen:
// the node the first `fugaro update` after a version bump reads is written one
// version behind, which is what the converge test below starts from.
//
// The node carries an allow-list as well, because every rig below is about a
// repository the credentials service really serves: since KS13 the switch's
// readiness is R12's fact in full, and a project that publishes no
// budget.allowed_models is served no routed call at all (F32), so a node
// without one holds every repository off the switch — mounts kept, no drop, and
// these tests would be reading a world the flip never touches.
func publishProxiedNodeAt(t *testing.T, db *gcpfake.RTDB, version int, proxy bool, repos ...string) {
	t.Helper()
	node := map[string]any{
		"version":     version,
		"allow_repos": []string{"bitbucket/acme/sandbox"},
		"budget":      map[string]any{"mode": "observe", "allowed_models": []string{"claude-sonnet-5-5"}},
	}
	if len(repos) > 0 {
		node["bitbucket_token"] = map[string]any{"allow_repos": repos, "proxy": proxy}
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), node)
}

// repoProxiedFact is the fact as the repository root's plan reads it: the
// repo object's bitbucket_proxied in the tfvars the run wrote under the
// repository's own workdir. present is false when the key is not there at
// all, which is what the module's optional(bool, false) reads as false — the
// same contract internal/infra's repoBitbucketProxied pins at the spec.
func repoProxiedFact(t *testing.T, slug string) (value, present bool) {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(wd, "gcp", "roots", "repo", infra.VarsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Repo map[string]json.RawMessage `json:"repo"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	raw, present := doc.Repo["bitbucket_proxied"]
	if !present {
		return false, false
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("repo.bitbucket_proxied = %s: %v", raw, err)
	}
	return value, true
}

// proxiedConvergeRig is proxiedRepoRig for a whole converge: the installation's
// database carries the budget backend `fugaro update --firebase-project` writes
// (the nodes the rules and policy stages act on), so one run reaches the
// repository stage and the policy stage behind it.
func proxiedConvergeRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r := newInitRig(t)
	// The installation is the default's managed one, so each gated step's record
	// names the account the run went as (D1014) and a hermetic world has none.
	isolateGateCredentials(t)
	r.repoReady(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
	})}
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	db.Set(budget.PathProject, initProjectName)
	db.Set(budget.PathMode, budget.ModeEnforce)
	db.Set(budget.PathLimits, map[string]any{"maxReserveMicros": 5_000_000})
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 5, rtdb_url: "+db.URL+", firebase_project: \""+initProject+"\" }\n")
	r.appendConfig(t, "credentials_service: { url: "+intakeTestCredentialsURL+" }\n")
	r.save(t)
	return r, db
}

// proxiedDropRig is proxiedRepoRig for an APPLYING run of a cascade
// repository: the installation's outputs carry the service's URL, which is what
// credentialsServiceProbe hands credentialsBundleReady — the probe takes the
// block from the outputs only where it has one, so without a URL there is
// nothing to read and the switch's record comes out off — and the base image is moved
// past cascadeSince, which refuseCascadeSkew measures an applying cascade
// checkout against (a --plan-only run is exempt from that gate, which is why
// the tests above sit at 0.4.0 and these cannot).
func proxiedDropRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := proxiedRepoRig(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"credentials_service": credentialsServiceOutput()})}
	// A plan with something in it: repoReady leaves the rig up to date, and a
	// run with no change to make applies nothing, which is not the apply this
	// file is about.
	r.script["plan"] = map[string]any{"exit": 2}
	// The address the credentials service answers at: update deploys the service
	// itself and records it (UO4a), and this rig does not run that stage.
	r.appendConfig(t, "credentials_service: { url: "+intakeTestCredentialsURL+" }\n")
	// update builds the image the repository is missing itself (UO4a took the
	// flag that skipped it away), through the builder seam.
	useFakeBuilder(t)
	r.save(t)
	rewriteConfigLine(t, "fugaro-base:0.4.0", "fugaro-base:"+nodeRelease)
	return r, db
}

// proxiedRepoCanonical is acme/sandbox as the published node spells it: the
// one repository every row of this file is about.
func proxiedRepoCanonical(t *testing.T) string {
	t.Helper()
	c, err := projectpolicy.Canonical("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// proxiedRepoBundle is the bundle document as the installation that has
// stored one model credential leaves it: enough for the switch's record and
// nothing for the git credential the drop takes away. The rows below add
// config.BitbucketSecret to it with brokeringBundleDoc where the token is the
// thing that moved.
func proxiedRepoBundle(t *testing.T) []byte {
	t.Helper()
	return []byte(config.AnthropicSecret + ": " + credsValue(t, "model") + "\n")
}

// flipAccessorAddr is the job account's own accessor on the repository's
// Bitbucket token, in the workflow this file's checkouts declare ("app":
// checkoutYAML's only workflow, where internal/infra's fixtures say "web").
// It is the address Readiness stops producing once the flip names the token,
// and the one a run applied by the release before it converges.
const flipAccessorAddr = `module.repo.module.workflow["app"].google_secret_manager_secret_iam_member.job["` + config.BitbucketSecret + `"]`

// flipStateDoc is the repository root's state as the release before the flip
// wrote it: the accessor above, beside the placeholder repoReady leaves for
// every root. The accessor is a binding, so it carries no attributes the run
// reads -- its values are the address's own -- and a state doc with the
// address alone is the whole of what the retirement's read needs.
func flipStateDoc(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"resources": []any{
			map[string]any{"address": "x"},
			map[string]any{"address": flipAccessorAddr, "mode": "managed", "type": "google_secret_manager_secret_iam_member", "name": "job"},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestUpdateRepoPlanOnlyDoesNotRefuseTheDrop: --plan-only applies nothing, so
// nothing is dropped and the gate has nothing to refuse — the same exemption
// the other refusals that stop a CHANGE carry (refuseClonesNotShipped,
// Readiness's D11 gate), unlike the disagreement above, which is a
// contradiction in the configuration itself. The row is the plan-only run of
// the refusal's own world: cascade checkout, node proxying the repository, and
// a bundle with no token.
func TestUpdateRepoPlanOnlyDoesNotRefuseTheDrop(t *testing.T) {
	r, db := proxiedDropRig(t)
	publishProxiedNode(t, db, true, proxiedRepoCanonical(t))
	putSwitchBundle(t, r, proxiedRepoBundle(t))
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "cascade", "aurora", ""))
	t.Chdir(dir)
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("a --plan-only run was refused over a drop it does not make: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("a --plan-only run applied %d time(s): %q", n, r.calls(t))
	}
}

// TestUpdateRepoPlanOnlyRefusesProxyDisagreement: the local entry and the
// published node disagreeing about whether acme/sandbox is proxied is refused
// under --plan-only exactly as it is under an applying run. The refusal exists
// because the next `fugaro project policy publish` from this config would move
// the fact under a running installation, and a plan that cannot be applied is
// not a plan: --plan-only exempts the refusals that stop a *change* (Readiness's
// D11 gate, refuseClonesNotShipped), never one that says the configuration
// itself is contradictory.
func TestUpdateRepoPlanOnlyRefusesProxyDisagreement(t *testing.T) {
	for _, args := range [][]string{
		{"update", "--repo", "--plan-only"},
		{"update", "--repo", "--plan-only", "--json"},
	} {
		r, db := proxiedRepoRig(t)
		r.appendConfig(t, "project_secrets:\n  bitbucket-token:\n    allow_data_to: [\"acme/sandbox\"]\n    proxy: true\n")
		r.save(t)
		// The node proxies the installation's token but admits another
		// repository, so acme/sandbox is not proxied by it.
		publishProxiedNode(t, db, true, "bitbucket/workspace-b/other")
		dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "oauth", "aurora", ""))
		t.Chdir(dir)
		out, errOut, err := executeStdin(t, "", args...)
		if err == nil {
			t.Fatalf("%v: the run exited 0 with a contradictory config\nstdout:\n%s\nstderr:\n%s", args, out, errOut)
		}
		if got := ExitCode(err); got != ExitUserError {
			t.Errorf("%v: exit %d, want %d", args, got, ExitUserError)
		}
		got := out + errOut + ErrorText(err)
		if !strings.Contains(got, "disagree about acme/sandbox") {
			t.Errorf("%v: the refusal does not name the disagreement: %q", args, got)
		}
		if len(r.ran(t, "apply")) != 0 {
			t.Errorf("%v: a --plan-only run applied: %q", args, r.calls(t))
		}
	}
}
