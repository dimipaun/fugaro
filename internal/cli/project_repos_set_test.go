package cli

//fugaro:labels project

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// project_repos_set.go's tests (G10, D1173, docs/config-management/spec.md
// §3.4): the two shapes a bare scalar cannot express, in this machine's project
// config.
//
//   - a job profile's block, addressed by name (D1163), which is the seven keys
//     the registry spells job_profiles.* and this file spells profiles.*
//     (TestProjectReposSetWritesAJobProfileBlock), and the refusal of a name
//     that is neither defined nor given the provider a new profile owes
//     (TestProjectReposSetRefusesAnUnknownProfile);
//   - a repository's workflow selection, written whole rather than one item at
//     a time (TestProjectReposSetWritesAWorkflowSelection), which is the shape
//     the generic writer's --add/--remove cannot express;
//   - the chain both shapes end on: the keys a write makes are the ones the
//     table declares a step for, so the command runs that step rather than
//     handing the reader to a second command
//     (TestProjectReposSetRunsTheStepItOwes), and --no-apply is the one word
//     that saves the write and leaves the step to `fugaro apply`;
//   - the other half of D1173: the repos.* scalars and lists are the GENERIC
//     writer's (TestSettingsSetReposScalarWritesTheReposBlock);
//   - the fence the SEC marking is about: a job profile carries secrets and
//     allow_repos, so a coding agent's session writes none of it
//     (TestProjectReposSetIsRefusedInACodingAgentsSession).
//
// Every fixture is a file localcfg.Parse accepts, because the write path holds
// the edited bytes against that loader before writing them (settingsReparse).
// What a profile's VALUES owe — a known provider, a Cloud Run cpu/memory shape,
// a duration timeout_class — is projectpolicy.validProfiles' at the next
// `fugaro project policy publish`, which is stated in the command's own help.

// projectReposLocalConfig is the local config these tests write into: one job
// profile and one repository, so each shape has something to change and
// something the write must leave alone.
const projectReposLocalConfig = `profiles:
  standard:
    provider: github
    cpu: 2
    memory: 4Gi
    timeout_class: 6h
claude_accounts:
  team-a:
    allow_data_to:
      - acme/app
repos:
  acme/app:
    provider: github
    base_branch: main
    workflows:
      - web
`

// projectReposConfig reads the test's project config back as the command left
// it.
func projectReposConfig(t *testing.T) (string, *localcfg.Config) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the config after the write: %v", err)
	}
	return path, lc
}

// TestProjectReposSetWritesAJobProfileBlock is the plan's red step: the
// subcommand does not exist before it. The block is created under the name
// --job-profile addresses, with the keys the flags name, and both the profile
// and the repository the file already held are left alone. A profile's
// allow_repos is retired (D4190), so the write carries none and the block
// states none.
//
// --no-apply, because this test's subject is the write and not the chain (AP9,
// D1565): the keys are `job_profiles.*` ones, so the write owes the policy
// stage, and this fixture's project cannot have that publish — it declares a
// github job profile with no App ID recorded, which is a step this machine
// cannot run. What the command owes is asserted in the test below and in the
// settings family's own test beside this one.
func TestProjectReposSetWritesAJobProfileBlock(t *testing.T) {
	settingsWriteHomeWith(t, projectReposLocalConfig)
	path := os.Getenv("FUGARO_CONFIG")

	out, _, err := execute(t, "project", "repos", "set", "--job-profile", "gpu",
		"--provider", "github", "--cpu", "4", "--memory", "8Gi", "--timeout-class", "12h",
		"--secrets", "acme-db,acme-queue", "--claude-accounts", "team-a",
		"--no-apply")
	if err != nil {
		t.Fatalf("project repos set --job-profile: %v\n%s", err, out)
	}
	if !strings.Contains(out, "saved, not live yet: "+initflow.Policy+" still owed") {
		t.Errorf("--no-apply does not say the write is saved and the publish is owed:\n%s", out)
	}
	after := readFileString(t, path)
	// The write splices the profile into the file's own `profiles:` block, so
	// what "left alone" means here is that the blocks the file already carried
	// are still byte for byte what they were.
	for _, keep := range []string{
		"claude_accounts:\n  team-a:\n    allow_data_to:\n      - acme/app\n",
		"repos:\n  acme/app:\n    provider: github\n    base_branch: main\n    workflows:\n      - web\n",
	} {
		if !strings.Contains(after, keep) {
			t.Errorf("the write changed the block the file already held:\n%s", after)
		}
	}
	_, lc := projectReposConfig(t)
	pr, ok := lc.Profiles["gpu"]
	if !ok {
		t.Fatalf("profiles.gpu is not in the config after the write:\n%s", after)
	}
	if pr.Provider != "github" || pr.CPU != 4 || pr.Memory != "8Gi" || pr.TimeoutClass != "12h" {
		t.Errorf("profiles.gpu = %+v, want provider github, cpu 4, memory 8Gi and timeout_class 12h", pr)
	}
	if want := []string{"acme-db", "acme-queue"}; !slices.Equal(pr.Secrets, want) {
		t.Errorf("profiles.gpu.secrets = %v, want %v", pr.Secrets, want)
	}
	if pr.AllowReposWritten() {
		t.Errorf("profiles.gpu.allow_repos = %v: the key is retired, so the write states none (D4190)", pr.AllowRepos)
	}
	if want := []string{"team-a"}; !slices.Equal(pr.ClaudeAccounts, want) {
		t.Errorf("profiles.gpu.claude_accounts = %v, want %v", pr.ClaudeAccounts, want)
	}
	if std := lc.Profiles["standard"]; std.Provider != "github" || std.CPU != 2 || std.Memory != "4Gi" || std.TimeoutClass != "6h" {
		t.Errorf("the profile the file already held changed: %+v", std)
	}
	if r := lc.Repos["acme/app"]; r.BaseBranch != "main" || !slices.Equal(r.Workflows, []string{"web"}) {
		t.Errorf("the repository the file already held changed: %+v", r)
	}
}

// TestProjectReposSetWritesAWorkflowSelection: the repository's selection is
// written whole — a second run replaces it rather than adding to it — and the
// entry's other members are untouched. A repository the project's config does
// not list is refused before the file is read, because a selection stored under
// a name nothing looks up is a line the operator would never see fail.
//
// The writes carry --no-apply for the reason the profile test's does: the entry
// owes the policy stage, and this fixture's project cannot have that publish.
// TestProjectReposSetRunsTheStepItOwes is the other half — the same write
// without the flag, where the step is what stops it.
func TestProjectReposSetWritesAWorkflowSelection(t *testing.T) {
	settingsWriteHomeWith(t, projectReposLocalConfig)
	path := os.Getenv("FUGARO_CONFIG")

	out, _, err := execute(t, "project", "repos", "set", "acme/app", "--workflows", "web,docs", "--no-apply")
	if err != nil {
		t.Fatalf("project repos set acme/app --workflows: %v\n%s", err, out)
	}
	if !strings.Contains(out, "saved, not live yet: "+initflow.Policy+" still owed") {
		t.Errorf("--no-apply does not say the write is saved and the publish is owed:\n%s", out)
	}
	_, lc := projectReposConfig(t)
	if want := []string{"web", "docs"}; !slices.Equal(lc.Repos["acme/app"].Workflows, want) {
		t.Fatalf("repos.acme/app.workflows = %v, want %v", lc.Repos["acme/app"].Workflows, want)
	}
	if r := lc.Repos["acme/app"]; r.Provider != "github" || r.BaseBranch != "main" {
		t.Errorf("the write changed a member of the entry it was not asked about: %+v", r)
	}
	if _, _, err := execute(t, "project", "repos", "set", "acme/app", "--workflows", "docs", "--no-apply"); err != nil {
		t.Fatalf("the second selection: %v", err)
	}
	_, lc = projectReposConfig(t)
	if want := []string{"docs"}; !slices.Equal(lc.Repos["acme/app"].Workflows, want) {
		t.Errorf("repos.acme/app.workflows = %v, want the selection replaced by %v", lc.Repos["acme/app"].Workflows, want)
	}

	before := readFileString(t, path)
	out, _, err = execute(t, "project", "repos", "set", "acme/other", "--workflows", "web")
	if err == nil {
		t.Fatalf("a repository the config does not list was written:\n%s", out)
	}
	if !strings.Contains(err.Error(), "acme/other") {
		t.Errorf("the refusal does not name the repository: %v", err)
	}
	if readFileString(t, path) != before {
		t.Errorf("a refused write left the file changed:\n%s", readFileString(t, path))
	}
}

// TestProjectReposSetRunsTheStepItOwes is the composite rule this command owes
// (spec rule 1, AP9): the keys it writes are settings keys the table declares a
// step for, so the command runs that step itself instead of telling the reader
// to run a second command. `settings set` on the same document and the same key
// runs the same step (settingsChain), and the audit's own question is whether a
// user-facing message sends the reader off by hand — one that ends on "next:
// fugaro update" says yes.
//
// The step is the policy node's publish and this fixture's project cannot have
// it (the github job profile with no App ID recorded), so the run stops there:
// the exit is non-zero, the write stays, and the step is owed in this machine's
// own record — which is what makes the sentence naming `fugaro apply` true. A
// command that printed a hand-off instead would leave no record at all.
func TestProjectReposSetRunsTheStepItOwes(t *testing.T) {
	settingsWriteHomeWith(t, projectReposLocalConfig)
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })

	out, errOut, err := execute(t, "project", "repos", "set", "acme/app", "--workflows", "web,docs")
	all := out + errOut
	if err == nil {
		t.Fatalf("a write whose publish did not run reported the change live:\n%s", all)
	}
	all += err.Error()
	if strings.Contains(all, "next: fugaro update") {
		t.Errorf("the command hands the reader to a second command:\n%s", all)
	}
	if !strings.Contains(all, "saved and is not live yet") || !strings.Contains(all, "fugaro apply") {
		t.Errorf("the run does not say the change is saved and not live yet and name the command that finishes it:\n%s", all)
	}
	_, lc := projectReposConfig(t)
	if want := []string{"web", "docs"}; !slices.Equal(lc.Repos["acme/app"].Workflows, want) {
		t.Errorf("repos.acme/app.workflows = %v, want the %v the write left behind", lc.Repos["acme/app"].Workflows, want)
	}
	if got := workspaceOwedFor(t, lc.Name, lc.GCPProject); !slices.Equal(got, []string{initflow.Policy}) {
		t.Errorf("this machine owes %v after the run, want the %s step the write could not finish", got, initflow.Policy)
	}
}

// TestProjectReposSetRefusesAnUnknownProfile: an address that names neither a
// profile the config defines nor a new one the write makes whole is refused,
// and the file is left byte for byte as it was. A profile with no provider is
// one no job of it can be deployed (projectpolicy.validProfiles), which is what
// the sentence says beside the profiles the file does define.
func TestProjectReposSetRefusesAnUnknownProfile(t *testing.T) {
	settingsWriteHomeWith(t, projectReposLocalConfig)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)

	out, _, err := execute(t, "project", "repos", "set", "--job-profile", "nosuch", "--cpu", "4")
	if err == nil {
		t.Fatalf("an unknown profile was written:\n%s", out)
	}
	if !strings.Contains(err.Error(), "nosuch") || !strings.Contains(err.Error(), "standard") {
		t.Errorf("the refusal names neither the profile nor the ones the file defines: %v", err)
	}
	if !strings.Contains(err.Error(), "--provider") {
		t.Errorf("the refusal does not say how a profile is made whole: %v", err)
	}
	if readFileString(t, path) != before {
		t.Errorf("a refused write left the file changed:\n%s", readFileString(t, path))
	}
}

// projectReposBitbucketConfig is a project config whose one profile mounts the
// Bitbucket token: the shape the decoder still requires to write its own exact
// allow_repos (F16), so it is the one profile a retired --allow-repos is kept
// for.
const projectReposBitbucketConfig = `project_secrets:
  bitbucket-token: { allow_data_to: [workspace-a/repo-a] }
profiles:
  standard:
    provider: bitbucket
    cpu: 1
    memory: 2Gi
    timeout_class: 6h
    secrets:
      - bitbucket-token
    allow_repos:
      - bitbucket/workspace-a/repo-a
`

// TestProjectReposSetRefusesProfileAllowRepos is T2's red step (D4190, F6): a
// profile's allow_repos is retired, so --allow-repos is refused before anything
// is written and the file is left byte for byte as it was. A profile that
// mounts bitbucket-token is the one exception — the decoder still requires its
// own exact list (F16) — and that write still lands.
func TestProjectReposSetRefusesProfileAllowRepos(t *testing.T) {
	t.Run("a plain profile is refused", func(t *testing.T) {
		settingsWriteHomeWith(t, projectReposListConfig)
		path := os.Getenv("FUGARO_CONFIG")
		before := readFileString(t, path)

		out, _, err := execute(t, "project", "repos", "set", "--job-profile", "standard", "--allow-repos", "acme/other", "--no-apply")
		if err == nil {
			t.Fatalf("a profile's retired allow_repos was written:\n%s", out)
		}
		if !strings.Contains(err.Error(), "a profile's allow_repos is retired: admit repositories with fugaro project repos add") {
			t.Errorf("the refusal does not say the key is retired and name the command that admits a repository: %v", err)
		}
		if readFileString(t, path) != before {
			t.Errorf("a refused write left the file changed:\n%s", readFileString(t, path))
		}
	})
	t.Run("a bitbucket-token profile still writes it", func(t *testing.T) {
		settingsWriteHomeWith(t, projectReposBitbucketConfig)

		out, _, err := execute(t, "project", "repos", "set", "--job-profile", "standard",
			"--allow-repos", "bitbucket/workspace-a/repo-a,bitbucket/workspace-a/repo-b", "--no-apply")
		if err != nil {
			t.Fatalf("a Bitbucket-token profile's own exact list is what the decoder requires, and the write was refused: %v\n%s", err, out)
		}
		_, lc := projectReposConfig(t)
		pr := lc.Profiles["standard"]
		if want := []string{"bitbucket/workspace-a/repo-a", "bitbucket/workspace-a/repo-b"}; !slices.Equal(pr.AllowRepos, want) || !pr.AllowReposWritten() {
			t.Errorf("profiles.standard.allow_repos = %v (written %v), want %v written", pr.AllowRepos, pr.AllowReposWritten(), want)
		}
	})
}

// TestSettingsSetReposScalarWritesTheReposBlock is D1173's other half: a
// repos.* scalar and a repos.* list are the GENERIC writer's, so a person edits
// one with the command the read's OWNER column names rather than through the
// block's own subcommand. The write lands on the entry the file spells, in the
// local project config.
func TestSettingsSetReposScalarWritesTheReposBlock(t *testing.T) {
	settingsWriteHomeWith(t, projectReposLocalConfig)

	// --no-apply, because this test's subject is the write and not the chain
	// (composite AP5, D1565): the entry's own key is a `repos.*` one, so the
	// write owes the policy stage, and this fixture's project carries a github
	// job profile with no App ID recorded, which is a step this machine cannot
	// run. The file the write landed in is what is asserted below either way.
	out, _, err := execute(t, "settings", "set", "repos.acme/app.base_branch", "release", "--no-apply")
	if err != nil {
		t.Fatalf("settings set repos.acme/app.base_branch: %v\n%s", err, out)
	}
	out, _, err = execute(t, "settings", "set", "repos.acme/app.workflows", "--add", "docs", "--no-apply")
	if err != nil {
		t.Fatalf("settings set repos.acme/app.workflows --add: %v\n%s", err, out)
	}
	_, lc := projectReposConfig(t)
	r := lc.Repos["acme/app"]
	if r.BaseBranch != "release" {
		t.Errorf("repos.acme/app.base_branch = %q, want release", r.BaseBranch)
	}
	if want := []string{"web", "docs"}; !slices.Equal(r.Workflows, want) {
		t.Errorf("repos.acme/app.workflows = %v, want %v", r.Workflows, want)
	}
	if r.Provider != "github" {
		t.Errorf("the write changed a member of the entry it was not asked about: %+v", r)
	}
}

// projectReposListConfig is a project config whose one profile carries all
// three of the lists the profile flags write, so a flag that drops one of them
// is visible as the key's absence rather than as a write that changed nothing.
const projectReposListConfig = `profiles:
  standard:
    provider: github
    cpu: 2
    memory: 4Gi
    timeout_class: 6h
    secrets:
      - acme-db
    allow_repos:
      - acme/app
    claude_accounts:
      - team-a
claude_accounts:
  team-a:
    allow_data_to:
      - acme/app
repos:
  acme/app:
    provider: github
    base_branch: main
    workflows:
      - web
`

// TestProjectReposSetRefusesAnEmptyListFlag: a list flag given nothing is
// refused, and nothing is written. The write is whole-list, so an empty one
// leaves the key out of the file — and an absent key is not an empty list.
// Nothing else in the CLI writes a profile at all (profiles.* is in neither the
// generic allowlist nor its prefixes), so this flag is the only way the key
// could be taken away, and it must not be. A profile's allow_repos is not one
// of the lists here: the flag is retired (D4190) and refused for a profile that
// does not mount the Bitbucket token.
func TestProjectReposSetRefusesAnEmptyListFlag(t *testing.T) {
	for _, flag := range []string{"secrets", "claude-accounts"} {
		t.Run(flag, func(t *testing.T) {
			settingsWriteHomeWith(t, projectReposListConfig)
			path := os.Getenv("FUGARO_CONFIG")
			before := readFileString(t, path)

			out, _, err := execute(t, "project", "repos", "set", "--job-profile", "standard", "--"+flag, "")
			if err == nil {
				t.Fatalf("--%s with nothing in it was written:\n%s", flag, out)
			}
			if !strings.Contains(err.Error(), "--"+flag) {
				t.Errorf("the refusal does not name the flag it refuses: %v", err)
			}
			if readFileString(t, path) != before {
				t.Errorf("the refused write changed the config:\n%s", readFileString(t, path))
			}
		})
	}
}

// TestProjectReposSetRefusesAnEmptyScalar: a scalar flag given an empty value is
// refused too, and for the same reason the empty list is: the value is what the
// file then holds, not the key's absence. --provider is the one the
// new-profile guard is about — `--job-profile brandnew --provider ""` is a
// profile with no provider, which is the state the guard's sentence exists to
// keep out — and a guard that asks whether the flag was given answers yes to it.
func TestProjectReposSetRefusesAnEmptyScalar(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag string
		args []string
	}{
		{"a new profile's provider", "provider", []string{"--job-profile", "brandnew", "--provider", "", "--cpu", "4"}},
		{"an existing profile's memory", "memory", []string{"--job-profile", "standard", "--memory", ""}},
		{"an existing profile's timeout class", "timeout-class", []string{"--job-profile", "standard", "--timeout-class", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settingsWriteHomeWith(t, projectReposListConfig)
			path := os.Getenv("FUGARO_CONFIG")
			before := readFileString(t, path)

			out, _, err := execute(t, append([]string{"project", "repos", "set"}, tc.args...)...)
			if err == nil {
				t.Fatalf("an empty value was written:\n%s", out)
			}
			if !strings.Contains(err.Error(), "--"+tc.flag) {
				t.Errorf("the refusal does not name the flag it refuses: %v", err)
			}
			if readFileString(t, path) != before {
				t.Errorf("the refused write changed the config:\n%s", readFileString(t, path))
			}
		})
	}
}

// TestProjectReposSetIsRefusedInACodingAgentsSession: the SEC half. A job
// profile carries secrets and allow_repos — the lists a run's admission and its
// mounts are decided by — so the write is the owner's own and the session is
// refused it, with the file left exactly as it was.
func TestProjectReposSetIsRefusedInACodingAgentsSession(t *testing.T) {
	settingsWriteHomeWith(t, projectReposLocalConfig)
	t.Setenv(agentMarkers[0], "1")
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)

	out, _, err := execute(t, "project", "repos", "set", "--job-profile", "gpu", "--provider", "github")
	if err == nil {
		t.Fatalf("a coding agent's session wrote the project's job profiles:\n%s", out)
	}
	if !strings.Contains(err.Error()+out, "coding agent") {
		t.Errorf("the refusal does not say the session is what is refused: %v\n%s", err, out)
	}
	if readFileString(t, path) != before {
		t.Errorf("a refused write left the file changed:\n%s", readFileString(t, path))
	}
}
