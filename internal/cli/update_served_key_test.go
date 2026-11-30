package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

// A model credential the credentials service serves this repository is not
// the owner's to store and its unmounted container is not news: no job of
// such a repository mounts the key BY DESIGN (modules/workflow/sa.tf's drop,
// infra's dropModelMounts), so `fugaro update --repo` must neither list it
// under "Still missing" -- nor carry it into res.Missing, which --json prints
// -- nor put its container's note on the screen (the owner's report of
// 2026-11-30, whose own repository the service serves).
//
// The two rigs below are modelFlipRig's world -- the installation publishes an
// allow-list, the service is deployed, the bundle holds the key, the
// repository's root is applied -- with the container the release before the
// flip created: labelled, and holding no version, which is exactly the state
// the run used to ask the owner to fill. served=false is the same world
// without the service, where everything above stays as it always was.
//
// Mutation (run, restore): drop the served clause from
// config.IsServiceHeldModelSecret (or the skip in infra.SecretCommands) and
// the served rows list the key again; drop needsAnthropicKey's own guard and
// the hidden prompt and doctor's note disagree with the list.
func TestUpdateAsksNoModelKeyOfARepositoryTheServiceServes(t *testing.T) {
	servedKeyRig(t, true)
	before := logNames(t, "update")
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--no-build")
	if err != nil {
		t.Fatalf("the served repository's own update failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	text := out + errOut
	// The step's own shape ("name: <the container's ID>") and its command:
	// the other gates a repository that is not deployed yet carries are not
	// this row's (they are the same with or without the service), and a step
	// for the served key is what must not be there.
	if strings.Contains(text, config.AnthropicSecret+":") || strings.Contains(text, "secrets set "+config.AnthropicSecret) {
		t.Errorf("the served repository is asked to store a key its own run reads from the service:\n%s", text)
	}
	if strings.Contains(text, config.AnthropicSecret) {
		t.Errorf("the key of a served repository is on the screen, where the run has nothing for the owner to do about it:\n%s", text)
	}
	// The note is not lost, it moves: the container is still named, with its
	// Secret Manager ID, in the account the run keeps for itself (the log,
	// and --json's warnings).
	log := logsAdded(t, before, "update")
	if !strings.Contains(log, config.AnthropicSecret) || !strings.Contains(log, "no longer mounted by any job") {
		t.Errorf("the note about the served key's container is in neither the screen nor the log, so nothing says the container is still there:\n%s", log)
	}
	// The unmounted container that is NO model credential keeps the screen
	// line, and it stays one short line (CLAUDE.md): the fact, and where the
	// value is.
	var line string
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, standaloneSecret) {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("the run says nothing about the unmounted container %s, which the service serves nothing of:\n%s", standaloneSecret, text)
	}
	if n := len(line); n >= 140 {
		t.Errorf("the note is %d characters long, and a message a person reads stays under 140: %q", n, line)
	}

	// And the same list in --json, which is the one a reader outside this
	// binary consumes: the key is in neither field the run reports.
	jstr, jerrOut, jerr := executeStdin(t, "", "update", "--repo", "--no-build", "--plan-only", "--json")
	if jerr != nil {
		t.Fatalf("the served repository's own update failed in --json: %v\nstdout:\n%s\nstderr:\n%s", jerr, jstr, jerrOut)
	}
	var doc struct {
		Missing  []string `json:"missing"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(jstr), &doc); err != nil {
		t.Fatalf("--json did not answer with the result document: %v\n%s", err, jstr)
	}
	for _, m := range doc.Missing {
		if strings.Contains(m, config.AnthropicSecret) {
			t.Errorf("--json lists the served key as missing: %q", m)
		}
	}
	kept := false
	for _, w := range doc.Warnings {
		if strings.Contains(w, config.AnthropicSecret) && strings.Contains(w, "no longer mounted") {
			kept = true
		}
	}
	if !kept {
		t.Errorf("--json carries no note about the served key's container: %v", doc.Warnings)
	}
}

// The other half, and the one that keeps the rows above from being vacuous:
// with no credentials service for this repository the key is missing exactly
// as it was, on the screen and in res.Missing, and the run tells the owner the
// command that stores it.
func TestUpdateStillListsTheKeyWhereTheServiceDoesNotServeIt(t *testing.T) {
	servedKeyRig(t, false)
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--no-build")
	text := out + errOut
	if err != nil {
		t.Fatalf("the unserved repository's own update failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if !strings.Contains(text, "Still missing for acme/sandbox:") || !strings.Contains(text, config.AnthropicSecret) {
		t.Errorf("a repository the service serves nothing of is no longer asked for the key its own calls need:\n%s", text)
	}
	if !strings.Contains(text, "secrets set "+config.AnthropicSecret) {
		t.Errorf("the run does not name the command that stores the key:\n%s", text)
	}
	jstr, jerrOut, jerr := executeStdin(t, "", "update", "--repo", "--no-build", "--plan-only", "--json")
	if jerr != nil {
		t.Fatalf("the unserved repository's own update failed in --json: %v\nstdout:\n%s\nstderr:\n%s", jerr, jstr, jerrOut)
	}
	var doc struct {
		Missing []string `json:"missing"`
	}
	if err := json.Unmarshal([]byte(jstr), &doc); err != nil {
		t.Fatalf("--json did not answer with the result document: %v\n%s", err, jstr)
	}
	found := false
	for _, m := range doc.Missing {
		if strings.Contains(m, config.AnthropicSecret) {
			found = true
		}
	}
	if !found {
		t.Errorf("--json no longer lists the key of a repository the service does not serve: %v", doc.Missing)
	}
}

// standaloneSecret is a container of this repository that no job mounts and
// that is no model credential: the name the served rows read the screen line
// with. The checkout declares no such secret, so the only thing that knows it
// is the label the container carries.
const standaloneSecret = "app-signing-key"

// servedKeyRig is modelFlipRig's world with the containers of a repository
// whose key was stored for it before the flip: anthropic-api-key, labelled and
// with no version -- the container `fugaro secrets set` wrote and Terraform
// keeps -- and one application secret's, which no job of this configuration
// mounts either. served decides whether the installation has the credentials
// service at all: false is the same world with the probe answering no block.
//
// It returns the checkout's directory as well, because the two rows above run
// the command twice (the text one and the --json one) and the second has to
// run in the same checkout.
func servedKeyRig(t *testing.T, served bool) *initRig {
	t.Helper()
	r := modelFlipRig(t, config.AuthAPIKey, config.AnthropicSecret, config.BudgetEnforce, served, modelAccessorAddr(config.AnthropicSecret))
	if served {
		// The installation's block in the LOCAL config, which is where the
		// CLI's own readers find it: the repository's record (written by this
		// same run, init_credentials.go) is judged beside it, and a machine
		// with no block serves this repository nothing.
		r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	}
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	if !served {
		// The flip's own delete is not this row's: with no service the same
		// plan is the operator's own and the guard refuses it (the world of
		// TestUpdateRefusesADeleteTheModelFlipDoesNotMake), while this row is
		// about the missing list. Its tree holds the accessor the unserved
		// job keeps and has nothing to change.
		r.script["show -json@repo"] = map[string]any{"stdout": vaultStateDoc(t, modelAccessorAddr(config.AnthropicSecret))}
		r.script["show@repo"] = map[string]any{"stdout": planJSON(t)}
		r.save(t)
	}
	labels := func(logical string) map[string]string {
		return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: logical}
	}
	// The key's container holds no value: that is what made it a "Still
	// missing" step, and what the release before the flip left on the
	// owner's own installation.
	r.sm.Seed(gcp.SecretID(slug, config.AnthropicSecret), labels(config.AnthropicSecret), nil)
	// The application secret's holds one, so it is no missing step either
	// way: this row is about what the run SAYS about a container nothing
	// mounts, not about a value to store.
	r.sm.Seed(gcp.SecretID(slug, standaloneSecret), labels(standaloneSecret), []byte("value"))
	return r
}
