package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// A model credential the credentials service serves this repository is not
// the owner's to store and its unmounted container is not news: no job of
// such a repository mounts the key BY DESIGN (modules/workflow/sa.tf's drop,
// infra's dropModelMounts), so `fugaro update --repo` must neither list it
// under "Still missing" -- nor carry it into res.Missing, which --json prints
// -- nor put its container's note on the screen (the owner's report of
// 2026-11-30, whose own repository the service serves).
//
// Both halves of the arm are read here, because `all` takes both: the two
// Claude credentials, which the rule knows by name, and a model provider's
// key, whose logical name is the owner's own and says nothing about being a
// model credential -- so the rule is asked with the names the drop took
// (infra.ServedModelSecrets) and not by looking at the name
// (config.IsServiceHeldModelSecret). The provider rows are what go red if it
// looks at the name.
//
// Every rig below is a world the service really serves (the credentials rig's
// installation, its bundle and the project's allow-list) or one where it
// serves nothing at all, and the state of each is the release before the
// switch's: labelled containers, holding no version, which is exactly what the
// run used to ask the owner to fill.
//
// Mutation (run, restore): drop the served clause from
// config.IsServiceHeldModelSecret (or the skip in infra.SecretCommands) and
// the served rows list the key again; ask the rule by name alone -- drop the
// `dropped` clause -- and the provider key's row is the one that goes red.
func TestUpdateAsksNoModelKeyOfARepositoryTheServiceServes(t *testing.T) {
	servedKeyRig(t, true)
	before := logNames(t, "update")
	out, errOut, err := executeStdin(t, "", "update", "--repo")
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
	// The retirement's own listing of the accessors it deletes names addresses,
	// a fact about what goes away and no step for the owner.
	var shown []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.Contains(l, "google_secret_manager_secret_iam_member") {
			shown = append(shown, l)
		}
	}
	if strings.Contains(strings.Join(shown, "\n"), config.AnthropicSecret) {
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
	// The screen says the name and the log says which container it is: the ID
	// is what a rerun after a failed delete needs, and it costs the screen no
	// length (printRetireNotes).
	if !strings.Contains(log, standaloneSecret) || !strings.Contains(log, gcp.SecretID(mustSlug("bitbucket", "acme/sandbox"), standaloneSecret)) {
		t.Errorf("the note about %s is in the log without its Secret Manager ID, so a reader cannot tell which container holds the value:\n%s", standaloneSecret, log)
	}

	// And the same list in --json, which is the one a reader outside this
	// binary consumes: the key is in neither field the run reports.
	jstr, jerrOut, jerr := executeStdin(t, "", "update", "--repo", "--plan-only", "--json")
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

// The provider key is the same two facts about a name the rule cannot
// recognize: a logical name of the owner's own, which the `all` arm's drop
// takes like the Claude key's -- so it is no "Still missing" step and its
// container's note is no screen line, and the row below is what reads the
// difference between a rule asked with the drop's names and one asked by name.
//
// The world is the one KS13's widening is read in (the converge test's first
// row): an installation whose service is at the release that reads provider
// entries, a bundle holding this repository's entry for the provider its
// config names, and a project publishing an allow-list -- so the arm really is
// `all`, and a provider key that is a step here is one a switched repository
// would be asked to store while no run of it could ever read it.
func TestUpdateAsksNoProviderKeyOfARepositoryTheServiceServes(t *testing.T) {
	r := servedProviderKeyRig(t)
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	r.sm.Seed(gcp.SecretID(slug, servedProviderKey), map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: servedProviderKey,
	}, nil)
	before := logNames(t, "update")
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("the served repository's own update failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	text := out + errOut
	if strings.Contains(text, "secrets set "+servedProviderKey) {
		t.Errorf("the served repository is asked to store a provider key its own runs read from the service:\n%s", text)
	}
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, servedProviderKey) && strings.Contains(l, "no longer mounted") {
			t.Errorf("the served provider key's container is on the screen, where the run has nothing for the owner to do about it: %q", l)
		}
	}
	log := logsAdded(t, before, "update")
	if !strings.Contains(log, servedProviderKey) || !strings.Contains(log, "no longer mounted by any job") {
		t.Errorf("the note about the served provider key's container is in neither the screen nor the log, so nothing says the container is still there:\n%s", log)
	}
	jstr, jerrOut, jerr := executeStdin(t, "", "update", "--repo", "--plan-only", "--json")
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
		if strings.Contains(m, servedProviderKey) {
			t.Errorf("--json lists the served provider key as missing: %q", m)
		}
	}
	pkept := false
	for _, w := range doc.Warnings {
		if strings.Contains(w, servedProviderKey) && strings.Contains(w, "no longer mounted") {
			pkept = true
		}
	}
	if !pkept {
		t.Errorf("--json carries no note about the served provider key's container: %v", doc.Warnings)
	}
}

// The other half, and the one that keeps the rows above from being vacuous:
// with no credentials service for this repository the keys are missing exactly
// as they were, on the screen and in res.Missing, and the run tells the owner
// the command that stores each. The provider key is named beside the Claude
// key, because this repository's jobs mount it and nothing serves it: what the
// rows above keep off the list is what the service serves, and no more.
func TestUpdateStillListsTheKeyWhereTheServiceDoesNotServeIt(t *testing.T) {
	r := servedKeyRig(t, false)
	// The provider of the key the same repository's jobs mount, declared
	// without the bundle entry R12 would need: this is the world where the
	// service serves this repository nothing, provider key included.
	r.appendConfig(t, providerServedProviders)
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	r.sm.Seed(gcp.SecretID(slug, servedProviderKey), map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: servedProviderKey,
	}, nil)
	out, errOut, err := executeStdin(t, "", "update", "--repo")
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
	if !strings.Contains(text, servedProviderKey) || !strings.Contains(text, "secrets set "+servedProviderKey) {
		t.Errorf("a repository the service serves nothing of is no longer asked for the provider key its own jobs mount:\n%s", text)
	}
	jstr, jerrOut, jerr := executeStdin(t, "", "update", "--repo", "--plan-only", "--json")
	if jerr != nil {
		t.Fatalf("the unserved repository's own update failed in --json: %v\nstdout:\n%s\nstderr:\n%s", jerr, jstr, jerrOut)
	}
	var doc struct {
		Missing []string `json:"missing"`
	}
	if err := json.Unmarshal([]byte(jstr), &doc); err != nil {
		t.Fatalf("--json did not answer with the result document: %v\n%s", err, jstr)
	}
	found, pfound := false, false
	for _, m := range doc.Missing {
		if strings.Contains(m, config.AnthropicSecret) {
			found = true
		}
		if strings.Contains(m, servedProviderKey) {
			pfound = true
		}
	}
	if !found {
		t.Errorf("--json no longer lists the key of a repository the service does not serve: %v", doc.Missing)
	}
	if !pfound {
		t.Errorf("--json no longer lists the provider key of a repository the service does not serve: %v", doc.Missing)
	}
}

// standaloneSecret is a container of this repository that no job mounts and
// that is no model credential: the name the served rows read the screen line
// with. The checkout declares no such secret, so the only thing that knows it
// is the label the container carries.
const standaloneSecret = "app-signing-key"

// servedProviderKey is the logical name a model provider's key of this
// repository is stored under -- the `secret:` of the providers block
// (providerServedProviders) and the owner's own name for it, which says
// nothing about being a model credential: the rows above reach it through the
// drop's own record alone.
const servedProviderKey = "openrouter-api-key"

// servedKeyRig is modelFlipRig's world with the containers of a repository
// whose key was stored for it before the flip: anthropic-api-key, labelled and
// with no version -- the container `fugaro secrets set` wrote and Terraform
// keeps -- and one application secret's, which no job of this configuration
// mounts either. served decides whether the installation has the credentials
// service at all: false is the same world with the probe answering no block.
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

// servedProviderKeyRig is the world a provider key is served in, and it is the
// converge test's first row read for what the run SAYS rather than for the
// tfvars it writes: the credentials service at the release that reads provider
// entries (providerEntriesSince), a bundle holding this repository's entry for
// the provider its config names, and a project publishing an allow-list -- the
// three conditions R12 reads and KS13's widening needs. The repository root's
// applied tfvars are the previous release's `anthropic` — an input KS14's
// module no longer declares — which is the state a switched repository
// converges from.
func servedProviderKeyRig(t *testing.T) *imagesRig {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	r := credentialsRig(t)
	r.repoReady(t)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	r.appendConfig(t, providerServedProviders)
	credentialsOutputs(t, r)
	putSwitchBundle(t, r.initRig, []byte(providerServedBundle(t, providerEntry(t, providerServedProvider))))
	r.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	r.db.Set(projectpolicy.PathShared(), currentPolicyNodeServing())
	seedRepoRootVars(t, slug, `{"repo":{"model_secrets_served":"anthropic"}}`)
	seedInstallationTfvars(t, &initEngine{lc: &localcfg.Config{GCPProject: initProject}}, credentialsImageAt(providerEntriesSince))
	r.db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML(providerServedDoc, config.AuthAPIKey, "aurora", "")))
	return r
}
