package cli

//fugaro:labels update

// KS16's second acceptance clause: the installation's project-wide model
// containers follow KS15's rule. A container is deleted only once the
// credentials bundle holds its newest value — its copy — and no deployed job
// names it any more, and the deletion is the installation root's own
// `google_secret_manager_secret.project` instance leaving Terraform's state
// first (R7, U5): the module's prevent_destroy refuses a plan that would drop
// it, so the state removal is what makes the delete reachable at all.
//
// The two pieces the run applies are pinned here as the run applies them, in
// this order: infra.RetiredProjectModelCopies (which container has a copy, the
// class being infra.ProjectModelContainers), then infra.ProjectCopiesToDelete
// (whether anything deployed still names it, and whether that read was made at
// all — the same gate D3325's copies pass). What is NOT pinned here is a
// deletion end to end through `fugaro update`, and that is a fact about this
// release rather than a gap in the test: while the installation still derives a
// container for a model credential (projectSecretContainers, tfvars.go), the
// run subtracts it before it marks or deletes anything (infra.UnplannedCopies),
// which is the subtraction the last case below pins.

import (
	"maps"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// projectModelKeys is one operator's installation: a provider key, the
// project's Anthropic key and a named Claude account's token are all
// project-wide containers a shared project job mounts, and the Bitbucket token
// and the GitHub App key sit beside them as the two the model drop never
// reaches.
const projectModelKeys = "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\n" +
	"runs_bucket: fugaro-runs-proj-1234\nregistry: us-east5-docker.pkg.dev/proj-1234/fugaro\nuser: test@example.com\n" +
	"providers:\n  team-a:\n    kind: anthropic-compat\n    base_url: https://openrouter.invalid/api\n    auth: bearer\n    secret: team-a-api-key\n    models: [\"deepseek/*\"]\n" +
	"claude_accounts:\n  work: { allow_data_to: [acme/app] }\n" +
	"project_secrets:\n" +
	"  " + config.AnthropicSecret + ": { allow_data_to: [acme/app] }\n" +
	"  " + config.BitbucketSecret + ": { allow_data_to: [acme/app] }\n" +
	"  " + config.GitHubAppKeySecret + ": { allow_data_to: [acme/app] }\n" +
	"profiles:\n  standard: { provider: github, cpu: 1, memory: 2Gi, timeout_class: 1h, allow_repos: [github/acme/*], claude_accounts: [work] }\n"

func TestAProjectModelContainerIsDeletedOnlyAfterItsCopy(t *testing.T) {
	lc, err := localcfg.Parse([]byte(projectModelKeys))
	if err != nil {
		t.Fatal(err)
	}
	containers := infra.ProjectModelContainers(lc)
	providerKey, account := "team-a-api-key", config.ClaudeAccountSecret("work")
	want := []string{config.AnthropicSecret, account, providerKey}
	if got := slices.Sorted(maps.Keys(containers)); !slices.Equal(got, want) {
		t.Fatalf("the project-wide model containers are %v, want %v: the class is the containers a shared job mounted a model credential from, and nothing else", got, want)
	}
	for _, notModel := range []string{config.BitbucketSecret, config.GitHubAppKeySecret} {
		if _, ok := containers[notModel]; ok {
			t.Errorf("%s is in the model class: a container the class does not carry is never retired by it, and the drop takes model credentials alone (D3005)", notModel)
		}
	}

	// What the bundle's reading found a value for. The provider key is read
	// from the reading's own flag and not from its names: the bundle holds it
	// under config.ProviderKeyAccount, which no container is stored under
	// (readCredentialsBundle).
	names := map[string]bool{config.AnthropicSecret: true, "work": true}
	copied := copiedModelNames(lc, containers, names, false)
	if wantCopied := []string{config.AnthropicSecret, account}; !slices.Equal(copied, wantCopied) {
		t.Fatalf("the containers whose value the bundle holds are %v, want %v: a reading without the provider key names its container nowhere, and an account is served under its account name", copied, wantCopied)
	}
	if got := copiedModelNames(lc, containers, names, true); !slices.Equal(got, want) {
		t.Fatalf("with the bundle holding the provider key the copying names are %v, want %v", got, want)
	}

	// The rule, in R7's order: the copy first, then the mount.
	copies := infra.RetiredProjectModelCopies(containers, copiedModelNames(lc, containers, names, true))
	mounted := map[string]bool{containers[account]: true}
	deletable := infra.ProjectCopiesToDelete(copies, mounted, true)
	if got, wantDeletable := sortedIDs(deletable), []string{containers[config.AnthropicSecret], containers[providerKey]}; !slices.Equal(got, wantDeletable) {
		t.Fatalf("the deployable containers are %v, want %v: the account's container is named by a deployed job, so it stays alive and is asked about again (G4)", got, wantDeletable)
	}
	// The second half of "only after its copy": the provider key's value is in
	// the bundle only in the reading above, and a container whose value the
	// bundle does not hold is never one of the retirable set — deleting it
	// would take the last copy of the credential with it.
	if got := infra.RetiredProjectModelCopies(containers, copiedModelNames(lc, containers, names, false)); len(got) != 2 {
		t.Fatalf("the retirable containers without the provider key's value are %v: only the two the bundle holds may be named", got)
	}
	if got := infra.RetiredProjectModelCopies(containers, copiedModelNames(lc, containers, map[string]bool{}, false)); len(got) != 0 {
		t.Errorf("the retirable containers of a bundle holding nothing are %v, want none: the copy is what a deletion waits for (KS15, D3005)", got)
	}
	// A read that could not be made is not "nothing names it": every container
	// stays, and the next update asks again.
	if got := infra.ProjectCopiesToDelete(copies, mounted, false); len(got) != 0 {
		t.Errorf("with the deployed jobs unanswered the deletable containers are %v, want none", got)
	}

	// The state half, which is what makes the delete reachable at all: the
	// container is the installation root's own for_each instance, and it leaves
	// Terraform's state before the plan that prevent_destroy would refuse (U5).
	state := []string{
		"module.installation.google_secret_manager_secret.project[\"" + config.AnthropicSecret + "\"]",
		"module.installation.google_secret_manager_secret.project[\"" + providerKey + "\"]",
		"module.installation.google_secret_manager_secret.project[\"" + account + "\"]",
	}
	if got := infra.ProjectCopyRemovals(state, deletable); !slices.Equal(got, state[:2]) {
		t.Errorf("the addresses leaving Terraform's state are %v, want %v: the state removal is the retirable set's own instances, and the account's row stays while a job names its container", got, state[:2])
	}

	// And the subtraction that makes this class inert for as long as the
	// release still derives the container: a name the run's own configuration
	// plans is left exactly as it is, marked by nobody.
	planned := map[string]string{providerKey: containers[providerKey]}
	if got := infra.UnplannedCopies(copies, planned); len(got) != 2 || slices.ContainsFunc(got, func(cp infra.ProjectCopy) bool { return cp.Name == providerKey }) {
		t.Errorf("with the configuration still planning the provider key's container the run retires %v, want the other two: a copy the run's own plan still produces is not retired out from under it", got)
	}
}

// sortedIDs is the container IDs of copies, sorted, so a table's answer is
// compared as a set and not as an order.
func sortedIDs(copies []infra.ProjectCopy) []string {
	out := make([]string, 0, len(copies))
	for _, cp := range copies {
		out = append(out, cp.ID)
	}
	slices.Sort(out)
	return out
}
