package cli

//fugaro:labels update

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/spf13/cobra"
)

// G14: update copies the git values a Secret Manager container holds into the
// credentials service's bundle (update_git_copies.go, D3904, R9).

const gitCopyRepo = "acme/other"

type gitCopyRig struct {
	f      *projectFixture
	sm     *gcpfake.Secrets
	eng    *initEngine
	stage  *gitCopyPolicyStage
	cmd    *cobra.Command
	out    *syncBuf
	bundle string
}

func gitCopySlug(t *testing.T) string {
	t.Helper()
	slug, err := task.Slug("bitbucket", gitCopyRepo)
	if err != nil {
		t.Fatal(err)
	}
	return slug
}

func newGitCopyRig(t *testing.T, doc []byte, extra string) *gitCopyRig {
	t.Helper()
	f, sm, _ := copyFixtureWithBlocks(t, projectProvidersYAML, extra)
	bundle := bundleFixtureFor(t, sm, initProjectName, doc)
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetOut(out)
	cmd.SetErr(&syncBuf{})
	run := newInitRun(cmd, &initOptions{door: updateDoor.name})
	run.setProject(lc)
	eng := &initEngine{r: run, lc: lc, path: f.path}
	return &gitCopyRig{f: f, sm: sm, eng: eng, stage: newGitCopyPolicyStage(eng, newPolicyMigrateStage(eng)), cmd: cmd, out: out, bundle: bundle}
}

func (h *gitCopyRig) repoContainer(t *testing.T) string {
	return gcp.SecretID(gitCopySlug(t), config.BitbucketSecret)
}

func (h *gitCopyRig) copyNow(t *testing.T) string {
	t.Helper()
	detail, err := h.stage.copyGitValues(context.Background())
	if err != nil {
		t.Fatalf("the git copy failed: %v", err)
	}
	return detail
}

func (h *gitCopyRig) adds() int {
	return (&copyRig{sm: h.sm, bundle: h.bundle}).adds()
}

func gitCopyName(t *testing.T) string {
	t.Helper()
	return gitCopyNames(map[string]string{gitCopyRepo: gitCopySlug(t)}, nil)[gitCopyRepo]
}

func TestUpdateCopiesGitValuesIntoBundle(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	project, own := credsValue(t, "project"), credsValue(t, "own")
	h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), nil, []byte(project))
	h.sm.Seed(h.repoContainer(t), nil, []byte(own))
	h.sm.AllowAccess()

	detail := h.copyNow(t)
	if !strings.Contains(detail, "2 git value") {
		t.Errorf("detail = %q, want two values copied", detail)
	}
	raw := string(h.sm.Latest(h.bundle))
	for _, want := range []string{config.BitbucketSecret + ": " + project, config.BitbucketTokenPrefix + gitCopyName(t) + ": " + own} {
		if !strings.Contains(raw, want) {
			t.Errorf("the bundle lacks %q after the copy", strings.Split(want, ":")[0])
		}
	}
	assertNoValue(t, h.out.String(), project, own)
}

func TestUpdateBundleWins(t *testing.T) {
	held := credsValue(t, "held")
	doc := string(copyBundleSeed(t)) + config.BitbucketSecret + ": " + held + "\n"
	h := newGitCopyRig(t, []byte(doc), "")
	other := credsValue(t, "other")
	h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), nil, []byte(other))
	h.sm.AllowAccess()

	h.copyNow(t)
	if n := h.adds(); n != 0 {
		t.Errorf("the copy replaced a value the bundle already held (%d writes)", n)
	}
	out := h.out.String()
	if strings.Count(out, "wins over the copy") != 1 {
		t.Errorf("want one bundle-wins line, got %q", out)
	}
	assertNoValue(t, out, held, other)
}

func TestUpdateCopyWritesTokenRecord(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()
	h.copyNow(t)

	if len(h.eng.lc.BitbucketTokens) != 1 {
		t.Fatalf("records = %+v, want one", h.eng.lc.BitbucketTokens)
	}
	rec := h.eng.lc.BitbucketTokens[0]
	if rec.Name != gitCopyName(t) || rec.Type != config.BitbucketTokenTypeRepo || len(rec.Coverage) != 1 || rec.Coverage[0] != gitCopyRepo {
		t.Errorf("record = %+v, want a repo token named %s covering %s", rec, gitCopyName(t), gitCopyRepo)
	}
	onDisk, err := localcfg.Load(h.f.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(onDisk.BitbucketTokens) != 1 || onDisk.BitbucketTokens[0].Name != rec.Name {
		t.Errorf("the record is not in the config file: %+v", onDisk.BitbucketTokens)
	}
}

func TestUpdateCopyFoldsSlugName(t *testing.T) {
	for slug, want := range map[string]string{
		"Acme_Web.App": "acme-web-app",
		"9lives":       "r-9lives",
		"--x--y--":     "x-y",
		"___":          "r",
	} {
		got := gitCopyNames(map[string]string{"a/b": slug}, nil)["a/b"]
		if got != want {
			t.Errorf("fold of %q = %q, want %q", slug, got, want)
		}
		if !config.ClaudeAccountNameRE.MatchString(got) {
			t.Errorf("%q is not a legal name", got)
		}
	}
}

func TestUpdateCopyNamesNeverCollide(t *testing.T) {
	slugs := map[string]string{"a/one": "My_App", "a/two": "my-app", "a/three": "my.app", "a/four": "other"}
	names := gitCopyNames(slugs, map[string]bool{"other": true})
	seen := map[string]string{}
	for repo, n := range names {
		if prev, dup := seen[n]; dup {
			t.Errorf("%s and %s share the name %s", repo, prev, n)
		}
		seen[n] = repo
		if !config.ClaudeAccountNameRE.MatchString(n) {
			t.Errorf("%q is not a legal name", n)
		}
	}
	if names["a/four"] == "other" {
		t.Errorf("a name an existing record holds was reused")
	}
	again := gitCopyNames(slugs, map[string]bool{"other": true})
	for repo, n := range names {
		if again[repo] != n {
			t.Errorf("%s is named %s then %s: the names are not stable", repo, n, again[repo])
		}
	}
}

func TestUpdateCopyLongSlugFits(t *testing.T) {
	for _, slug := range []string{
		strings.Repeat("a", 60),
		strings.Repeat("a", 23) + "-" + strings.Repeat("b", 30),
		strings.Repeat("a", 24) + "-" + strings.Repeat("b", 30),
	} {
		n := gitCopyNames(map[string]string{"a/b": slug}, nil)["a/b"]
		if len(n) > config.MaxClaudeAccountNameLen || !config.ClaudeAccountNameRE.MatchString(n) {
			t.Errorf("name %q of a %d-character slug does not fit", n, len(slug))
		}
	}
}

func TestUpdateCopyIsIdempotent(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	// A GitHub repository with no App key draws the one-line notice on every run.
	delete(h.eng.lc.Repos, "acme/app")
	h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), nil, []byte(credsValue(t, "project")))
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()

	h.copyNow(t)
	first := h.adds()
	said := h.out.String()
	if detail := h.copyNow(t); detail != "" {
		t.Errorf("the second copy did something: %q", detail)
	}
	if h.adds() != first || len(h.eng.lc.BitbucketTokens) != 1 {
		t.Errorf("the second copy wrote: adds %d then %d, records %d", first, h.adds(), len(h.eng.lc.BitbucketTokens))
	}
	if h.out.String() != said {
		t.Errorf("the second copy said %q, want nothing", strings.TrimPrefix(h.out.String(), said))
	}
}

func TestUpdateCopyBeforePublish(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()

	_, err := h.stage.Apply(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	node := publishedPolicy(t, h.f)
	if node.BitbucketTokens == nil || len(node.BitbucketTokens.Entries) != 1 || node.BitbucketTokens.Entries[0].Name != config.BitbucketTokenKey(gitCopyName(t)) {
		t.Errorf("the node this one update published carries %+v, want the copied token's record", node.BitbucketTokens)
	}
}

func TestUpdateCopySkipsAgentSession(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()
	noTerminal(t)
	t.Setenv(agentMarkers[0], "1")

	_, err := gitCopyRead(context.Background(), h.eng)
	skip, ok := copySkipOf(err)
	if !ok || !strings.Contains(skip.reason, "coding agent") || !skip.undone {
		t.Fatalf("got %v, want a skip naming the agent session", err)
	}
	if got := h.sm.Accessed(); len(got) != 0 {
		t.Errorf("a session read %v", got)
	}
}

func TestUpdateCopySkipsNonOwner(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()
	h.sm.SetHeldPermissions(h.bundle)

	_, err := gitCopyRead(context.Background(), h.eng)
	skip, ok := copySkipOf(err)
	if !ok || !strings.Contains(skip.reason, "project owner") || !skip.undone {
		t.Fatalf("got %v, want a skip naming the owner", err)
	}
	if got := h.sm.Accessed(); len(got) != 0 {
		t.Errorf("a non-owner read %v", got)
	}
}

func TestUpdateCopyDifferentBundleValueGetsNoRecord(t *testing.T) {
	key := config.BitbucketTokenKey(gitCopyName(t))
	held := credsValue(t, "held")
	doc := string(copyBundleSeed(t)) + key + ": " + held + "\n"
	h := newGitCopyRig(t, []byte(doc), "")
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()

	h.copyNow(t)
	if len(h.eng.lc.BitbucketTokens) != 0 || h.adds() != 0 {
		t.Errorf("a different value in the bundle got a record (%d) or a write (%d)", len(h.eng.lc.BitbucketTokens), h.adds())
	}
	if !strings.Contains(h.out.String(), "wins over the copy") {
		t.Errorf("no bundle-wins line: %q", h.out.String())
	}
}

// An installation at the previous release holds only the containers: one
// update converges it, a second changes nothing.
func TestUpdateCopyPreviousVersionConverges(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), nil, []byte(credsValue(t, "project")))
	h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
	h.sm.AllowAccess()

	if _, err := h.stage.Apply(context.Background(), initflow.Env{Yes: true}); err != nil {
		t.Fatal(err)
	}
	adds, node := h.adds(), publishedPolicy(t, h.f)
	if adds != 1 || node.BitbucketTokens == nil || len(node.BitbucketTokens.Entries) != 1 {
		t.Fatalf("first update: %d bundle writes, tokens %+v", adds, node.BitbucketTokens)
	}
	// A second update is a new process: the config is read from the file again.
	lc, err := localcfg.Load(h.f.path)
	if err != nil {
		t.Fatal(err)
	}
	h.eng = &initEngine{r: h.eng.r, lc: lc, path: h.f.path}
	h.stage = newGitCopyPolicyStage(h.eng, newPolicyMigrateStage(h.eng))
	oc, err := h.stage.Apply(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if h.adds() != adds || strings.Contains(oc.Detail, "copied") || len(h.eng.lc.BitbucketTokens) != 1 {
		t.Errorf("second update changed something: writes %d, %q", h.adds(), oc.Detail)
	}
}

func gitCopyAppRepos(t *testing.T, h *gitCopyRig, repos map[string]localcfg.Repo) map[string]string {
	t.Helper()
	h.eng.lc.Repos = repos
	ids := map[string]string{}
	for repo := range repos {
		slug, err := task.Slug("github", repo)
		if err != nil {
			t.Fatal(err)
		}
		ids[repo] = gcp.SecretID(slug, config.GitHubAppKeySecret)
	}
	return ids
}

func TestGitCopyGitHubAppKeyFromRepoContainers(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	ids := gitCopyAppRepos(t, h, map[string]localcfg.Repo{"acme/a": {Provider: "github"}, "acme/b": {Provider: "github"}})
	key := appKeyPEM(t)
	h.sm.Seed(ids["acme/a"], nil, []byte(key))
	h.sm.Seed(ids["acme/b"], nil, []byte(key))
	h.sm.AllowAccess()

	h.copyNow(t)
	if got := string(h.sm.Latest(h.bundle)); !strings.Contains(got, config.GitHubAppKeySecret+":") {
		t.Error("the bundle holds no App key after the copy")
	}
	if out := h.out.String(); strings.Contains(out, "different one") {
		t.Errorf("equal keys drew the differs line: %q", out)
	}
	assertNoValue(t, h.out.String(), key)
}

func TestGitCopyGitHubAppKeyDiffersNamesTheCopied(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	ids := gitCopyAppRepos(t, h, map[string]localcfg.Repo{
		"acme/a": {Provider: "github", GitHubAppID: "1"},
		"acme/b": {Provider: "github", GitHubAppID: "2"},
		"acme/c": {Provider: "github", GitHubAppID: "1"},
	})
	first, second := appKeyPEM(t), appKeyPEM(t)
	h.sm.Seed(ids["acme/a"], nil, []byte(first))
	h.sm.Seed(ids["acme/b"], nil, []byte(second))
	h.sm.AllowAccess()

	h.copyNow(t)
	out := h.out.String()
	if !strings.Contains(out, "acme/a") || !strings.Contains(out, "differs on acme/b") || strings.Contains(out, "acme/c") {
		t.Errorf("line = %q, want acme/a copied and only acme/b unable to mint", out)
	}
	if !strings.Contains(string(h.sm.Latest(h.bundle)), strings.Split(first, "\n")[1]) {
		t.Error("the bundle does not hold the first repository's key")
	}
	assertNoValue(t, out, first, second)
}

func TestGitCopyGitHubAppKeyBundleWins(t *testing.T) {
	held := appKeyPEM(t)
	doc := string(copyBundleSeed(t)) + config.GitHubAppKeySecret + ": |\n  " + strings.ReplaceAll(strings.TrimSpace(held), "\n", "\n  ") + "\n"
	h := newGitCopyRig(t, []byte(doc), "")
	ids := gitCopyAppRepos(t, h, map[string]localcfg.Repo{"acme/a": {Provider: "github"}})
	h.sm.Seed(ids["acme/a"], nil, []byte(appKeyPEM(t)))
	h.sm.AllowAccess()

	h.copyNow(t)
	if n := h.adds(); n != 0 {
		t.Errorf("the copy replaced a key the bundle held (%d writes)", n)
	}
}

func TestGitCopyGitHubAppKeyProjectWideWins(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	ids := gitCopyAppRepos(t, h, map[string]localcfg.Repo{"acme/a": {Provider: "github"}})
	project, own := appKeyPEM(t), appKeyPEM(t)
	h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.GitHubAppKeySecret), nil, []byte(project))
	h.sm.Seed(ids["acme/a"], nil, []byte(own))
	h.sm.AllowAccess()

	h.copyNow(t)
	got := string(h.sm.Latest(h.bundle))
	if !strings.Contains(got, strings.Split(project, "\n")[1]) || strings.Contains(got, strings.Split(own, "\n")[1]) {
		t.Error("the project-wide key did not win")
	}
}

func TestGitCopyGitHubAppKeyEmptyProvider(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	ids := gitCopyAppRepos(t, h, map[string]localcfg.Repo{"acme/a": {GitHubAppID: "7"}})
	h.sm.Seed(ids["acme/a"], nil, []byte(appKeyPEM(t)))
	h.sm.AllowAccess()

	h.copyNow(t)
	if !strings.Contains(string(h.sm.Latest(h.bundle)), config.GitHubAppKeySecret+":") {
		t.Error("a repository with no provider and an App ID was not treated as GitHub")
	}
}

func TestGitCopyNoAppKeyAnywhere(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	gitCopyAppRepos(t, h, map[string]localcfg.Repo{"acme/a": {Provider: "github"}})
	h.sm.AllowAccess()

	h.copyNow(t)
	if out := h.out.String(); !strings.Contains(out, "creds set "+config.GitHubAppKeySecret) {
		t.Errorf("out = %q, want the line naming creds set", out)
	}
}

func TestGitCopyAgentSessionNamesOwner(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	noTerminal(t)
	t.Setenv(agentMarkers[0], "1")
	_, err := gitCopyRead(context.Background(), h.eng)
	skip, ok := copySkipOf(err)
	if !ok || !strings.Contains(skip.reason, "run fugaro update yourself") {
		t.Fatalf("got %v, want a skip naming the owner's own update", err)
	}
}

func TestGitCopyNoAppKeyShownByCheck(t *testing.T) {
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	h.eng.lc.Repos = map[string]localcfg.Repo{"acme/a": {Provider: "github"}}
	h.sm.AllowAccess()
	got, err := h.stage.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.State != initflow.Done || !strings.Contains(got.Detail, "creds set "+config.GitHubAppKeySecret) {
		t.Errorf("Check = %v %q, want Done carrying the creds set line", got.State, got.Detail)
	}
}
