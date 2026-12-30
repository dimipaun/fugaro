package cli

//fugaro:labels initsecrets

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// U3a's tests: the secrets stage over the update door's every repository (R18,
// R21). What reads the repositories is C1's reader, which a test stands in for
// here -- it is git and, after I1, the code host's API (update_repos_test.go).

// repoViewOf is one read repository as the reader answers it: a default branch
// and the fugaro.yaml parsed from it, which is the whole of the read shape.
func repoViewOf(t *testing.T, repo, provider, yaml string) repoView {
	t.Helper()
	cfg, problems := config.Parse([]byte(yaml))
	if len(problems) > 0 {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems[0])
	}
	return repoView{Repo: repo, Provider: provider, Branch: "main", Head: "0000000", YAML: []byte(yaml), Cfg: cfg}
}

// listRig is the update door's stage over a stubbed list: the checkout rig
// (with its memStore and its terminal stubs), the door set to update, and the
// reader answered with views.
func listRig(t *testing.T, views ...repoView) *secretsRig {
	t.Helper()
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""), func(o *initOptions) { o.door = updateDoor.name })
	// The project's own repositories: the local config lists them, which is
	// what a view of the reader's list is (the hostile-checkout gate has its
	// own tests, and the admit case is its own test below).
	for _, v := range views {
		provider := v.Provider
		if provider == "" {
			provider = "github"
		}
		r.e.lc.Repos[v.Repo] = localcfg.Repo{Provider: provider}
	}
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		return views, nil
	})
	return r
}

// leftCommandsOf is every command the run left for the user, in order.
func leftCommandsOf(res *initflow.Result) []string {
	var out []string
	for _, l := range res.Left {
		out = append(out, l.Commands...)
	}
	return out
}

// TestSecretsStageReportsEveryRepositoryLine: a repository with every name its
// jobs mount stored is done, and it still gets its own line -- the run's
// record, the --json document and the event hold one line per repository,
// whatever that line says (R12, C1). It is the stage's own to make: no line
// for a done repository is a repository missing from the run's report.
func TestSecretsStageReportsEveryRepositoryLine(t *testing.T) {
	declared := checkoutYAML("github", "oauth", "aurora", ", secrets: [{ name: app-key, env: APP_KEY }]")
	r := listRig(t,
		repoViewOf(t, "acme/app", "github", declared),
		repoViewOf(t, "acme/lib", "github", declared),
	)
	// acme/app has the whole of what its jobs mount; acme/lib has none of it.
	for _, name := range []string{"github-app-key", "claude-oauth-token", "app-key"} {
		r.store.seed(mustSlug("github", "acme/app"), name, "stored")
	}
	res, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := stateOf(res, initflow.Secrets); got != initflow.NeedsYou {
		t.Fatalf("state = %q, want needs-you: acme/lib has nothing stored (out %q)", got, r.out.String())
	}
	if len(r.stage.list) != 2 {
		t.Fatalf("the stage holds %d targets, want the list's two", len(r.stage.list))
	}
	if got := r.stage.list[0].state; got != initflow.RepoDone {
		t.Fatalf("acme/app is %q, want done: every name its jobs mount is stored (detail %q)", got, r.stage.list[0].detail)
	}
	var lines []initflow.RepoLine
	for _, l := range r.e.reposState.stages {
		lines = append(lines, l.lines...)
	}
	want := map[string]initflow.RepoState{"acme/app": initflow.RepoDone, "acme/lib": initflow.RepoNeedsYou}
	if len(lines) != len(want) {
		t.Fatalf("the run reported %d lines, want one per repository: %+v", len(lines), lines)
	}
	for _, line := range lines {
		if want[line.Repo] != line.State {
			t.Errorf("the line for %s is %q, want %q", line.Repo, line.State, want[line.Repo])
		}
	}
}

// TestSecretsStageAdmitCountsAsEnrolled: a repository the published policy
// admits is enrolled, whether or not this machine's local config lists it
// (D3350) -- the stage takes its secrets and creates what they live in, and no
// line names a door that would enrol it. The control is the same rig with no
// node read: with nothing of the project's naming the repository, it is left
// for the user, with the door that asks (D5).
func TestSecretsStageAdmitCountsAsEnrolled(t *testing.T) {
	ctx := context.Background()
	run := func(t *testing.T, node bool) (*secretsRig, *initflow.Result) {
		t.Helper()
		view := repoViewOf(t, "acme/app", "bitbucket", checkoutYAML("bitbucket", "oauth", "aurora", ""))
		r := listRig(t, view)
		delete(r.e.lc.Repos, "acme/app") // this machine's config lists no such repository
		if node {
			readNodeFrom(r, bitbucketTokenNode(t, "bitbucket/acme/app"))
		}
		r.stage.resolve(ctx)
		res, err := r.run(t)
		if err != nil {
			t.Fatal(err)
		}
		return r, res
	}

	t.Run("the admitted repository is worked on", func(t *testing.T) {
		r, res := run(t, true)
		if r.stage.list[0].enrol {
			t.Fatal("a repository the published policy admits is not one this door leaves for the user: a published admit counts as enrolled (D3350)")
		}
		if got := stateOf(res, initflow.Secrets); got != initflow.NeedsYou {
			t.Fatalf("state = %q, want needs-you: the token has no project value stored (out %q, errOut %q)", got, r.out.String(), r.errOut.String())
		}
		cmds := strings.Join(leftCommandsOf(res), "\n")
		if strings.Contains(cmds, "fugaro setup") {
			t.Fatalf("the run offers the door that enrols a repository the project already admitted:\n%s", cmds)
		}
		if !strings.Contains(cmds, "fugaro creds set bitbucket-token") {
			t.Fatalf("the run leaves nothing that stores the token the admit makes project-wide:\n%s", cmds)
		}
	})

	t.Run("with no node the repository is left for the user", func(t *testing.T) {
		r, res := run(t, false)
		if !r.stage.list[0].enrol {
			t.Fatal("a repository nothing of the project's names is not left for the user: this door re-converges what is enrolled and enrols none (D5)")
		}
		if got := stateOf(res, initflow.Secrets); got != initflow.NeedsYou {
			t.Fatalf("state = %q, want needs-you", got)
		}
		cmds := strings.Join(leftCommandsOf(res), "\n")
		if !strings.Contains(cmds, "fugaro setup") {
			t.Fatalf("the run does not name the door that enrols the repository:\n%s", cmds)
		}
	})
}

// TestSecretsStageSetupKeepsItsCheckout: `setup`'s stage reads the working
// directory's checkout and never the project's list (R18): the door that
// installs a project is run in one checkout, and the list is `update`'s.
func TestSecretsStageSetupKeepsItsCheckout(t *testing.T) {
	calls := 0
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		calls++
		return []repoView{repoViewOf(t, "acme/other", "github", checkoutYAML("github", "oauth", "aurora", ""))}, nil
	})
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	r.stage.resolve(context.Background())
	if calls != 0 {
		t.Fatal("the setup door read the project's list: its stage works on the checkout it was run in (R18)")
	}
	if r.stage.list != nil {
		t.Fatal("the setup door holds a list of repositories")
	}
	if r.stage.tg == nil || r.stage.tg.repo != "acme/app" {
		t.Fatalf("the setup door's target is %+v, want the checkout's own acme/app", r.stage.tg)
	}
}

// TestSecretsStageCountsAStoredProjectWorkflowSecret: a workflow secret the
// project stores as fugaro_p_<name> and workflow_secrets admits for the
// repository is stored: one `update` leaves nothing for the person, and the
// workflow containers are listed once for every repository and name. A name
// stored nowhere is still missing, with the bare store command (#5216).
func TestSecretsStageCountsAStoredProjectWorkflowSecret(t *testing.T) {
	declared := checkoutYAML("github", "oauth", "aurora", ", secrets: [{ name: nexus-user, env: NEXUS_USER }, { name: nexus-pass, env: NEXUS_PASS }]")
	r := listRig(t,
		repoViewOf(t, "acme/app", "github", declared),
		repoViewOf(t, "acme/lib", "github", declared),
	)
	r.e.lc.WorkflowSecrets = map[string]config.ProjectSecret{
		"nexus-user": {AllowDataTo: []string{"acme/app", "acme/lib"}},
		"nexus-pass": {AllowDataTo: []string{"acme/app", "acme/lib"}},
	}
	for _, repo := range []string{"acme/app", "acme/lib"} {
		for _, name := range []string{"github-app-key", "claude-oauth-token"} {
			r.store.seed(mustSlug("github", repo), name, "stored")
		}
	}
	id, _ := secretname.Project("nexus-user")
	r.store.secrets[id] = &memSecret{
		labels:   map[string]string{intake.LabelScope: string(intake.ScopeShared), intake.LabelWorkflowSecret: intake.WorkflowSecretMarker},
		versions: [][]byte{[]byte("stored")},
	}
	if _, err := r.run(t); err != nil {
		t.Fatal(err)
	}
	for _, tg := range r.stage.list {
		if len(tg.missing) != 1 || tg.missing[0] != "nexus-pass" {
			t.Errorf("%s misses %v, want only nexus-pass", tg.repo, tg.missing)
		}
	}
	var cmds []string
	for _, c := range leftCommandsOf(&initflow.Result{Left: []initflow.Left{r.stage.Left()}}) {
		if strings.Contains(c, "nexus") {
			cmds = append(cmds, c)
		}
	}
	if len(cmds) != 1 || !strings.HasSuffix(cmds[0], "secrets set nexus-pass") {
		t.Errorf("fix lines %q, want the one bare store of nexus-pass", cmds)
	}
}

// A failed project lookup is its error, never a "no" and never a missing name.
func TestProjectLookupFailureIsNotAnAnswer(t *testing.T) {
	ctx := context.Background()
	const entry, canon = "bitbucket/acme/core/*", "bitbucket/acme/app"
	node := &projectpolicy.Policy{AllowRepos: []string{entry}, JobShapes: map[string]projectpolicy.JobShape{"standard": {}}}
	lc := &localcfg.Config{Name: "aurora", Repos: map[string]localcfg.Repo{"acme/app": {Provider: "bitbucket"}}}
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	if got := doctorBitbucketSharedRepos(ctx, newBBProjects(lc), lc, node); len(got) != 0 {
		t.Errorf("shared repos %v", got)
	}
	projects := newBBProjects(lc)
	if _, err := admittedByAJobShape(ctx, projects, lc, node, canon); err == nil || projects.failure() == nil {
		t.Errorf("admittedByAJobShape: %v", err)
	}
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	r.e.lc.Repos = nil
	r.stage.node = node
	if ok, err := r.stage.enrolledRepo(ctx, &secretTarget{repo: "acme/app", provider: "bitbucket"}); ok || err == nil {
		t.Errorf("enrolledRepo: %v, %v", ok, err)
	}
}

func TestSecretsStageProjectLookup(t *testing.T) {
	secrets := map[string]config.ProjectSecret{config.BitbucketSecret: {AllowDataTo: []string{"acme/core/*"}}}
	view := repoViewOf(t, "acme/app", "bitbucket", checkoutYAML("bitbucket", "oauth", "aurora", ""))
	for _, door := range []string{"list", "checkout"} {
		for _, fail := range []bool{false, true} {
			f := &fakeProjects{keys: map[string]string{"bitbucket/acme/app": "CORE"}}
			if fail {
				f = &fakeProjects{err: errors.New("boom")}
			}
			useFakeProjects(t, f)
			var r *secretsRig
			if door == "list" {
				r = listRig(t, view)
			} else {
				r = newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
			}
			r.e.lc.ProjectSecrets = secrets
			r.stage.resolve(context.Background())
			tg, why := r.stage.tg, r.stage.skip
			if door == "list" {
				why = tg.skip
			}
			switch {
			case fail && !strings.Contains(why, "boom"):
				t.Errorf("%s: a failed lookup skips for %q", door, why)
			case !fail && (why != "" || !r.stage.scopeIn(tg, config.BitbucketSecret) || !r.stage.scopeLocalIn(tg, config.BitbucketSecret)):
				t.Errorf("%s: in the project, skip %q, not project scope", door, why)
			}
		}
	}
}

// A secret only the repository's Bitbucket project admits is stored by name
// with --project-wide: the bare command looks no project up.
func TestLeftCommandProjectWide(t *testing.T) {
	r := listRig(t)
	r.e.lc.WorkflowSecrets = map[string]config.ProjectSecret{"nexus-pass": {AllowDataTo: []string{"acme/core/*"}}}
	tg := &secretTarget{repo: "acme/app", provider: "bitbucket", project: projectpolicy.RepoProject{Key: "CORE"}}
	cmds := r.stage.leftCommands(tg, []string{"nexus-pass"}, nil)
	if len(cmds) != 1 || !strings.HasSuffix(cmds[0], "secrets set nexus-pass --project-wide") {
		t.Errorf("fix lines %q, want the --project-wide store of nexus-pass", cmds)
	}
}

// A workflow secret whose newest version is off is one warning with the store
// command, for however many repositories, and never a stop: the update's
// repository stage waits for this one (#7401).
func TestSecretsStageWarnsOfANewestVersionThatIsOff(t *testing.T) {
	declared := checkoutYAML("github", "oauth", "aurora", ", secrets: [{ name: nexus-user, env: NEXUS_USER }]")
	for _, act := range []string{"", "disable", "destroy"} {
		r := listRig(t, repoViewOf(t, "acme/app", "github", declared), repoViewOf(t, "acme/lib", "github", declared))
		r.e.lc.WorkflowSecrets = map[string]config.ProjectSecret{"nexus-user": {AllowDataTo: []string{"acme/app", "acme/lib"}}}
		sm := gcpfake.NewSecrets(t)
		svc, err := gcp.NewSecrets(t.Context(), gcp.Options{GCPProject: "proj-1234", Endpoints: gcp.Endpoints{SecretManager: sm.URL, NoAuth: true}})
		if err != nil {
			t.Fatal(err)
		}
		r.stage.open = func(context.Context) (secretStore, error) { return svc, nil }
		for _, name := range []string{"github-app-key", "claude-oauth-token"} {
			putProjectSecret(t, sm, "aurora", name, []byte("stored"))
		}
		id, _ := secretname.Project("nexus-user")
		sm.Seed(id, map[string]string{intake.LabelScope: string(intake.ScopeShared), intake.LabelWorkflowSecret: intake.WorkflowSecretMarker}, []byte("one"))
		sm.AddVersion(id, []byte("two"))
		var want []string
		if act != "" {
			retireVersion(t, sm, id, "2", act)
			want = []string{"the newest version of nexus-user is disabled or destroyed: run `fugaro secrets set nexus-user --project-wide`"}
		}
		res, err := r.run(t)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.e.r.res.Warnings, want) {
			t.Errorf("%q: warnings %q, want %q", act, r.e.r.res.Warnings, want)
		}
		if len(res.Left) != 0 {
			t.Errorf("%q: the stage stopped: %+v", act, res.Left)
		}
	}
}

// failingWorkflowList refuses the listing of the project's workflow secrets.
type failingWorkflowList struct {
	secretStore
	calls int
}

func (f *failingWorkflowList) List(ctx context.Context, labels map[string]string) ([]gcp.SecretInfo, error) {
	if labels[intake.LabelWorkflowSecret] != "" {
		f.calls++
		return nil, errors.New("listing secrets: refused")
	}
	return f.secretStore.List(ctx, labels)
}

// A failed listing of the workflow secrets is asked once, not once per name of
// every repository (#7433).
func TestSecretsStageRemembersAFailedWorkflowListing(t *testing.T) {
	declared := checkoutYAML("github", "oauth", "aurora", ", secrets: [{ name: nexus-user, env: NEXUS_USER }, { name: nexus-pass, env: NEXUS_PASS }]")
	r := listRig(t, repoViewOf(t, "acme/app", "github", declared), repoViewOf(t, "acme/lib", "github", declared))
	allow := config.ProjectSecret{AllowDataTo: []string{"acme/app", "acme/lib"}}
	r.e.lc.WorkflowSecrets = map[string]config.ProjectSecret{"nexus-user": allow, "nexus-pass": allow}
	sm := gcpfake.NewSecrets(t)
	svc, err := gcp.NewSecrets(t.Context(), gcp.Options{GCPProject: "proj-1234", Endpoints: gcp.Endpoints{SecretManager: sm.URL, NoAuth: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"github-app-key", "claude-oauth-token", "nexus-user", "nexus-pass"} {
		putProjectSecret(t, sm, "aurora", name, []byte("stored"))
	}
	st := &failingWorkflowList{secretStore: svc}
	r.stage.open = func(context.Context) (secretStore, error) { return st, nil }
	res, err := r.stage.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.calls != 1 {
		t.Errorf("the refused listing was asked %d times, want once", st.calls)
	}
	if res.State != initflow.Done {
		t.Errorf("the stage stopped: %+v", res)
	}
}
