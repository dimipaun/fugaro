package cli

//fugaro:labels basebranch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// release0121 is a job image whose runner reads a task's base_branch
// (baseBranchSince), the field TestBaseBranchOnAFollowUp is about.
const release0121 = "ghcr.io/dimipaun/fugaro-base:0.12.1"

// baseBranchCheckout makes the working directory a checkout of repo with the
// given fugaro.yaml, and gives origin the remote-tracking refs of main,
// develop and master. A branch of "" leaves HEAD detached: that is the
// checkout whose own branch never decides the ref (checkoutBranchOnOrigin),
// so the launch's ref is the base branch itself and the test reads the
// layers' answer rather than the checkout's.
func baseBranchCheckout(t *testing.T, repo, yaml, branch string) {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:"+repo+".git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml, "README.md": "code\n"})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "init")
	for _, b := range []string{"main", "develop", "master"} {
		testutil.Git(t, dir, "update-ref", "refs/remotes/origin/"+b, "HEAD")
	}
	switch branch {
	case "":
		testutil.Git(t, dir, "checkout", "-q", "--detach", "HEAD")
	case "main":
	default:
		testutil.Git(t, dir, "checkout", "-q", "-b", branch)
	}
	t.Chdir(dir)
}

// baseBranchYAML is a fugaro.yaml whose git: block is exactly gitBlock.
func baseBranchYAML(gitBlock string) string {
	return "version: 1\nproject: aurora\n" + gitBlock + "workflows:\n  web: { commands: { build: sh b.sh, test: sh t.sh } }\n"
}

// noBaseBranchYAML writes no git.base_branch at all: the file the project's
// own default applies to.
const noBaseBranchYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web: { commands: { build: sh b.sh, test: sh t.sh } }\n"

// publishBaseBranch writes the policy node a launcher reads the project's
// default base branch from, with the rules marker that makes the node visible
// to it (projectpolicy.Read).
//
// The node carries no budget block: it is published for its base branch, the
// installation's own config is where the budget lives here, and a block would
// have to name a mode this release has (off is not one any more, D3009 — such a
// node is refused by its own reader, AB8a).
func publishBaseBranch(t *testing.T, db *gcpfake.RTDB, branch string) {
	t.Helper()
	node := map[string]any{"version": projectpolicy.Version, "allow_repos": []string{"github/acme/other"}}
	if branch != "" {
		node["base_branch"] = branch
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), node)
}

// addOtherRepo enrolls acme/other in the fixture's local config and deploys
// its job. It is the repository the launches below use: the fixture's own
// acme/app entry sets base_branch: main, which would answer the repository
// layer for every one of them.
func addOtherRepo(t *testing.T, f *cloudFixture) {
	t.Helper()
	f.appendConfig(t, "  acme/other: { provider: github, workflows: [web] }\n")
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "web"), "2", "4Gi")
	// A launch asks the service for its run's ticket and signs nothing itself
	// (LM18), so its job image is also judged by the identity gate: the record
	// below is the oldest base whose runner knows the claim.
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "web", releaseIdentity)
}

// TestLaunchBaseBranchReadsThePublishedPolicy is layer 3's other half: a
// launcher whose own config sets no base_branch reads the project's default
// from the policy node the owner published, each case on its own installation
// (the read is memoized per command), and the installation config's own value
// wins over the published one when both are set.
func TestLaunchBaseBranchReadsThePublishedPolicy(t *testing.T) {
	cases := []struct {
		name, local, published, want, wantSource string
	}{
		{"the published node", "", "master", "master", config.BaseBranchSourceProject},
		// Both halves of layer 3 print the same source: they are one layer, the
		// installation's own value winning over the one published for it.
		{"the installation config wins", "develop", "master", "develop", config.BaseBranchSourceProject},
		{"a node without the key", "", "", "main", config.SourceDefault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			db := gcpfake.NewRTDB(t)
			addOtherRepo(t, f)
			f.appendConfig(t, "budget: { mode: off, per_run_usd: 5, rtdb_url: "+db.URL+", token_signer: "+testSigner+" }\n")
			if tc.local != "" {
				f.appendConfig(t, "base_branch: "+tc.local+"\n")
			}
			publishBaseBranch(t, db, tc.published)
			baseBranchCheckout(t, "acme/other", noBaseBranchYAML, "main")
			b, source := launchBaseBranch(t.Context(), fileEnv(t, f), "acme/other")
			if b != tc.want || source != tc.wantSource {
				t.Fatalf("base/source = %q/%q, want %q/%q", b, source, tc.want, tc.wantSource)
			}
		})
	}
	t.Run("a read that fails leaves the layers above", func(t *testing.T) {
		f := newCloudFixture(t)
		addOtherRepo(t, f)
		// A database nothing answers on: the project's default is unreadable,
		// and the launch still has a base branch — the two layers above it, and
		// the default — because a policy read is never worth refusing a launch
		// over (the launch's own policy gate reports the read when it matters).
		f.appendConfig(t, "budget: { mode: off, per_run_usd: 5, rtdb_url: http://127.0.0.1:1/, token_signer: "+testSigner+" }\n")
		baseBranchCheckout(t, "acme/other", noBaseBranchYAML, "main")
		b, source := launchBaseBranch(t.Context(), fileEnv(t, f), "acme/other")
		if b != "main" || source != config.SourceDefault {
			t.Fatalf("base/source = %q/%q, want main/default", b, source)
		}
	})
	t.Run("the two layers above skip the read", func(t *testing.T) {
		f := newCloudFixture(t)
		addOtherRepo(t, f)
		f.appendConfig(t, "budget: { mode: off, per_run_usd: 5, rtdb_url: http://127.0.0.1:1/, token_signer: "+testSigner+" }\n")
		baseBranchCheckout(t, "acme/other", baseBranchYAML("git: { provider: github, base_branch: develop }\n"), "main")
		b, source := launchBaseBranch(t.Context(), fileEnv(t, f), "acme/other")
		if b != "develop" || source != config.BaseBranchSourceFile {
			t.Fatalf("base/source = %q/%q, want develop/"+config.BaseBranchSourceFile, b, source)
		}
	})
}

// TestBaseBranchPrecedenceInTheLauncher pins the order every layer wins in
// (config.EffectiveBaseBranch): the checkout's committed fugaro.yaml when it
// sets git.base_branch, else the local config's repos.<r>.base_branch, else
// the project's base_branch, else main.
//
// The first case is the ruling's reversal: before it, the launcher put the
// local config's repos.<r>.base_branch above the checkout's file, so an
// installation's entry overrode the branch a repository's own reviewed file
// names.

// TestBaseBranchSkew pins the one gate that omits a field rather than
// refusing a launch (baseBranchSkew), on the fixtures the other *Since gates
// use: a checkout: clone job is judged on the base image its workflow runs
// (checkCloneImageSince's judge), and a derived one on the base its build
// record was built from (checkImageSince's). A job image neither judge can
// show keeps the field: dropping a project's base branch on one is a silent
// change of the branch the run targets.

// TestBaseBranchSkewForAnotherRepository is the same unknown mode end to end:
// the launch is for acme/other from this checkout of acme/app, so the launcher
// reads no workflow of the repository it is launching and cannot tell whether
// its job is a checkout: clone one. The installation's base image predates
// baseBranchSince while acme/other's build record — the judge a derived
// workflow would use — is current, so the field is dropped on the base image's
// word alone; the earlier gate kept it and the run died at bootstrap.

// TestBaseBranchSinceIsTheReleaseTheChecklistNames holds baseBranchSince to the
// reader that states its number: docs/release.md's Before-you-tag bullet, which
// is where a release verifies the constant against the tag actually cut.

// TestValidateNamesTheLayerAnInvalidBaseBranchIsIn: fugaro validate judges
// every base branch where it is written and names the layer it was written in
// — the file's own git.base_branch by its path, and an installation's
// base_branch (or its repos.<r>.base_branch) as the project config it could
// not read — so an operator is told which of the four layers to fix.
func TestValidateNamesTheLayerAnInvalidBaseBranchIsIn(t *testing.T) {
	t.Run("the file's own key", func(t *testing.T) {
		out, _, err := execute(t, "validate", writeConfig(t, baseBranchYAML("git: { provider: github, base_branch: \"-bad\" }\n")))
		if err == nil || !strings.Contains(out, "git.base_branch") {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})
	t.Run("the project config's", func(t *testing.T) {
		dir := t.TempDir()
		isolateProjects(t, dir)
		path := writeProject(t, "aurora", "aurora-gcp")
		appendProjectConfig(t, path, "base_branch: \"-bad\"\n")
		enrollRepo(t, "aurora", "acme/app")
		t.Chdir(checkoutsAt(t, filepath.Join(dir, "src", "app"),
			"version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n",
			"https://github.com/acme/app.git"))
		out, errOut, err := execute(t, "validate")
		if err == nil {
			t.Fatalf("an installation whose base_branch is no branch name was accepted:\n%s%s", out, errOut)
		}
		if !strings.Contains(out, "base_branch") || !strings.Contains(out, "project config") {
			t.Fatalf("the layer is not named:\nstdout:\n%s\nstderr:\n%s", out, errOut)
		}
	})
}

// appendProjectConfig adds top-level YAML to a written project config.
func appendProjectConfig(t *testing.T, path, yaml string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, yaml...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestBaseBranchOnAFollowUp: a --pr follow-up carries the base of the run it
// continues, which is the branch its configuration is read from — the
// runner's readBaseConfig refuses a file whose base is not the run's ref, and
// the file this follow-up reads sets nothing.
