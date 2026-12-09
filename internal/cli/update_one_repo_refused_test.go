package cli

// update_one_repo_refused_test.go is UR3 of docs/release-safety-audit, the
// end-to-end test of the per-repository hold (D3644): `fugaro update` over a
// project of three repositories, one of which the run's own read refuses —
// the executions listing of one of its jobs answers 403 (internal/gcpfake) —
// holds that repository, names it, exits non-zero, and takes the other two
// through every stage behind the repository stage in the same run, the
// checkout stage's rebuild of their job images included. Before D3644 one
// repository's refusal was the run's, and the whole project kept the job
// images of the release behind it.
//
// The fixture is update_anywhere_test.go's anywhereRig — the real enrolled-list
// reader, each repository read at its default branch through the credentials
// service's read mint — with the third repository this test adds: the project
// lists three, the run is started from acme/app's checkout, and acme/third is
// the third one no directory here is in.
//
// The refusal is acme/app's own, and it arrives inside the repository stage's
// checkout arm — the arm a run started from a checkout takes, so the walk of
// the project's enrolled roots is not what carries this one: acme/app is the
// repository the published profile admits, so its own root retires the job it
// used to deploy, and whether an execution is running on that job is the read
// the 403 refuses. Before D3644 that error was the run's, so the stage stopped
// and the whole project kept the job images of the release behind it: the
// checklist below is the state D3644 promises instead.
//
// Mutation (verified, run and restored): return the checkout arm's error where
// it holds the repository instead (the code before D3644) — the run stops at
// Onboarding the repositories, "14 steps not run", and neither acme/sandbox's
// nor acme/third's job image reaches Cloud Build.

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	// thirdRepo is the fixture's third repository, and thirdRepoYAML its default
	// branch: the sibling's own file, so one forge serves all three.
	thirdRepo     = "acme/third"
	thirdRepoYAML = anywhereSandboxYAML
	// thirdRepoEntry is its local config entry, in the shape the fixture's
	// repositories carry: the one forge, its own branch, and the workflow its
	// default branch names.
	thirdRepoEntry = "  acme/third: { provider: github, base_branch: main, workflows: [web], github_app_id: \"12345\" }\n"
)

// refusedRepoNode is this test's policy node: a project whose one shared
// profile admits acme/app alone, which is what makes acme/app the repository
// the shared job serves and the other two the ones whose job images the checkout
// stage rebuilds. The image map is the entry the node publishes per repository,
// distinct per repository so that the publish's reach — and its stop at the
// held one — is readable in what the node carries afterwards.
func refusedRepoNode(t *testing.T) map[string]any {
	t.Helper()
	node := currentNode()
	node["profiles"] = map[string]any{
		projectpolicy.DefaultProfileName: map[string]any{
			"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
			"allow_repos": []string{"github/" + anywhereApp},
		},
	}
	node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{
		"github/" + anywhereApp:     nodeEntryApp,
		"github/" + anywhereSandbox: nodeEntrySibling,
		"github/" + thirdRepo:       nodeEntrySibling,
	})
	return node
}

// The entries the node publishes and the config the run publishes from: the
// held repository keeps the node's own, and the map's reach over the others is
// what says the publish ran.
const (
	nodeEntryApp       = "app-entry"
	nodeEntrySibling   = "sibling-entry"
	configEntryAllReps = "base"
)

// fixtureImageMap is the image map this fixture's local config states: every
// repository of the project moves to this release's entry, so the publish's
// reach over the others — and its stop at the one the run holds — is readable
// in what the node carries afterwards.
func fixtureImageMap() string {
	return "repo_images:\n" +
		"  github/" + anywhereApp + ": " + configEntryAllReps + "\n" +
		"  github/" + anywhereSandbox + ": " + configEntryAllReps + "\n" +
		"  github/" + thirdRepo + ": " + configEntryAllReps + "\n"
}

// addThirdRepo is the fixture's third repository, added to a rig built for two:
// its default branch on the forge, its local config entry in the rig's own file
// and in the project file the run reads, and the containers its jobs mount. It
// returns acme/app's slug, which is the name of the job the refusal below is
// about.
func addThirdRepo(t *testing.T, r *anywhereRig) string {
	t.Helper()
	r.forge.mu.Lock()
	r.forge.files[thirdRepo] = map[string]string{repofiles.YAML: thirdRepoYAML}
	r.forge.mu.Unlock()
	r.appendConfig(t, thirdRepoEntry+fixtureImageMap())
	// The project file is the copy the run reads (the installation's own), so
	// the entry has to be in both: the rig's own is what a run that rewrites the
	// file takes its copy from.
	path := anywhereConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), anywhereSandboxGitHubEntry, anywhereSandboxGitHubEntry+"\n"+strings.TrimRight(thirdRepoEntry, "\n"), 1)
	if !strings.Contains(text, thirdRepoEntry[:len(thirdRepoEntry)-1]) {
		t.Fatalf("the fixture's config does not carry %q:\n%s", anywhereSandboxGitHubEntry, text)
	}
	text = strings.TrimRight(text, "\n") + "\n" + fixtureImageMap()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	// The secrets an installation that has run once already holds, for the
	// repository this test adds: the secrets stage reads every repository the
	// project lists, and one with none stored leaves the run needing its owner.
	for _, logical := range []string{"github-app-key", "claude-oauth-token"} {
		seedNamedRepoSecret(t, r.initRig, gitprov.KindGitHub, thirdRepo, logical)
	}
	slug, err := task.Slug("github", anywhereApp)
	if err != nil {
		t.Fatal(err)
	}
	return slug
}

// publishedNodeOf is the policy node this run published, decoded: what the
// publishing stages left for every repository of the project.
func publishedNodeOf(t *testing.T, r *anywhereRig) *projectpolicy.Policy {
	t.Helper()
	v := r.db.Value(projectpolicy.PathShared())
	if v == nil {
		t.Fatalf("no policy node at %s: the converge published none", projectpolicy.PathShared())
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := projectpolicy.Decode(b)
	if err != nil || !found {
		t.Fatalf("the published node does not decode (found=%v): %v", found, err)
	}
	return p
}

func TestUpdateConvergesTheOthersPastOneRefusedRepository(t *testing.T) {
	r := newAnywhereRig(t, refusedRepoNode(t))
	currentRelease(t)
	skillWarned.Store(false)
	t.Cleanup(func() { skillWarned.Store(false) })
	slug := addThirdRepo(t, r)
	// The tree the release behind wrote into acme/app's own workdir: ground-rules
	// UO6 deleted gcp/roots/repo and gcp/modules/repo from the binary, so the
	// retirement of the root the state bucket still holds opens the copy that
	// release left there (infra.ReuseWorkdir) — and the copy is what this test
	// seeds, so it retires on the path it has always used. The 403 below is what
	// this test is about, and it is the read of that root's job's executions.
	seedRepoRootWorkdir(t, slug, repoRootTreeFiles())
	// The world the checkout's own engine run reads: the project's shared job carries
	// every repository, so acme/app — the repository the published profile admits (M7,
	// D2312) — no longer deploys its workflows from its own root; that root is
	// still in the installation's state bucket naming the job it deploys, so the
	// plan retires it and retiring it reads whether an execution is running on
	// that job, which is the one read the 403 below refuses. The other two keep
	// their own jobs and images, which is what leaves their rebuild to the
	// checkout stage.
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	doc := repoRootStateDoc(t, slug)
	writeRepoStateObject(t, r.initRig, slug, doc)
	r.run.SetJob(enrolledJobName(slug), map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "app",
	}, "us-east5-docker.pkg.dev/proj-1234/fugaro/"+slug+"-app:1")
	r.run.SetJob(enrolledCheckJobName(slug), map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelRole: "check",
	}, "us-east5-docker.pkg.dev/proj-1234/fugaro/"+slug+"-check:1")
	// The two state reads of the retirement's own flow, and the plan it applies:
	// the repository's root is retired in this run, and the read of its job's
	// executions is the one that does not answer.
	r.script["show -json@repo"] = []map[string]any{{"stdout": doc}, {"stdout": emptyStateDoc}}
	r.script["show@repo"] = map[string]any{"stdout": sharedDestroyPlan(t)}
	r.script["plan"] = map[string]any{"exit": 2}
	r.save(t)

	// The refusal: the run asks whether an execution is running on one of
	// acme/app's own jobs and the listing answers 403. No repository's file is
	// wrong and no confirmation is missing: the read did not answer, and that is
	// the one repository's to clear.
	r.run.RefusePath("/jobs/"+enrolledJobName(slug)+"/executions", http.StatusForbidden,
		"PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "no permission")

	fakeTerminal(t)
	isolateGateCredentials(t)
	out, _, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("the run reported success while one of the project's repositories could not be read:\n%s", out)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("the run is exit %d, want %d: the refused repository is the owner's to clear, and never a failure of the whole update\n%s",
			got, ExitUserError, out)
	}
	account := reportLines(out + newestLog(t, "update"))

	// The refusal is one repository's, in the report's own left-for-you words,
	// and the line under it names the repository and the read that did not
	// answer.
	if l := stepLineOf(account, initflow.Repository); !strings.HasPrefix(l, markLeft) {
		t.Fatalf("the repository stage's line is %q, want a step left for the owner: one repository is held and the run goes on\n%s", l, out)
	}
	held := "held for you (repository): " + anywhereApp + ": "
	if !strings.Contains(out, held) || !strings.Contains(out, "403") {
		t.Fatalf("the run does not hold %s for the read that answered 403:\n  want %q\n%s", anywhereApp, held, out)
	}

	// Every stage behind the repository stage ran, for the other repositories:
	// a held repository stops nothing behind its own stage (D3644).
	if l := stepLineOf(account, initflow.Checkout); l == "" {
		t.Errorf("the checkout stage has no line of its own: one held repository stops nothing behind it\n%s", out)
	}
	if got := out + newestLog(t, "update"); waitsFor(got, initflow.Repository) {
		t.Errorf("the run says the stages behind the repository stage wait for it: a held repository waits for nobody\n%s", out)
	}

	// The held repository is left exactly as it was: the checkout stage's own
	// line for it says its job images are not refreshed here, and none of its
	// workflows reaches Cloud Build.
	if got := strings.Join(account, "\n"); !strings.Contains(got, anywhereApp+": needs you: held for you in this run, so its job images are not refreshed here") {
		t.Errorf("the checkout stage does not leave %s's job images alone:\n%s", anywhereApp, out)
	}
	built := map[string]int{}
	for _, s := range r.builder.specs {
		built[s.Workflow]++
		if s.Workflow == "app" || s.Workflow == "api" {
			t.Errorf("a job image of the held repository reached Cloud Build: %+v\n%s", s, out)
		}
	}
	// ...and the other two are rebuilt, in this very run: both of their web
	// images, each of which no directory here is even in.
	if built["web"] != 2 {
		t.Errorf("%d of the project's job image(s) reached Cloud Build, want 2: %s's and %s's web images are what one refused repository may not leave on the base of the release behind\n%+v\n%s",
			built["web"], anywhereSandbox, thirdRepo, r.builder.specs, out)
	}
	for _, repo := range []string{anywhereSandbox, thirdRepo} {
		if got := strings.Join(account, "\n"); !strings.Contains(got, repo+": done: ") {
			t.Errorf("the checkout stage leaves %s unconverged:\n%s", repo, out)
		}
	}

	// The held repository keeps the entry the node already carried, and the
	// publish reaches the other two: a release that moves the image map does not
	// reach a repository the run could not finish (D3644 as amended, O4).
	p := publishedNodeOf(t, r)
	if got := p.RepoImages["github/"+anywhereApp]; got != nodeEntryApp {
		t.Errorf("the held repository's published entry is %q, want the entry the node carried (%q): the config's %q was published over it\n%+v",
			got, nodeEntryApp, configEntryAllReps, p.RepoImages)
	}
	for _, repo := range []string{anywhereSandbox, thirdRepo} {
		if got := p.RepoImages["github/"+repo]; got != configEntryAllReps {
			t.Errorf("%s's published entry is %q, want the config's %q: the publish did not reach it\n%+v",
				repo, got, configEntryAllReps, p.RepoImages)
		}
	}

	// And nothing this run did sends the owner to a second command: the fix a
	// held repository carries names the one door, never a command beside it,
	// which is what the HARD RULE forbids.
	if i := strings.Index(out, "fugaro upgrade"); i >= 0 {
		t.Errorf("the run sends the owner to a second command:\n%s", out[i:])
	}
}
