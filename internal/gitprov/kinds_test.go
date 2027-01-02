package gitprov

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// The two tables below are the to-do list a second forge works from (D610,
// D611). D610 keeps GitLab out of 0.14 until it has a named need and its own
// reconciliation, and when it comes it is an L-sized change across config,
// infra, the builds, the credentials service and the skills; these tables are
// what says where the switches on a forge kind are today.
//
// The first table is Go, and TestEveryKindSwitchIsInventoried holds it complete:
// it finds a kind wherever a non-test Go file names one, as an identifier or as
// a string literal, and a file with no row fails. The second is hand-kept,
// because a yaml, a .tf, a .md or the console's TypeScript has no identifiers to
// parse: its rows name the sites outside Go, each with the line it must still
// carry, so a row that goes stale fails. Neither table sees a site nobody has
// listed yet — what makes the Go half complete is the scan, and the non-Go half
// is a list a reader has to keep, which is why the switches a third forge must
// visit are named here rather than left to be rediscovered.
//
// A file is the unit, not a line: a file may switch on the kinds in several
// places and one row covers them all, and what the row says is what the file
// does with them, because that is what a third kind has to answer again.
var forgeKindGoSites = map[string]string{
	"internal/credsvc/labelroute.go":                   "the label route's host, picked by whether the call names an App ID: GitHub with one, Bitbucket without",
	"internal/credsvc/laddercomment.go":                "the ladder comment's host, picked by whether the call names an App ID, as the label route's is",
	"internal/orchestrator/sensitivity/merge_floor.go": "a floor row named github for the .github path, not a forge kind",
	"internal/orchestrator/depbreaker.go":              "the names of the two code hosts' breakers (DepGitHub, DepBitbucket): a third host needs its own",
	"internal/cli/update_catalog_armhalf.go":           "an ARM half is built from GitHub sources only: the read mint is GitHub's, any other kind is skipped",
	"internal/cli/settings_read.go":                    "the provider a repository with none configured is read as (github), for its local_runs policy key",
	"internal/cli/bbprojects.go":                       "the Bitbucket workspaces a launch asks project keys of: only Bitbucket has projects",
	"internal/cli/user_link.go":                        "the flag, the ID form and the printed name of each host a person is linked on: a third host needs its own",
	"internal/cli/update_keys.go":                      "the key copy's project questions, asked for Bitbucket repositories only",
	"internal/cli/validate.go":                         "the validation of a Bitbucket project entry, which only a Bitbucket repository can match",
	"internal/cli/repo_images_migrate.go":              "the image-map keys a Bitbucket project pattern decides",
	"internal/config/project_secrets.go":               "the project form of allow_data_to, read for Bitbucket alone",
	"internal/access/accounts.go":                      "which of a person's linked account IDs is a host's: a third host needs its own field",
	"internal/creds/projectsecrets.go":                 "whether a secret rule names a project of a Bitbucket repository's workspace",
	"internal/credsvc/personprojects.go":               "the person project route: Bitbucket repositories alone",
	"internal/credsvc/repoprojectroute.go":             "the repository project route: the one kind that has projects",
	"internal/projectpolicy/match_project.go":          "the match of a bitbucket/<ws>/<key>/<repo> pattern, the one kind with projects",
	"internal/projectpolicy/repoproject.go":            "the split of a project pattern, which only Bitbucket reads a third segment as",
	"internal/projectpolicy/repoproject_admit.go":      "the Bitbucket workspaces whose project patterns need a lookup",
	"ee/ab/admit.go":                                   "the A/B admission of a Bitbucket repository",
	"ee/coordinator/cli/coordinator.go":                "the coordinator's read-only token source and the providers it opens",
	"ee/coordinator/cli/coordinator_settle.go":         "the kind each member of a change set is written through: the settle-only token is a GitHub installation token, so a member of another kind is reported rather than written to",
	"ee/coordinator/project.go":                        "the project-wide view's read mint, and the kinds it reads",
	"internal/backend/gcp/build.go":                    "the image build's credential env, its secret env and the provider it is given",
	"internal/backend/gcp/catalog.go":                  "the catalog build's credential env, its secret env and the provider it is given",
	"internal/backend/gcp/catalog_clone.go":            "the catalog build's clone step: the credential revoke is appended for a GitHub clone only",
	"internal/bbtokens/projectlookup.go":               "the kind the canonical repository of a project lookup must carry, before the workspace and the repository are read off it",
	"internal/catalog/fetch.go":                        "the kinds whose catalog sources this build can read (Readable)",
	"internal/claudeplugin/plan.go":                    "NOT a forge kind: the plugin marketplace's source, which is GitHub whatever a repository's provider is",
	"internal/cli/catalog_provider.go":                 "the credential environment a catalog build reads a Dockerfile with",
	"internal/cli/credentials_serve.go":                "the kind the App ID table's slug is derived with (task.Slug): the key the read route resolves a repository to, and the one kind whose read mint is signed as an App ID the project records (D3813)",
	"internal/cli/creds_rm.go":                         "the Bitbucket repositories a token removal must leave covered, and the per-repository job copies update would put back into the bundle",
	"internal/cli/doctor.go":                           "doctor's GitHub App checks and its slug",
	"internal/cli/doctor_brokering.go":                 "the repositories the brokering report reads",
	"internal/cli/exec.go":                             "--provider's admission of the two kinds beside fake",
	"internal/cli/followups.go":                        "the credential the parent pull request is read with, per provider: the shared seam's config-and-key read at a person's terminal, the credentials service's read mint in a coding agent's session",
	"internal/cli/gitcred.go":                          "`fugaro image git-credential`'s credential per provider, and the provider the entry mode asks the credentials service for",
	"internal/cli/gitcred_build.go":                    "the provider a build's entry-credential request is made for, and the GitHub half's App ID, which the request carries and the service's bundle does not",
	"internal/cli/init_credentials.go":                 "the git credential the switch's record requires of a GitHub repository's bundle, the App key, since the URL it hands out opens that far without one",
	"internal/cli/init_firebase.go":                    "the Firebase init's GitHub repositories",
	"internal/cli/init_policy_migrate.go":              "the policy migration's check that an allow-list reaching Bitbucket carries a token block",
	"internal/cli/init_repo_target.go":                 "init's GitHub App check on the provider a repository already names",
	"internal/cli/init_retire.go":                      "the Bitbucket repository whose shared job clones through the proxy alone: the retirement of its whole root waits for the switch (M2, D2306)",
	"internal/cli/mailbox.go":                          "a phone's merge is run by gh, so the repository its record names is read as a GitHub one",
	"internal/cli/known_failures.go":                   "the known-failing list is read from GitHub Actions alone: any other kind gets no list",
	"internal/cli/orchestrator_issuesync.go":           "the kind the repository an issue is read and opened on: the issue route reads and opens GitHub issues alone, so a repository this installation records as another kind is refused rather than reached for (B4, D2439)",
	"internal/cli/orchestrator_land.go":                "the landing step: a Bitbucket draft is marked ready by a person, and a Bitbucket merge goes through the credentials service; any other kind takes the GitHub path",
	"internal/cli/orchestrator_move_land.go":           "a draft is marked ready, or a draft again: the credentials service does it for a Bitbucket one, the GitHub path for any other kind",
	"internal/cli/orchestrator_labels.go":              "the kind the repository an item is on is labelled through: a GitHub one is refused without the App ID the credentials service signs its write with, and a Bitbucket one gets the client whose Supported is false (D2436)",
	"internal/cli/orchestrator_run.go":                 "the breaker a repository's host calls go through: a Bitbucket one's is bitbucket's, any other kind's is github's",
	"internal/cli/orchestrator_triage.go":              "the kind the triage opener opens a repository for: a Bitbucket one is read through the credentials service's proxy, any other kind through the GitHub path",
	"internal/cli/project_enroll.go":                   "the kind `project sync --bitbucket` lists a workspace's repositories through, and the kind each listed name is canonicalised as",
	"internal/cli/project_status.go":                   "the two enrolment rows only a GitHub repository has: the App installation read and the `github-app-key` container's version, which a Bitbucket repository answers with its workspace token instead",
	"internal/cli/project_enroll_bulk.go":              "the kinds a bulk `repos add` pattern may name: a GitHub pattern lists the App's repositories, a Bitbucket one a workspace's, any other kind is refused",
	"internal/cli/project_enroll_converge.go":          "the kind the enrolment reads off a repository's origin remote, and the GitHub-only App ID its repos: entry is built with",
	"internal/cli/project_enroll_starter.go":           "the starter fugaro.yaml's pull request: the one kind the CLI opens it for itself, reading the installation's own token, because it has no CLI to lean on (a save's host reads the same one, workspace_state.go)",
	"internal/cli/project_job.go":                      "the forge a launch with no checkout reads the ref's fugaro.yaml at: the repository entry's own provider, so a Bitbucket repository is read through the service's Bitbucket read path and the Bitbucket API and names no App ID — that value is the GitHub read's own (spec.md §5 of docs/run-without-checkout)",
	"internal/cli/publication_from.go":                 "the check that an upstream run's record names the repository it is stored under: the slug is tried as each kind (and fake) in turn, so a third forge's kind is one more entry",
	"internal/cli/reviewverify.go":                     "reading a pull request's head per provider",
	"internal/cli/context_ref.go":                      "the kind a context repository is read on: the run's own, and the refs error of a Bitbucket repository, which the launcher holds no credential to read",
	"internal/cli/run_allowlist.go":                    "the launch refusal of a Bitbucket run that names context repositories",
	"internal/cli/run.go":                              "the kind a launch resolves for the slug it runs on, refused for a read-only context repository the credentials service cannot fetch",
	"internal/cli/update_git_copies.go":                "the per-repository job copies of a git credential the update names, which only a Bitbucket repository has (D3911)",
	"internal/cli/update_retire_copies.go":             "the git credential containers the update retires once the bundle holds their value: the provider each repository's copy belongs to, picking the bundle key and the container (G21)",
	"internal/cli/update_landing_permissions.go":       "the GitHub App permissions landing needs, asked for GitHub repositories only",
	"internal/cli/update_repos_read.go":                "the enrolled list's read: the one kind whose App ID a repository's own entry may lack and the project's may lend it (F43); the other kind's read needs none",
	"internal/cli/workspace_state.go":                  "the host a state save is published through, per provider: GitHub through the owner's gh, Bitbucket through internal/gitprov, which is the half that has no CLI (WU15, D2807)",
	"internal/cli/update_route.go":                     "the credential route a member publishes (WS9, D2973): which of a repository's git credentials is the workspace's to serve and which is the project's own, read against the repository's own provider kind — a second forge's kind reaches no repository of an installation that is not on it",
	"internal/config/validate.go":                      "config.Providers, the config-side list, and the per-provider identity checks — held to runner.jobProviderKinds by internal/cli's TestProviderKindsAgreeWithTheConfigsList",
	"internal/creds/route.go":                          "the kind vocabulary a run routes each credential by: the model credentials a run's calls go out on and the two forge credentials, whose spellings are this package's own KindBitbucket and KindGitHub so a route and a forge line up, held to them by TestRouteNamesArePinned (C2)",
	"internal/credsvc/bitbucketmerge.go":               "the merge the service performs for the daemon, on Bitbucket only: GitHub merges with a minted token",
	"internal/credsvc/bitbucketproxy.go":               "the proxied Bitbucket request's provider",
	"internal/credsvc/bitbucketproxy_person.go":        "the person-proxied Bitbucket request's provider",
	"internal/credsvc/configmirror.go":                 "the config-mirror act: a repository the project records a GitHub App for is a GitHub mirror, any other a Bitbucket one (GM3, D4099)",
	"internal/credsvc/launch.go":                       "the launch route's repository: the slug a task names is tried as each kind in turn and the one that hashes to it is the repo's canonical form, never the caller's",
	"internal/credsvc/personact.go":                    "the person act route's push, always a Bitbucket one: the bundle's narrowest covering token is read as that kind (D3900)",
	"internal/credsvc/personaccounts.go":               "the accounts listing: GitHub's collaborators as the App, or Bitbucket's people with a token",
	"internal/credsvc/personcheck.go":                  "the person check route's App check, always a GitHub one: the body's repository is read as that kind (D3902)",
	"internal/credsvc/buildtoken.go":                   "the provider a build's credential is minted at, and which of the build route's two answers the call is served",
	"internal/credsvc/bundle_workspace.go":             "the pool's forge entries: the kind a shared entry is read as, and the accessor of the bundle that holds that kind's credential (WS15)",
	"internal/credsvc/github.go":                       "the credentials service's admission of a GitHub provider",
	"internal/credsvc/githubread.go":                   "the credentials service's GitHub read mint",
	"internal/credsvc/issueroute.go":                   "the provider the issue route serves: GitHub alone, and the kind its body-route admission checks the request's repository against (D2718, D3741)",
	"internal/credsvc/labelroute_bitbucket.go":         "the two spellings a body-route repository is put to the policy as, which is how the label route decides a name's host (D2736, D3741)",
	"internal/credsvc/mergemint.go":                    "the provider the merge mint serves: GitHub alone, and the kind its body-route admission checks the request's repository against (D3741)",
	"internal/credsvc/server.go":                       "the forge a run-scope claim set names, read off the deployment's own repository table (serverRunScope.forge): the provider segment of the canonical name that table holds, answered as the contract's own forge spelling (C-RS, I-RS)",
	"internal/credsvc/settlemint.go":                   "the settle mint serves GitHub alone, and the kind its body-route admission checks each member's repository against",
	"internal/credsvc/scope_workspace.go":              "the workspace's shared pool read for the Bitbucket tokens it declares: the node's own list is the store the scope serves a member's git credential from, while the model and GitHub entries are the cascade's and the mint's",
	"internal/credsvc/workflowsecrets.go":              "the code host a repository's own fugaro.yaml is read through for a workflow's secrets (UO7, D3459): the GitHub App mint, or the bundle's own Bitbucket token",
	"internal/followup/trust.go":                       "the two providers' trusted-account ID forms a project-wide trusted list is filtered to (ForProvider, R2), mirroring config.validateFollowup's patterns because the list is written without a provider in hand",
	"internal/gitprov/gitprov.go":                      "KindForHost and KindForURL's host table",
	"internal/gitprov/kinds.go":                        "the declaration itself",
	"internal/gitprov/providers/providers.go":          "FromEnv and Proxied's admission of a kind, and the refusal's text",
	"internal/gitproxy/rules.go":                       "the proxy's repository routes, whose canonical path is built from the kind",
	"internal/imagesurvey/signals.go":                  "NOT a forge kind: the bitbucket-pipelines.yml marker the survey looks for",
	"internal/identitywire/runscope.go":                "the run-scope contract's two forge spellings (Forge, ForgeGitHub and ForgeBitbucket), which are the claim a run's identity carries and not a host table: the kinds a launcher may claim are config.Providers', and a third forge's kind reaches this file as one more constant and one more row here",
	"internal/infra/catalogcheck.go":                   "the catalog check's credential per provider",
	"internal/infra/jobsurvivors.go":                   "sharedJobProviders: the kinds a shared coding job serves (SharedJobProvider)",
	"internal/infra/spec.go":                           "GitSecret, the git user and the credential the spec mounts",
	"internal/localcfg/exclude.go":                     "exclude_repos' @KEY project form, which only Bitbucket has; every other entry names any provider",
	"internal/localcfg/localcfg.go":                    "the owner's shared list's own kind: the two forge kinds spelled as the route record spells them (WorkspaceSharedBitbucket, WorkspaceSharedGitHub, R4), beside the model kind that is no forge at all",
	"internal/pluginwire/remove.go":                    "the plugin wire's removal, and the source kind it refuses to take a pin out of",
	"internal/pluginwire/status.go":                    "the plugin wire's GitHub-only status form",
	"internal/projectpolicy/bitbucket.go":              "the published policy's Bitbucket block and its canonical slug",
	"internal/projectpolicy/issuesync.go":              "the issue adapter's provider member (issue_sync.github), which a second forge's issue route would spell beside it",
	"internal/projectpolicy/tokens_shape.go":           "the reach one Bitbucket token's coverage may name: the provider segment itself (ValidBitbucketTokenCoverage), which a second forge's tokens would spell the same way",
	"internal/repofiles/reader.go":                     "the default branch's commit: Bitbucket is asked by the branch's name, every other host by the empty ref",
	"internal/runner/context_repos.go":                 "the kind a read-only context repository has to be on: a task that names one for another provider is refused (D613)",
	"internal/runner/prflow.go":                        "the PR flow's Bitbucket form",
	"internal/runner/project.go":                       "the runner's kind for a slug, and the list the refusal names",
	"internal/runner/provision.go":                     "the follow-up gate only the GitHub repositories pass",
	"internal/runner/refused.go":                       "the refusals only a GitHub repository reaches",
	"internal/runner/reviewmode.go":                    "review mode's Bitbucket form",
	"internal/runner/runner.go":                        "the run's provider kind, its host table and NoWorkflows",
	"internal/runner/runnertest/runnertest.go":         "the slug the test runner fixtures a GitHub repository with",
	"internal/settings/meta_layer.go":                  "the forge kinds the metadata table offers a console for layer.defaults.git.provider: config.Providers written out rather than read, which internal/cli's TestSettingsMetaLayerComplete holds to it",
}

// forgeKindNonGoSites are the places outside Go where a forge kind is written
// down, each with a line it must still carry: the plugin's skills, the image
// build's credential step, Terraform's secret name and the three conditions
// only GitHub satisfies, and the schema. No scan finds these (a yaml, a .tf or
// a .md has no Go identifiers to parse), so this half is checked for staleness
// alone — each row's needle must still be there, or the row is the to-do list
// pointing at nothing.
//
// A new non-Go site is not caught by anything: this list is a reader's to keep,
// which is why it names every switch a third forge has to visit today.
//
// The console is the one such artifact that is deliberately NOT here, and a
// second forge still has to visit it: it holds a launch and a pull-request
// provider list, a per-provider link host and its own provider type. Its files
// are not paths this module may name — the module's console boundary test keeps
// every Go file from writing one down unless the file is on its allow-list, a
// list whose size is pinned so an entry is an argued widening of that boundary
// rather than a habit (plan Task 0.3 a3) — so its half of this to-do list is the
// console's to keep.
var forgeKindNonGoSites = []struct {
	path   string
	needle string
	what   string
}{
	{
		path:   "images/derived/cloudbuild.yaml",
		needle: "PROVIDER=bitbucket",
		what:   "the image build's credential step, Bitbucket form (the GitHub one is build.go's env)",
	},
	{
		path:   "deploy/terraform/gcp/modules/installation/variables.tf",
		needle: `alltrue([for r in var.coordinator.repos : r.provider != "github"])`,
		what:   "the coordinator's App ID, required exactly when one of the repositories it reconciles is GitHub (a coordinator whose repositories are all Bitbucket names no App)",
	},
	{
		path:   "deploy/terraform/gcp/modules/installation/coordinator.tf",
		needle: `for r in var.coordinator.repos : r.provider == "github"`,
		what:   "the repositories the coordinator mints an App token for",
	},
	{
		path:   "plugin/skills/setup/reference/discovery.md",
		needle: "`github.com` is `github`, `bitbucket.org` and `ssh.bitbucket.org` are `bitbucket`",
		what:   "the setup skill's reading of git.provider off a remote",
	},
	{
		path:   "plugin/skills/setup/SKILL.md",
		needle: "`github-app-key` for GitHub, `bitbucket-token` for Bitbucket",
		what:   "the setup skill's credential name per provider",
	},
	{
		path:   "schemas/fugaro.schema.json",
		needle: `"provider": { "enum": ["github", "bitbucket"] }`,
		what:   "fugaro.yaml's schema for git.provider",
	},
}

// TestKindsListedOnce checks that Kinds is the whole list: every kind constant
// this package declares is in it, and each is in it once. A third forge is then
// a declaration and one entry, and a constant that is declared but not listed
// (or listed twice) fails here rather than in whichever switch forgot it.
func TestKindsListedOnce(t *testing.T) {
	declared := declaredKindConstants(t)
	if len(declared) == 0 {
		t.Fatal("no `Kind* = \"…\"` constant found in this package: the scan looks in the package's own non-test files")
	}
	listed := slices.Clone(Kinds)
	slices.Sort(listed)
	want := make([]string, 0, len(declared))
	for _, c := range declared {
		want = append(want, c.value)
	}
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Errorf("Kinds = %v, want the kinds this package declares, in any order: %v.\nA kind is declared once and listed once; a new one is both", Kinds, want)
	}
	seen := map[string]bool{}
	for _, kind := range Kinds {
		if seen[kind] {
			t.Errorf("Kinds lists %q twice", kind)
		}
		seen[kind] = true
	}
}

// TestEveryKindSwitchIsInventoried holds forgeKindGoSites to the module: every
// non-test Go file that names a forge kind — as the identifier or as the string
// — is a row, and every row is a file that still names one. It reads the syntax
// tree, not the text, so a comment that mentions one is not a hit; it reads a
// string literal, so a file that spells a kind out (config.Providers,
// runner.jobProviderKinds, a `provider == "github"`) is one, which is what makes
// the table complete for Go — a file whose only kind test is `k == "github"`
// cannot pass this guard unlisted. Two rows record a literal that is not a forge
// kind at all, because the scan cannot tell the difference and a reader can.
//
// A row pointing into a tree this checkout does not carry at all is skipped:
// CI's core-without-ee job deletes ee/ and then builds and tests the untagged
// core, and a guard that a licence-boundary workflow takes down is a guard that
// gets weakened. See absentTree.
func TestEveryKindSwitchIsInventoried(t *testing.T) {
	kinds := kindSet{}
	declared := declaredKindConstants(t)
	kinds.names = make(map[string]bool, len(declared))
	kinds.values = make(map[string]bool, len(declared))
	for _, c := range declared {
		kinds.names[c.name] = true
		kinds.values[c.value] = true
	}
	root := testutil.ModuleRoot()
	found := map[string][]string{}
	err := eachModuleGoFile(root, func(rel, path string) error {
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		uses, err := kindUses(path, kinds)
		if err != nil {
			return err
		}
		if len(uses) > 0 {
			found[rel] = uses
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatalf("no non-test Go file under %s names a forge kind: the scan is looking in the wrong place", root)
	}
	for rel, uses := range found {
		if _, ok := forgeKindGoSites[rel]; !ok {
			t.Errorf("%s names %s, and forgeKindGoSites has no row for it: add the row and say what the file does with the kinds — or that the kind it spells is not a provider kind — because a second forge has to visit it too",
				rel, strings.Join(uses, ", "))
		}
	}
	for rel := range forgeKindGoSites {
		if _, ok := found[rel]; ok {
			continue
		}
		// ee/ is deleted before the core-without-ee job builds and tests the
		// untagged core, so a row under a tree this checkout does not carry at
		// all is skipped: the row is not stale, the tree is simply not here.
		// A row whose own package was deleted is a stale row like any other,
		// and absentTree asks about the top-level tree for exactly that reason.
		if absentTree(root, rel) {
			continue
		}
		t.Errorf("forgeKindGoSites lists %s, which names no forge kind any more: drop the row, or restore the file to %s", rel, strings.Join(namesIn(kinds.names), ", "))
	}
	for _, site := range forgeKindNonGoSites {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(site.path)))
		if err != nil {
			t.Errorf("forgeKindNonGoSites lists %s (%s) and it cannot be read: %v", site.path, site.what, err)
			continue
		}
		if !strings.Contains(string(src), site.needle) {
			t.Errorf("forgeKindNonGoSites lists %s (%s) and it no longer carries %q: a third forge still has to change this site, so fix the row to the line it has now",
				site.path, site.what, site.needle)
		}
	}
}

// TestAbsentTreeSkipsOnlyAWholeMissingTree pins the rule the stale-row half of
// TestEveryKindSwitchIsInventoried rests on: a row is skipped only when the
// whole top-level tree it points into is gone (CI's core-without-ee job deletes
// ee/), and NOT when the package the row names was deleted — that is a stale
// row and has to be reported, because a listed package that disappears takes
// its switch with it and nothing else would notice.
func TestAbsentTreeSkipsOnlyAWholeMissingTree(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"internal/runner", "deploy/terraform"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		rel  string
		want bool
		why  string
	}{
		{"ee/ab/admit.go", true, "ee/ is not in this checkout at all: the core-without-ee job deletes it"},
		{"internal/runner/runnertest/runnertest.go", false, "internal/ is here and this package is not: a deleted package is a stale row"},
		{"internal/runner/runner.go", false, "the tree is here and so is the file"},
		{"deploy/terraform/gcp/main.tf", false, "the tree is here and the file is not: a stale row"},
		{"main.go", false, "a module-root row has no tree above it that can be missing"},
	} {
		if got := absentTree(root, tc.rel); got != tc.want {
			t.Errorf("absentTree(%q) = %v, want %v: %s", tc.rel, got, tc.want, tc.why)
		}
	}
}

// absentTree reports whether a row points into a whole tree this checkout does
// not carry: the row's TOP-LEVEL directory under the module root — ee/,
// internal/, deploy/ — is not there at all. That is CI's core-without-ee job,
// which deletes ee/ and then builds and tests the untagged core: the row is not
// stale, the tree is simply not here.
//
// It asks about the top-level component and not the row's own directory on
// purpose. A package deleted outright must be reported as the stale row it is,
// and a rule that shrugged at any missing parent directory would wave exactly
// that through: rm -rf internal/runner/runnertest would leave its row silently
// unreported. See TestAbsentTreeSkipsOnlyAWholeMissingTree.
func absentTree(root, rel string) bool {
	top, _, nested := strings.Cut(rel, "/")
	if !nested {
		// A row naming a module-root file has no tree above it that can be
		// missing: the module root is always here, so the file's absence is a
		// stale row.
		return false
	}
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(top)))
	return errors.Is(err, fs.ErrNotExist)
}

// kindConst is one `Kind* = "…"` constant of this package.
type kindConst struct{ name, value string }

// declaredKindConstants reads this package's own kind constants out of its
// source, ordered by name. Reading them rather than writing them out again is
// what makes a new kind visible to both tests above without either being
// edited: the constants are the list, and every kind is named by a constant
// whose name starts with Kind.
func declaredKindConstants(t *testing.T) []kindConst {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var out []kindConst
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, ident := range vs.Names {
					if !strings.HasPrefix(ident.Name, "Kind") || i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					value, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("%s: %s: %v", name, ident.Name, err)
					}
					out = append(out, kindConst{name: ident.Name, value: value})
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b kindConst) int { return strings.Compare(a.name, b.name) })
	return out
}

// kindSet is the kinds as a scan has to look for them: by the identifier a
// switch names them with, which is the spelling a constant gives, and by the
// string a file that has no constant to name spells instead. Both are the kind
// written down, and a file that writes either down is one a second forge has to
// visit.
type kindSet struct {
	names  map[string]bool
	values map[string]bool
}

// namesIn is a set of identifiers as a sorted list, for a message.
func namesIn(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// kindUses parses one Go file and answers, sorted, the kinds it writes down:
// the identifiers it names them by, and the exact string literals that spell
// one. Parsing rather than grepping is what keeps a comment out of the result,
// and reading every ast.Ident is what catches both the qualified use
// (gitprov.KindGitHub, whose Sel is an Ident) and the unqualified one inside
// this package.
//
// The literals are matched on their unquoted value, so a file that writes
// `kind == "github"` is a hit -- that is a switch on the kind like any other,
// and B3 is told to work from this table. A literal that merely contains a kind
// ("bitbucket-pipelines.yml", a URL) is not: matching whole values is what keeps
// the table a list of switches rather than a list of every string that mentions
// a forge. The literal comes back as Go source, quoted, so a message shows the
// reader what the file actually says.
func kindUses(path string, kinds kindSet) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if kinds.names[x.Name] {
				add(x.Name)
			}
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return true
			}
			if v, err := strconv.Unquote(x.Value); err == nil && kinds.values[v] {
				add(strconv.Quote(v))
			}
		}
		return true
	})
	slices.Sort(out)
	return out, nil
}

// eachModuleGoFile walks the module and calls fn with every .go file in it, as
// a module-relative slash path and as a path to read. Dot-directories,
// underscore-directories and testdata/ are skipped, as they are for the module
// itself: none of them is a package the go tool builds.
func eachModuleGoFile(root string, fn func(rel, path string) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata") {
				return fs.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return fn(filepath.ToSlash(rel), path)
	})
}
