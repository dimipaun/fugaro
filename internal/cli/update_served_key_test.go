package cli

//fugaro:labels update

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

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
	r := modelFlipRig(t, "api-key", config.AnthropicSecret, config.BudgetEnforce, served, modelAccessorAddr(config.AnthropicSecret))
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
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML(providerServedDoc, "api-key", "aurora", "")))
	return r
}
