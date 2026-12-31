package cli

//fugaro:labels update

// UO2 (D3421): plain `fugaro update`, run from a directory that is no checkout
// of any of the project's repositories, is what takes every one of them off the
// per-repository terrace the release behind left. The walk is the repository
// stage's own (init_repo_stage.go, retireEnrolledRoots): the project's enrolled
// list read as every other stage reads it, and each repository's own root
// retired through the flow the checkout's door already used — the jobs deleted,
// the secret containers kept — with every hold that flow has (a job with a run
// in flight, an image that does not resolve) left exactly as it was.
//
// The world these tests build is the shared retire rig's with two differences:
// the run stands in no checkout at all, and the enrolled list is read through a
// stand-in for the project's own reader (stubEnrolledRepos over a checkout of
// each repository's default branch, which is what that reader answers with).

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The project's two repositories: the one the shared retire rig's fixtures are
// written for, and the sibling a project enrolled and the release behind never
// applied, so it has no root of its own in the installation's state bucket.
const (
	enrolledRootsSandbox = "acme/sandbox"
	enrolledRootsSibling = "acme/other"
)

// enrolledRootsOpts are the facts of the world one test is about. Everything
// else is the shared retire rig's own fixture, unnamed here because it is not
// what the test turns on.
type enrolledRootsOpts struct {
	// repos are the project's enrolled repositories, by canonical name. The walk
	// reads them in canonical order (canonicalViews), whatever order they are
	// listed in here.
	repos []string
	// rooted are the ones whose repository root the release behind left in the
	// installation's state bucket: the ones the walk has something to retire.
	rooted []string
	// noTree is a rooted repository whose workdir holds no copy of the tree the
	// release behind applied its state with -- the migration run on a machine
	// that never ran that release (#5124). The retirement reads the state and
	// writes a destroy-only root of its own; the seeded-tree fixtures never
	// reach this path.
	noTree bool
	// proxy is whether the published node forwards this project's Bitbucket
	// token, which a Bitbucket repository needs before a shared job can clone it
	// (M2's second structural fact).
	proxy bool
	// forget is a versioned state bucket: the emptied state object goes with the
	// retired root, so a later update finds nothing to retire.
	forget bool
	// runningOn is a job an execution is still executing on: deleting it would
	// kill a person's run, so the whole root waits for a later update.
	runningOn string
	// nodeVersion is the version the published node states.
	nodeVersion int
	// profiles is the published node's profiles, nil for the project the release
	// behind left (one standard profile per provider it serves). A node whose
	// profiles serve a repository nothing is what D3458's line is for.
	profiles map[string]any
	// written is a profile's own allow_repos where the test needs it narrower
	// than the enrolment: the list a default profile is written with
	// (createDefaultJobShapes) and the list UO2 holds to the enrolment.
	written map[string]any
	// yaml is the repository's default branch, enrolledRootsYAML when empty: the
	// one test about the stale Vertex record names no auth in its file.
	yaml string
}

// enrolledRootsRig is the world UO2 is about: an installation whose published
// policy node admits the project's repositories on a shared job, run from a
// directory that is not a checkout of any of them.
type enrolledRootsRig struct {
	*initRig
	db    *gcpfake.RTDB
	dirs  map[string]string
	slug  map[string]string
	views []repoView
}

func newEnrolledRootsRig(t *testing.T, o enrolledRootsOpts) *enrolledRootsRig {
	t.Helper()
	if len(o.repos) == 0 {
		o.repos = []string{enrolledRootsSandbox}
	}
	if o.nodeVersion == 0 {
		o.nodeVersion = projectpolicy.Version
	}
	fakeTerminal(t)
	for _, k := range agentMarkers {
		t.Setenv(k, "") // this session may be a coding agent's
	}
	// Always-shared AS2: every repository runs on the project's shared jobs, so
	// the flip S10 once gated is the world by construction and no test sets it.
	r, db := proxiedConvergeRig(t)
	noProjectLayer(t)
	enrolRootsConfig(t, r, o.repos)
	// The node's lists are canonical (provider/owner/name): the spelling the
	// published policy and every profile's own list are written in.
	var enrolled []string
	for _, repo := range o.repos {
		enrolled = append(enrolled, canonicalOf(t, repo))
	}
	if o.profiles != nil {
		publishProfilesNode(t, db, o.nodeVersion, o.proxy, enrolled, o.profiles, o.written)
	} else {
		publishMigratedNode(t, db, o.nodeVersion, o.proxy, enrolled...)
	}
	rig := &enrolledRootsRig{initRig: r, db: db, dirs: map[string]string{}, slug: map[string]string{}}
	// The secrets an installation that has run once already holds for every
	// repository it lists: the secrets stage reads them all, and this run is not
	// in a checkout for its own repository to be the whole answer.
	for _, repo := range o.repos {
		yaml := o.yaml
		if yaml == "" {
			yaml = enrolledRootsYAML
		}
		dir := repoCheckout(t, "https://bitbucket.org/"+repo+".git", yaml)
		rig.dirs[repo] = dir
		slug, err := task.Slug("bitbucket", repo)
		if err != nil {
			t.Fatal(err)
		}
		rig.slug[repo] = slug
		for _, logical := range []string{config.ClaudeOAuthToken, config.BitbucketSecret} {
			seedNamedRepoSecret(t, r, gitprov.KindBitbucket, repo, logical)
		}
	}
	if o.proxy {
		// The file the node's bitbucket_token block is derived from: the entry
		// `fugaro secrets set bitbucket-token --proxy` writes, naming every
		// repository this config enrols. Every update's policy stage publishes
		// the node from the file, so a rig without the entry would have the
		// update drop the block the fixture's node carries — and with it the
		// project candidate the next run's secrets stage reads the token by.
		r.appendConfig(t, projectSecretsBlock(o.repos))
		// The project's own Bitbucket token, the copy the node's proxy forwards
		// and a shared job mounts instead of the repository's own: without it a
		// project whose repositories' own copies the update retires would hold
		// no token at all, which is a state the secrets stage is right to name.
		putProjectSecret(t, r.sm, initProjectName, config.BitbucketSecret, []byte("stored-before-this-run"))
	}
	stubEnrolledRepos(t, func(ctx context.Context, in enrolledIn) ([]repoView, []string) {
		return rig.readViews(ctx, in), nil
	})
	if o.forget {
		r.gcs.SetVersioning(initStateBucket, true)
	}
	var rooted []string
	for _, repo := range o.repos {
		if !slices.Contains(o.rooted, repo) {
			continue
		}
		rooted = append(rooted, repo)
		slug, label := rig.slug[repo], ""
		if l, err := gcp.RepoLabel(slug); err != nil {
			t.Fatal(err)
		} else {
			label = l
		}
		writeRepoStateObject(t, r, slug, repoRootStateDoc(t, slug))
		// The tree the release behind wrote into that repository's own workdir:
		// the retirement opens that copy and never one this binary rebuilds
		// (UO6), and this rig's terraform is scripted, so the tree only has to be
		// there. o.noTree is the machine that never ran that release, which holds
		// the state and no copy of the tree it was applied with (#5124).
		if !o.noTree {
			seedRepoRootWorkdir(t, slug, repoRootTreeFiles())
		}
		r.run.SetJob(enrolledJobName(slug), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "app",
		}, "us-east5-docker.pkg.dev/proj-1234/fugaro/"+slug+"-app:1")
		r.run.SetJob(enrolledCheckJobName(slug), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelRole: "check",
		}, "us-east5-docker.pkg.dev/proj-1234/fugaro/"+slug+"-check:1")
	}
	if len(rooted) > 0 {
		doc := repoRootStateDoc(t, rig.slug[rooted[0]])
		// The two state reads of the retirement's own flow: the one it plans
		// from, and — a versioned bucket — the one that says the emptied state
		// object may go (forgetRetiredRoot). The list repeats its last entry.
		r.script["show -json@repo"] = []map[string]any{{"stdout": doc}, {"stdout": emptyStateDoc}}
		r.script["show@repo"] = map[string]any{"stdout": sharedDestroyPlan(t)}
		r.script["plan"] = map[string]any{"exit": 2}
	}
	if o.runningOn != "" {
		r.run.Start(o.runningOn)
	}
	r.save(t)
	// The run stands in no checkout of any repository, which is the whole point
	// of the walk: nothing about the project's repositories reaches it but the
	// list it reads.
	t.Chdir(t.TempDir())
	return rig
}

// projectSecretsBlock is the local config's project_secrets entry for the
// Bitbucket token: the switch `fugaro secrets set bitbucket-token --proxy`
// writes, naming every repository this config enrols — the pair
// projectpolicy.DeriveBitbucketTokenFor publishes the node's block from.
func projectSecretsBlock(repos []string) string {
	var b strings.Builder
	b.WriteString("project_secrets:\n  " + config.BitbucketSecret + ":\n    proxy: true\n    allow_data_to: [")
	for i, repo := range repos {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(repo)
	}
	b.WriteString("]\n")
	return b.String()
}

// enrolledRootsYAML is a repository's default branch: the project's own file,
// with the workflow the project's config entry for it names.
const enrolledRootsYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\n" +
	"git: { provider: bitbucket, base_branch: main }\n" +
	"workflows:\n  app:\n    commands: { build: sh build.sh, test: sh test.sh }\n"

// readViews is the project's repositories as the reader answers: one view per
// enrolled repository, read at its own default branch. Each repository's default
// branch is a checkout of its own (repoCheckout), which is the only way a
// hermetic fixture can hold one — and no stage of this run reads that
// directory: the run is started in a directory that holds nothing.
func (r *enrolledRootsRig) readViews(ctx context.Context, in enrolledIn) []repoView {
	if len(r.views) > 0 {
		return r.views
	}
	for _, repo := range slices.Sorted(maps.Keys(r.dirs)) {
		dir := r.dirs[repo]
		oi, ok := readOrigin(ctx, dir)
		if !ok {
			continue
		}
		v := repoView{Repo: oi.Repo, Provider: repoProviderOf(in.LC, oi.Repo)}
		db := defaultBranchParse(ctx, dir)
		if db.ref == "" || !db.read || db.cfg == nil {
			continue
		}
		v.Branch = strings.TrimPrefix(db.ref, "origin/")
		v.Head = headOfDefaultBranch(ctx, dir, db.ref)
		v.YAML, v.Cfg = db.data, db.cfg
		v.Files = checkoutFiles(dir, in.ExtraPaths)
		r.views = append(r.views, v)
	}
	return r.views
}

// update is one plain `fugaro update`, the door the HARD RULE makes the whole
// upgrade: no flag names a repository and no checkout of one stands under it.
func (r *enrolledRootsRig) update(t *testing.T) (string, error) {
	t.Helper()
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	return out + errOut, err
}

// enrolledJobNameMust is enrolledJobName for a test that needs the name before
// the rig exists (the job an execution is started on).
func enrolledJobNameMust(t *testing.T, repo string) string {
	t.Helper()
	slug, err := task.Slug("bitbucket", repo)
	if err != nil {
		t.Fatal(err)
	}
	return enrolledJobName(slug)
}

// retireCalls is the terraform subcommands the run made, one line each, with a
// state subcommand's own word kept: what a failure's message shows.
func (r *enrolledRootsRig) retireCalls(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range r.calls(t) {
		out = append(out, strings.Join(c, " "))
	}
	return out
}

// stateObjects is what the installation's state bucket still holds under a
// repository's prefix.
// repoWorkdirOf is the repository's own workdir: where the release behind wrote
// the tree it applied, and where an update with no copy of that tree prepares a
// root of its own (#5124).
func (r *enrolledRootsRig) repoWorkdirOf(t *testing.T, repo string) string {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, r.slug[repo])
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

// releaseRootDir is the directory ReuseWorkdir opens for the tree the release
// behind left. Nothing this binary writes may land in it: that seam is the
// release's own copy, and --forget reads it too.
func (r *enrolledRootsRig) releaseRootDir(t *testing.T, repo string) string {
	t.Helper()
	return filepath.Join(r.repoWorkdirOf(t, repo), "gcp", "roots", "repo")
}

// destroyRootFile is a path under the destroy-only root an update prepares for a
// repository whose own tree this machine does not hold (#5124).
func (r *enrolledRootsRig) destroyRootFile(t *testing.T, repo, name string) string {
	t.Helper()
	return filepath.Join(r.repoWorkdirOf(t, repo), infra.RepoDestroyDir, "roots", "repo", name)
}

func (r *enrolledRootsRig) stateObjects(t *testing.T, repo string) []string {
	t.Helper()
	names, err := infra.RepoStateObjects(t.Context(), retireClients(t, r.initRig), initStateBucket, r.slug[repo])
	if err != nil {
		t.Fatalf("listing %s's state objects: %v", repo, err)
	}
	return names
}

// enrolledJobName and enrolledCheckJobName are the two jobs the repository
// root's module writes for one repository (modules/workflow/job.tf,
// modules/repo/check.tf), named by the one source of a name's spelling
// (internal/backend/gcp): the state the release behind left carries the names
// the module was planned with, and a hand-built one would be the fixture's
// opinion rather than the module's.
func enrolledJobName(slug string) string      { return testutil.JobNamed(slug, "app") }
func enrolledCheckJobName(slug string) string { return gcp.CheckJobName(slug) }

// repoRootStateDoc is the repository root's state as the release behind wrote it
// for ANY repository of the project: the workflow's job and its own account, the
// repository's build account and registry, the check job, and the OAuth
// container no workflow mounts any more. It is sharedRootStateDoc with the names
// the module derives from the repository's slug rather than one repository's
// own.
func repoRootStateDoc(t *testing.T, slug string) string {
	t.Helper()
	workflow := []any{
		map[string]any{"address": sharedJobSaAddr, "mode": "managed", "type": "google_service_account",
			"name": "job", "values": map[string]any{"account_id": enrolledJobName(slug)}},
		map[string]any{"address": sharedWorkflowJobAddr, "mode": "managed", "type": "google_cloud_run_v2_job",
			"name": "this", "values": map[string]any{
				"name": enrolledJobName(slug), "location": sharedRegion, "deletion_protection": true}},
	}
	repo := []any{
		map[string]any{"address": sharedBuildSaStateAddr, "mode": "managed", "type": "google_service_account",
			"name": "build", "values": map[string]any{"account_id": "fugaro-build"}},
		map[string]any{"address": sharedRegistryStateAddr, "mode": "managed", "type": "google_artifact_registry_repository",
			"name": "images", "values": map[string]any{"repository_id": slug}},
		map[string]any{"address": sharedSecretAddr, "mode": "managed", "type": "google_secret_manager_secret",
			"name": "this", "values": map[string]any{"secret_id": gcp.SecretID(slug, sharedOAuthName)}},
		map[string]any{"address": sharedCheckJobAddr, "mode": "managed", "type": "google_cloud_run_v2_job",
			"name": "check", "values": map[string]any{
				"name": enrolledCheckJobName(slug), "location": sharedRegion, "deletion_protection": true}},
	}
	return stateDoc(t, repo, workflow)
}

// enrolRootsConfig rewrites the project's config so that it lists exactly the
// repositories the test enrols, each on Bitbucket with the workflow its default
// branch declares. The file is written whole: a second repos: key is refused by
// the local config's own strict decode.
func enrolRootsConfig(t *testing.T, r *initRig, repos []string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	block := "repos:\n"
	for _, repo := range repos {
		block += "  " + repo + ": { provider: bitbucket, base_branch: master, workflows: [app] }\n"
	}
	// The rig's own repos block goes and this one takes its place, in place: a
	// second repos: key is refused by the config's strict decode, and the keys
	// the rig appends after it (its budget block, which the policy read needs)
	// stay where they are.
	var out []string
	replacing := strings.Index(string(b), "repos:\n") < 0
	for _, line := range strings.SplitAfter(string(b), "\n") {
		switch {
		case strings.HasPrefix(line, "repos:"):
			out = append(out, block)
			replacing = true
		case replacing && strings.HasPrefix(line, "  "):
			// an entry of the block being replaced
		default:
			replacing = false
			out = append(out, line)
		}
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Join(out, "")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// publishProfilesNode is publishMigratedNode over the profiles a test states:
// the enrolment is the node's own allow_repos, as it always is, and the profiles
// are the caller's — so a test can publish a node no profile of which serves a
// repository (D3458), or one whose standard profile was written with a narrower
// list than the enrolment (UO2's admission).
func publishProfilesNode(t *testing.T, db *gcpfake.RTDB, version int, proxy bool, repos []string, profiles, written map[string]any) {
	t.Helper()
	for name, list := range written {
		if pr, ok := profiles[name].(map[string]any); ok {
			pr["allow_repos"] = list
		}
	}
	node := map[string]any{"version": version, "allow_repos": repos, shapesKey(version): profiles}
	if proxy {
		node["bitbucket_token"] = map[string]any{"allow_repos": repos, "proxy": true}
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), node)
}

// TestUpdateRetiresEveryRepoRoot: the migration UO2 makes complete. One plain
// `fugaro update`, from a directory that is no checkout of any of the project's
// repositories, covers the project whole: the repository whose own root the
// release behind left has that root taken apart — the state removal, the destroy
// plan, the apply and the API delete of the jobs no apply can finish — and the
// one the release behind never applied is named in the same pass as having no
// root to retire, with no flag naming either of them and no checkout of any.
//
// A repository left with its own root would be a repository still running on the
// terrace the release behind built, which is the fact this task exists to
// remove.
func TestUpdateRetiresEveryRepoRoot(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{enrolledRootsSibling, repo}, rooted: []string{repo}, proxy: true, forget: true,
	})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("one fugaro update did not retire the project's repository root: %v\n%s", err, out)
	}
	slug := r.slug[repo]
	for _, want := range []string{
		"⚠ This change retires",
		"deleted the orphaned Cloud Run job " + enrolledJobName(slug),
		"deleted the orphaned Cloud Run job " + enrolledCheckJobName(slug),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
	}
	quiet := "Nothing to retire: " + enrolledRootsSibling + " has no Terraform state of its own"
	if strings.Contains(screenOf(out), quiet) || !strings.Contains(out, quiet) {
		t.Errorf("want %q in the log and not on the screen:\n%s", quiet, out)
	}
	if !callsPlanDestroy(r.calls(t)) {
		t.Errorf("the walk planned with no -destroy, so it planned a root the module still declares:\n%s", strings.Join(r.retireCalls(t), "\n"))
	}
	// Two applies and no more: the converge's own (the installation root) and
	// the retirement's, whose plan is the destroy plan asserted above.
	if n := len(r.ran(t, "apply")); n != 2 {
		t.Errorf("apply ran %d time(s), want the converge's one and the retirement's: %q", n, r.retireCalls(t))
	}
	var removed []string
	for _, call := range r.ran(t, "state rm") {
		removed = append(removed, call[len(call)-1])
	}
	rm := strings.Join(removed, " ")
	for _, want := range []string{sharedWorkflowJobAddr, sharedCheckJobAddr, sharedSecretAddr} {
		if !strings.Contains(rm, want) {
			t.Errorf("the state removal does not name %s: %s", want, rm)
		}
	}
	deletes := r.run.JobDeletes()
	if len(deletes) != 2 {
		t.Fatalf("the API delete ran for %v, want both jobs of the repository whose root the walk retired", deletes)
	}
	for _, job := range []string{enrolledJobName(slug), enrolledCheckJobName(slug)} {
		if r.run.HasJob(job) {
			t.Errorf("%s is still there after the update, so the repository still runs on its own job", job)
		}
	}
	if names := r.stateObjects(t, repo); len(names) != 0 {
		t.Errorf("the retired repository still holds %v in gs://%s", names, initStateBucket)
	}
	if names := r.stateObjects(t, enrolledRootsSibling); len(names) != 0 {
		t.Errorf("the walk wrote %v under the prefix of a repository that has no root of its own", names)
	}
}

// TestUpdateWalkEnrolsTheAdmittedRepo: always-shared AS4. convergeSharedEnrolments
// no longer asks the retired spec mark, which was false for every installation,
// so a plain update's walk writes the checkout door's own enrolment for every
// served repository: the local config entry from the repository's default
// branch. The rig seeds the entry with a wrong base branch on purpose, so the
// write is visible — a walk that skipped it, as the old mark made it, leaves
// the seed untouched. The walk also writes neither per-repository served fact
// (D3932), which the entry pins too.
func TestUpdateWalkEnrolsTheAdmittedRepo(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, proxy: true})
	if out, err := r.update(t); err != nil {
		t.Fatalf("the update failed: %v\n%s", err, out)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := lc.Repos[repo]
	if !ok {
		t.Fatalf("the walk wrote no local config entry for %s: %v", repo, slices.Sorted(maps.Keys(lc.Repos)))
	}
	if entry.BaseBranch != "main" {
		t.Errorf("%s's entry carries base_branch %q, want the default branch's %q: the walk did not enrol the repository", repo, entry.BaseBranch, "main")
	}
	if !slices.Contains(entry.Workflows, "app") {
		t.Errorf("%s's entry holds workflows %v, want the default branch's app", repo, entry.Workflows)
	}
}

// TestUpdateKeepsANonMainBaseBranch: a repository's file that writes no
// git.base_branch leaves the entry's own branch alone, so the walk's
// enrolment does not turn master into the default main (#5645).
func TestUpdateKeepsANonMainBaseBranch(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{repo}, proxy: true,
		yaml: strings.Replace(enrolledRootsYAML, "git: { provider: bitbucket, base_branch: main }", "git: { provider: bitbucket }", 1),
	})
	if out, err := r.update(t); err != nil {
		t.Fatalf("the update failed: %v\n%s", err, out)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.Repos[repo].BaseBranch; got != "master" {
		t.Errorf("%s's entry carries base_branch %q after the update, want master", repo, got)
	}
}

// TestRetiredRootKeepsSecretContainers: M1 (D2313) under the walk. The
// containers hold the values a returning repository-level secrets feature will
// want, so a whole-root retirement takes them out of the root's state and
// destroys nothing: the container is in the summary's KEPT list, the state
// removal names it, and Secret Manager is untouched afterwards.
func TestRetiredRootKeepsSecretContainers(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, rooted: []string{repo}, proxy: true})
	id := gcp.SecretID(r.slug[repo], sharedOAuthName)
	// The container the installation holds for the repository's OAuth token,
	// with the value that was stored in it (the rig's own fixture).
	before := string(r.sm.Latest(id))
	if before == "" {
		t.Fatalf("the fixture holds no version in %s, so this test could not tell a kept container from a destroyed one", id)
	}
	logsBefore := logNames(t, "update")
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the walk did not retire the root: %v\n%s", err, out)
	}
	// The KEPT list is the log's: the terminal carries the one summary line.
	log := logsAdded(t, logsBefore, "update")
	if !strings.Contains(log, "leaves Terraform's state, unmanaged; Secret Manager is untouched") {
		t.Errorf("the retirement does not say what it keeps:\n%s", log)
	}
	var removed []string
	for _, call := range r.ran(t, "state rm") {
		removed = append(removed, call[len(call)-1])
	}
	if !slices.Contains(removed, sharedSecretAddr) {
		t.Errorf("the state removal does not name %s, so the container is left in the state of a root nothing applies any more: %v", sharedSecretAddr, removed)
	}
	if got := string(r.sm.Latest(id)); got != before {
		t.Errorf("the container's version reads %q after the retirement, want the value it held (%q)", got, before)
	}
	if gone := r.sm.Deleted(); len(gone) != 0 {
		t.Errorf("the walk deleted the secret container(s) %v, and Fugaro never deletes one (M1, D2313)", gone)
	}
	if gone := r.sm.Destroyed(); len(gone) != 0 {
		t.Errorf("the walk destroyed %v, which is a secret version's deletion", gone)
	}
}

// TestRetireWaitsOnInFlight: F38 under the walk. A job an execution is running
// on is a person's work, and deleting the job kills the run with it. The update
// names the job and leaves the whole root alone — a later update retires it once
// that run has finished — and nothing of the root is removed, planned or deleted
// in the meantime.
func TestRetireWaitsOnInFlight(t *testing.T) {
	const repo = enrolledRootsSandbox
	// The job the fixture has a run executing on: it is named from the
	// repository's slug, so it is read off the rig rather than spelled here.
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{repo}, rooted: []string{repo}, proxy: true, runningOn: enrolledJobNameMust(t, repo),
	})
	job := enrolledJobName(r.slug[repo])
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed over a repository whose job is running a run: %v\n%s", err, out)
	}
	want := "note: " + repo + "'s own root is not retired here: a run is executing on " + job +
		"; run `fugaro update` after that run ends"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not say %q:\n%s", want, out)
	}
	// The repository root's own flow did not reach its plans: the run's one
	// apply is the converge's, and no destroy plan and no state removal of this
	// root's addresses is in the log.
	if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 || len(r.ran(t, "apply")) != 1 {
		t.Errorf("the walk retired a root whose job has a run in flight: %q", r.retireCalls(t))
	}
	for _, j := range []string{job, enrolledCheckJobName(r.slug[repo])} {
		if !r.run.HasJob(j) {
			t.Errorf("%s is gone, and deleting it takes the execution running on it with it", j)
		}
	}
	if len(r.run.JobDeletes()) != 0 {
		t.Errorf("the update deleted %v through the API", r.run.JobDeletes())
	}
	if names := r.stateObjects(t, repo); len(names) == 0 {
		t.Errorf("the state object went, so a later update has nothing left to retire")
	}
	_, lg := onlyLog(t, "update")
	if note := "retired the own roots of 0 of the project's 1 enrolled repository"; !strings.Contains(out+lg, note) {
		t.Errorf("the summary counts the held root as retired, want %q:\n%s", note, out)
	}
}

// TestUpdateRetiresARootWithNoLocalTree: #5124. A machine that never ran the
// release behind for a repository holds no copy of the tree its state was
// applied with, and before this task that was the by-hand removal the release
// notes named -- the one thing CLAUDE.md's HARD RULE forbids an update to leave
// behind. The state names every address the root manages, so the update retires
// it from the state alone: it prepares a destroy-only root of its own below the
// repository's workdir, plans the same destroy through the same wrapper, applies
// it, and deletes the jobs no apply can finish through the API.
//
// The second update has nothing left to do: the root went with its state object,
// so the walk names it as having no root of its own and plans nothing.
func TestUpdateRetiresARootWithNoLocalTree(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{repo}, rooted: []string{repo}, proxy: true, forget: true, noTree: true,
	})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("one fugaro update did not retire a root whose tree this machine does not hold: %v\n%s", err, out)
	}
	slug := r.slug[repo]
	for _, want := range []string{
		"deleted the orphaned Cloud Run job " + enrolledJobName(slug),
		"deleted the orphaned Cloud Run job " + enrolledCheckJobName(slug),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
	}
	// The line the release notes were named in is gone, and nothing took its
	// place: the retirement is made here.
	for _, absent := range []string{"holds no copy of the tree", "the release notes say how"} {
		if strings.Contains(out, absent) {
			t.Errorf("the run still hands the retirement back to the owner (%q):\n%s", absent, out)
		}
	}
	// The plan is a destroy plan of the root this run wrote, and it is the only
	// plan of this root -- the tree the module declares is not on this machine
	// to plan.
	if !callsPlanDestroy(r.calls(t)) {
		t.Errorf("the retirement planned no destroy:\n%s", strings.Join(r.retireCalls(t), "\n"))
	}
	if n := len(r.ran(t, "state rm")); n != 3 {
		t.Errorf("state rm ran %d time(s), want one per address the removal set holds: %q", n, r.retireCalls(t))
	}
	if _, err := os.Stat(r.destroyRootFile(t, repo, "main.tf")); err != nil {
		t.Errorf("the update prepared no destroy-only root: %v", err)
	}
	// The workdir the release behind owns stays empty: gcp/roots/repo is the
	// seam ReuseWorkdir opens for that release's copy, and only for it.
	if _, err := os.Stat(r.releaseRootDir(t, repo)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the update wrote gcp/roots/repo, the seam ReuseWorkdir owns for the release behind's own copy: %v", err)
	}
	// Both jobs carry deletion_protection in the state, so the API delete is what
	// finishes them, and the state object goes with the root.
	if deletes := r.run.JobDeletes(); len(deletes) != 2 {
		t.Fatalf("the API delete ran for %v, want both of the repository's jobs", deletes)
	}
	for _, job := range []string{enrolledJobName(slug), enrolledCheckJobName(slug)} {
		if r.run.HasJob(job) {
			t.Errorf("%s is still there after the update", job)
		}
	}
	if names := r.stateObjects(t, repo); len(names) != 0 {
		t.Errorf("the retired repository still holds %v in gs://%s", names, initStateBucket)
	}

	// The second update: the root and its state object are gone, so the walk
	// plans no destroy, removes no address and deletes no job.
	before := len(r.calls(t))
	out2, err := r.update(t)
	if err != nil {
		t.Fatalf("the second update failed over a repository that has no root left: %v\n%s", err, out2)
	}
	want := "Nothing to retire: " + repo + " has no Terraform state of its own"
	if !strings.Contains(out2, want) {
		t.Errorf("the second update does not say %q:\n%s", want, out2)
	}
	second := r.calls(t)[before:]
	if len(planDestroys(second)) != 0 {
		t.Errorf("the second update planned a destroy of a root that is already gone: %q", second)
	}
	if n := len(r.ran(t, "state rm")); n != 3 {
		t.Errorf("state rm ran %d time(s) over both updates, want the first update's three and no more: %q", n, r.retireCalls(t))
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 2 {
		t.Errorf("the second update deleted %v through the API, want the first update's two and no more", deletes)
	}
}

// TestRetireWaitsOnInFlightWithNoLocalTree: F38 on #5124's path. The in-flight
// rule is asked of the state and the jobs, not of the tree, so it holds exactly
// as it does on the seeded-tree path: the update names the job a run is
// executing on and leaves the whole root -- and nothing of it is removed,
// planned or deleted in the meantime.
func TestRetireWaitsOnInFlightWithNoLocalTree(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{repo}, rooted: []string{repo}, proxy: true, noTree: true,
		runningOn: enrolledJobNameMust(t, repo),
	})
	job := enrolledJobName(r.slug[repo])
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed over a repository whose job is running a run: %v\n%s", err, out)
	}
	want := "note: " + repo + "'s own root is not retired here: a run is executing on " + job +
		"; run `fugaro update` after that run ends"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not say %q:\n%s", want, out)
	}
	if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 || len(r.ran(t, "apply")) != 1 {
		t.Errorf("the walk retired a root whose job has a run in flight: %q", r.retireCalls(t))
	}
	for _, j := range []string{job, enrolledCheckJobName(r.slug[repo])} {
		if !r.run.HasJob(j) {
			t.Errorf("%s is gone, and deleting it takes the execution running on it with it", j)
		}
	}
	if len(r.run.JobDeletes()) != 0 {
		t.Errorf("the update deleted %v through the API", r.run.JobDeletes())
	}
	if names := r.stateObjects(t, repo); len(names) == 0 {
		t.Errorf("the state object went, so a later update has nothing left to retire")
	}
}

// TestUpdateRetiresARootWithNoLocalTreeThroughTheDestroyOnlyRoot: the walk
// retires every repository of the project through ONE initRun, and each one is
// planned in a destroy-only root of this release's own (#5493), whether or not
// this machine holds the copy of the tree its state was applied with (#5124).
// The repository whose copy is missing retires from the state alone, and the one
// whose workdir holds a copy with the registry's guard retires the same way, so
// no guard is lifted and none can abort the destroy plan after the state removal.
func TestUpdateRetiresARootWithNoLocalTreeThroughTheDestroyOnlyRoot(t *testing.T) {
	const seeded = enrolledRootsSandbox
	// The walk is canonical, so the repository whose copy this machine lacks is
	// the one that runs first: acme/other before acme/sandbox.
	const lacks = enrolledRootsSibling
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{seeded, lacks}, rooted: []string{seeded, lacks}, proxy: true,
	})
	// The copy the release behind wrote for the first repository is not on this
	// machine: the state the bucket holds is all this update has of it (#5124).
	if err := os.RemoveAll(r.releaseRootDir(t, lacks)); err != nil {
		t.Fatal(err)
	}
	// The copy the second repository's workdir holds predates DG3: it still
	// carries the registry's own guard, which the retirement lifts out of that
	// copy for its one plan and apply.
	path := filepath.Join(r.repoWorkdirOf(t, seeded), "gcp", "modules", "repo", "registry.tf")
	guarded := strings.Replace(guardlessRegistryTF,
		"  count = var.registry ? 1 : 0\n",
		"  count = var.registry ? 1 : 0\n  lifecycle {\n    prevent_destroy = true\n  }\n", 1)
	if err := os.WriteFile(path, []byte(guarded), 0o600); err != nil {
		t.Fatal(err)
	}
	// The walk's own state reads, in the walk's own order: the last entry
	// repeats, so the second repository's read answers with its own document
	// however many reads the first one takes.
	r.script["show -json@repo"] = []map[string]any{
		{"stdout": repoRootStateDoc(t, r.slug[lacks])},
		{"stdout": repoRootStateDoc(t, r.slug[seeded])},
	}
	r.script["show@repo"] = map[string]any{"stdout": sharedDestroyPlan(t)}
	r.script["plan"] = map[string]any{"exit": 2}
	r.save(t)
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed over a project of two rooted repositories: %v\n%s", err, out)
	}
	// The premise: the walk read the repository without the copy first. A walk
	// that ever does not no longer exercises a fact left over from one
	// repository to the next, and this test would pass for the wrong reason.
	first, second := strings.Index(out, enrolledJobName(r.slug[lacks])), strings.Index(out, enrolledJobName(r.slug[seeded]))
	if first < 0 || second < 0 || first > second {
		t.Fatalf("the walk did not read %s before %s (at %d and %d), which is what this test turns on:\n%s",
			lacks, seeded, first, second, out)
	}
	if _, err := os.Stat(r.destroyRootFile(t, lacks, "main.tf")); err != nil {
		t.Errorf("the update did not retire %s from the state alone: %v", lacks, err)
	}
	if _, err := os.Stat(r.destroyRootFile(t, seeded, "main.tf")); err != nil {
		t.Errorf("the update did not retire %s through the destroy-only root: %v\ncalls:\n%s",
			seeded, err, strings.Join(r.retireCalls(t), "\n"))
	}
}

// TestRetireWaitsOnAnOpenBuildLease: D3816 under the walk. The whole root's
// retirement destroys the repository's build account, and the account is the
// identity a derived `--workflow` build runs as. A build lease the repository
// still holds open is a build that may still be running, so the update names it
// and leaves the whole root alone -- a later update retires it once that build
// has finished -- and nothing of the root is removed, planned or deleted in the
// meantime.
func TestRetireWaitsOnAnOpenBuildLease(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, rooted: []string{repo}, proxy: true})
	slug := r.slug[repo]
	r.db.Set(budget.PathBuildLease(slug, "b-1"), budget.BuildLease{
		State: budget.BuildLeaseOpen, Repo: slug, ID: "b-1", By: "owner@example.com",
		Exp: time.Now().Add(time.Hour).UnixMilli(),
	})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed over a repository with a build in flight: %v\n%s", err, out)
	}
	want := "note: " + repo + "'s own root is not retired here: a build of it may still be running" +
		"; run `fugaro update` after that build ends"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not say %q:\n%s", want, out)
	}
	// The repository root's own flow did not reach its plans: the run's one
	// apply is the converge's, and no destroy plan and no state removal of this
	// root's addresses is in the log.
	if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 || len(r.ran(t, "apply")) != 1 {
		t.Errorf("the walk retired a root with a build in flight: %q", r.retireCalls(t))
	}
	if names := r.stateObjects(t, repo); len(names) == 0 {
		t.Errorf("the state object went, so a later update has nothing left to retire")
	}
}

// TestRetireWaitsWhenTheBuildLeaseCannotBeRead: D3816's failing direction. A
// build lease database the update cannot read is not "no build is running": the
// account may not be destroyed under a build nobody could see, so the whole
// root waits -- the repository is held, and the line names the repository whose
// build could not be read -- and nothing of the root is removed, planned or
// deleted in the meantime.
func TestRetireWaitsWhenTheBuildLeaseCannotBeRead(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{repo}, rooted: []string{repo}, proxy: true})
	slug := r.slug[repo]
	r.db.DenyRead(budget.PathBuildLeases(slug))
	out, err := r.update(t)
	if err == nil {
		t.Fatalf("a run that held a repository reported success:\n%s", out)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("the run is exit %d, want %d: a read it could not make is held for the owner, never a failure of the whole update\n%s",
			got, ExitUserError, out)
	}
	want := "held for you (repository): " + repo + ": its own root is not retired here: whether a build of " + repo + " is running could not be read"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not hold %s with the read it could not make:\n  want %q\n%s", repo, want, out)
	}
	if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 || len(r.ran(t, "apply")) != 1 {
		t.Errorf("the walk retired a root whose build leases it could not read: %q", r.retireCalls(t))
	}
	if names := r.stateObjects(t, repo); len(names) == 0 {
		t.Errorf("the state object went, so a later update has nothing left to retire")
	}
}

// TestUnservedRepoRunsOnDefault: D3458. A repository no profile of the project
// serves keeps its own root — nothing else runs its workflows yet — and the
// update prints one line naming the repository and the profile setting to add.
// Once the project's default profile is there, the repository is admitted by it
// (infra.SharedRepo over a profile held to the enrolment, UO2's own rule) and
// the walk retires its root, which is the same repository running on the
// project's shared job instead of one of its own.
func TestUnservedRepoRunsOnDefault(t *testing.T) {
	const repo = enrolledRootsSandbox
	// A project whose node serves this repository nothing: the release behind it
	// published no profile its provider could be admitted by.
	t.Run("no profile serves it: the line names the profile to add", func(t *testing.T) {
		r := newEnrolledRootsRig(t, enrolledRootsOpts{
			repos: []string{repo}, rooted: []string{repo}, proxy: true,
			profiles: map[string]any{},
		})
		out, err := r.update(t)
		if err != nil {
			t.Fatalf("the update failed over a repository no profile serves: %v\n%s", err, out)
		}
		want := "note: " + repo + " runs on no shared job shape: add job_shapes." + projectpolicy.DefaultJobShapeName +
			" (its resources and image) to the project's settings and update again"
		if !strings.Contains(out, want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
		if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 {
			t.Errorf("the walk retired the root of a repository nothing else runs: %q", r.retireCalls(t))
		}
		if names := r.stateObjects(t, repo); len(names) == 0 {
			t.Errorf("the repository's own root went, and no shared job of the project runs its workflows")
		}
		if len(r.run.JobDeletes()) != 0 {
			t.Errorf("the update deleted %v through the API", r.run.JobDeletes())
		}
	})

	// The admission itself, over the node a project of two providers publishes:
	// the default profile was written when only the sibling was enrolled, and UO2
	// holds a default profile to the enrolment rather than to that list (D3421,
	// projectpolicy.DerivedProfileScope) — which is what makes this repository
	// run on it.
	t.Run("the default profile admits what the project enrols", func(t *testing.T) {
		profiles := map[string]any{projectpolicy.DefaultJobShapeName: map[string]any{
			"provider": "bitbucket", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
		}}
		r := newEnrolledRootsRig(t, enrolledRootsOpts{
			repos: []string{enrolledRootsSibling, repo}, rooted: []string{repo}, proxy: true, forget: true,
			profiles: profiles,
			written:  map[string]any{projectpolicy.DefaultJobShapeName: []string{canonicalOf(t, enrolledRootsSibling)}},
		})
		p := &projectpolicy.Policy{
			AllowRepos: []string{canonicalOf(t, enrolledRootsSibling), canonicalOf(t, repo)},
			JobShapes:  map[string]projectpolicy.JobShape{projectpolicy.DefaultJobShapeName: {}},
		}
		if !infra.SharedRepo(p, "bitbucket", repo) {
			t.Fatalf("%s is not admitted by the project's default profile, so nothing runs its workflows once its own root is retired", repo)
		}
		out, err := r.update(t)
		if err != nil {
			t.Fatalf("the update failed over a repository the project's default profile admits: %v\n%s", err, out)
		}
		if !strings.Contains(out, "deleted the orphaned Cloud Run job "+enrolledJobName(r.slug[repo])) {
			t.Errorf("the walk did not retire the root the default profile's admission takes away:\n%s", out)
		}
		if names := r.stateObjects(t, repo); len(names) != 0 {
			t.Errorf("the retired repository still holds %v in gs://%s", names, initStateBucket)
		}
	})
}

// canonicalOf is one repository's canonical name, the spelling the node's lists
// and its profiles use.
func canonicalOf(t *testing.T, repo string) string {
	t.Helper()
	c, err := projectpolicy.Canonical("bitbucket", repo)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestDerivedProfileScopeIsNotAGate: the rule UO2's admission is
// (projectpolicy.DerivedProfileScope), member by member. A default profile's
// own list is the enrolment it was written with — the writer derived it from
// this machine's config — and it is a record, not a scope: the project's own
// allow_repos is what the profile admits through, which is what lets a
// repository enrolled since run on the project's shared jobs. Two rules of the
// node require a profile to write its own list, and for those the list is the
// operator's scope after all: a profile naming claude_accounts (D3) and one
// mounting the Bitbucket credential, whose list is what keeps what they carry
// contained. A profile the operator named is never a derived one.
func TestDerivedProfileScopeIsNotAGate(t *testing.T) {
	const list = "bitbucket/acme/sandbox"
	enrolled := "bitbucket/acme/other"
	held := map[string]projectpolicy.JobShape{
		// The derived list: what the profile admits through is the project's
		// own allow_repos.
		projectpolicy.DefaultJobShapeName: {},
		// A profile that names an account writes the repositories it serves
		// exactly, and every account it names must cover them (D3).
		"standard-b": {},
		// A profile that mounts the credential writes them exactly too: the
		// token's own block is what bounds it, never the project's list.
		"standard-c": {},
		// The operator's own profile, whatever it is named.
		"backends": {},
	}
	p := &projectpolicy.Policy{AllowRepos: []string{list, enrolled}, JobShapes: held}

	if ok, err := p.Admits(projectpolicy.DefaultJobShapeName, enrolled); err != nil || !ok {
		t.Errorf("the default profile admits %s = %v (%v), want true: a repository the project enrolled after the profile was written stays on a per-repository job for ever", enrolled, ok, err)
	}
	if got, err := p.JobShapeAllowRepos(projectpolicy.DefaultJobShapeName); err != nil || !slices.Equal(got, p.AllowRepos) {
		t.Errorf("JobShapeAllowRepos(default) = %v (%v), want the project's allow_repos %v: the shared job's own rows are derived from the list it answers", got, err, p.AllowRepos)
	}
	// D4190: no profile's own list gates, whatever it holds or names.
	for _, name := range []string{"standard-b", "standard-c", "backends"} {
		if ok, err := p.Admits(name, enrolled); err != nil || !ok {
			t.Errorf("profiles.%s admits %s = %v (%v), want true: a profile's own list no longer gates", name, enrolled, ok, err)
		}
		if got, err := p.JobShapeAllowRepos(name); err != nil || !slices.Equal(got, p.AllowRepos) {
			t.Errorf("JobShapeAllowRepos(%s) = %v (%v), want the project's allow_repos %v", name, got, err, p.AllowRepos)
		}
	}
}

// TestPublishKeepsTheProfileAndHoldsTheAdmissionToTheEnrolment: UO2's rule
// where both halves of it meet — the node a publish writes, and what that node
// admits. The config states a default profile with the list the release behind
// wrote it with, one entry short of the project's own allow_repos (the
// repository enrolled since): the node carries the file's list unchanged, so
// the document still says what the operator wrote and the managed scope
// guardrail still reads it, while the admission falls back to the project's
// list and admits the repository enrolled since. The update's door publishes
// the same node through the same build (policyNodeForPublish,
// TestUpdateStageAndTheExplicitDoorBuildTheSameNode).
func TestPublishKeepsTheProfileAndHoldsTheAdmissionToTheEnrolment(t *testing.T) {
	f := newProjectFixture(t, "")
	node := staleBudgetNode()
	node["allow_repos"] = []string{"github/acme/app", "github/acme/hand-added"}
	f.db.Set(projectpolicy.PathShared(), node)
	setConfig(t, f, func(s string) string {
		return s + "job_shapes:\n  " + projectpolicy.DefaultJobShapeName + ":\n" +
			"    provider: github\n    cpu: 2\n    memory: 8Gi\n    timeout_class: 6h\n" +
			"    allow_repos: [\"github/acme/app\"]\n"
	})
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish refused a config whose default profile names one repository: %v", err)
	}
	p := publishedPolicy(t, f)
	// The project's own allow_repos names acme/hand-added (staleBudgetNode, the
	// project's enrolled list of record) and the profile's derived list did not:
	// the fall-back to the project's list is the whole of UO2's admission.
	if !infra.SharedRepo(p, "github", "acme/hand-added") {
		t.Errorf("acme/hand-added is not admitted by the published node, so nothing runs its workflows on the project's shared job")
	}
}

// TestNothingToRetirePrintsNoLine: a plain update with nothing to retire says
// nothing about retirement on the screen (D4441).
func TestNothingToRetirePrintsNoLine(t *testing.T) {
	newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{enrolledRootsSibling}, proxy: true, forget: true})
	screen, errOut, err := executeScreen(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, screen, errOut)
	}
	if strings.Contains(screen+errOut, "Nothing to retire") {
		t.Errorf("a retirement with nothing to retire printed a line:\n%s%s", screen, errOut)
	}
}

// TestNothingToRetireShowsWithVerbose: -v brings the line back to the terminal.
func TestNothingToRetireShowsWithVerbose(t *testing.T) {
	newEnrolledRootsRig(t, enrolledRootsOpts{repos: []string{enrolledRootsSibling}, proxy: true, forget: true})
	screen, errOut, err := executeScreen(t, "aurora\n", "update", "-v")
	if err != nil {
		t.Fatalf("update -v: %v\n%s%s", err, screen, errOut)
	}
	if want := "Nothing to retire: " + enrolledRootsSibling; !strings.Contains(screen+errOut, want) {
		t.Errorf("update -v does not say %q:\n%s%s", want, screen, errOut)
	}
}
