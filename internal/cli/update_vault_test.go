package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// vaultSecretName is the name the checkouts below declare in their workflow's
// own `secrets:` block — one name of the class B3.8's flip takes off the job
// (config.VaultFetchedSecretClasses), so the repository root's plan stops
// producing the job account's accessor on it.
const vaultSecretName = "sandbox-probe"

// vaultWorkflow is the workflow this file's checkouts declare: checkoutYAML
// writes one, named "app", where internal/infra's fixtures say "web".
const vaultWorkflow = "app"

// vaultAccessorAddr is that accessor, the address Readiness stops producing
// once the flip takes the class off the job, and the one a run applied by the
// release before it converges.
const vaultAccessorAddr = `module.repo.module.workflow["` + vaultWorkflow + `"].google_secret_manager_secret_iam_member.job["` + vaultSecretName + `"]`

// vaultStateDoc is the repository root's state as the release before the flip
// wrote it: the accessor in the address given, beside the placeholder repoReady
// leaves for every root. The accessor is a binding, so it carries no attributes
// the run reads — its values are the address's own — and a state doc with the
// address alone is the whole of what the retirement's read needs (flipStateDoc,
// the proxied flip's own copy of this shape).
func vaultStateDoc(t *testing.T, addr string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"resources": []any{
			map[string]any{"address": "x"},
			map[string]any{"address": addr, "mode": "managed", "type": "google_secret_manager_secret_iam_member", "name": "job"},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// vaultFlipRig is the world both rows below run in: an installation that
// publishes a node which admits acme/sandbox and does NOT proxy it, a
// credentials service deployed and this repository switched on, and a
// repository root whose state holds the accessor in addr while this tree's plan
// deletes it. The checkout's auth is cascade and the installation's
// outputs carry the service, so the switch answers true and
// Readiness takes the class off this job whatever the project's mode is; the
// repository is not proxied, so the delete in the plan is the workflow secret's
// accessor alone and nothing about the Bitbucket token or a model credential is
// in play (the two flips are separate, G22).
//
// The record already marks the name copied and the grammar already holds its
// value, which is what makes the accessor a delete fugaro itself decided: only
// a copied name goes (IS6, D3325), so a fetch of one the grammar does not hold
// yet — IS5's skipped name — keeps its mount, its accessors and its copy. IS5's
// copy is a late step of a converge and this flip is a plan of the repository
// root, so the update that copies a name is the one before the update that
// drops it; this rig is that second update's world.
func vaultFlipRig(t *testing.T, addr string) *initRig {
	t.Helper()
	r, db := proxiedDropRig(t)
	// The rows below are about the path an installation that is NOT managed
	// takes: the guard's own refusal is the one that names no address to pass, and in
	// a managed project the gate answers first with its own sentence and no flag
	// (D1012).
	r.unmarkedInstallation(t)
	publishProxiedNode(t, db, false, proxiedRepoCanonical(t))
	putSwitchBundle(t, r, proxiedRepoBundle(t))
	// The database the record is in is proven to be this installation's before
	// the run reads it — the config's Firebase project beside its URL, and the
	// mark that door writes (auroraMark) — which is what any installation with
	// a record has, and the door the record's reader asks before it trusts one
	// at all (budgetDBUnadopted). An installation whose database is unproven
	// reads no record: it drops nothing and keeps every mount, the direction
	// both halves of the migration fail in, and not a world this flip's own
	// test can be run in.
	rewriteConfigLine(t, "per_run_usd: 5", "per_run_usd: 5, firebase_project: "+initProject)
	db.Set(budget.PathMark, auroraMark())
	// The record's own entry for the name, and the value IS5's copy left in the
	// grammar the intake writes and the service serves: the two facts
	// copiedWorkflowSecrets reads, and both have to hold before any name goes.
	copiedDB, err := newBudgetClient(context.Background(), db.URL, true)
	if err != nil {
		t.Fatalf("opening the installation's budget database: %v", err)
	}
	if err := creds.WriteProjectSecrets(context.Background(), copiedDB, func(creds.ProjectSecrets, bool) (creds.ProjectSecrets, error) {
		return creds.ProjectSecrets{Version: creds.ProjectSecretsVersion}.
			WithRule(vaultSecretName, creds.ProjectSecretRule{Repos: []string{"acme/*"}}), nil
	}); err != nil {
		t.Fatalf("writing the record entry that marks %s copied: %v", vaultSecretName, err)
	}
	id, err := secretname.Project(vaultSecretName)
	if err != nil {
		t.Fatalf("secretname.Project(%q): %v", vaultSecretName, err)
	}
	r.sm.Seed(id, map[string]string{intake.LabelWorkflowSecret: intake.WorkflowSecretMarker}, []byte("grammar-"+vaultSecretName))
	// The repository root's two reads, scripted apart (the fake answers
	// "show -json" with no plan file for the state and "show" for the plan):
	// the state the release before the flip wrote holds the accessor, and this
	// tree's plan deletes it.
	r.script["show -json@repo"] = map[string]any{"stdout": vaultStateDoc(t, addr)}
	r.script["show@repo"] = map[string]any{"stdout": planJSON(t, retireChange(addr, "google_secret_manager_secret_iam_member", "delete"))}
	r.save(t)
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git",
		checkoutYAML("bitbucket", "cascade", "aurora", ", secrets: [{ name: "+vaultSecretName+", env: SANDBOX_PROBE }]"))
	t.Chdir(dir)
	fakeTerminal(t)
	return r
}
