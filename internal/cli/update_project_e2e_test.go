package cli

// update_project_e2e_test.go is PU2's acceptance (D3476, spec §Requirement 2):
// one `fugaro update`, run from a directory that is not a checkout, covers a
// three-repository project end to end — every repository's deployed jobs are
// moved onto the catalog entry the project's map now gives them, every stale
// catalog entry is submitted once, and the run names no `--repo` anywhere: the
// one command the user is told to run may not be one per repository.
//
// The list the run reads is the project's enrolled list, read through the
// installation's credentials service (I1, PU1), and the jobs it moves are the
// ones `reconcileRepoJobs` resolves per repository from the default branch the
// forge serves — no checkout of any of the three is on this machine, which is
// the whole point of running from an empty directory.
//
// The fixture is the converge rig's (an installation one release behind, with
// the credentials service's read mint and the forge stood in for), brought up
// as a three-repository project. The second half of the acceptance is NU3's
// machinery: a second update of the same project writes nothing but its own
// update lease, which the helpers in update_noop_e2e_test.go already count.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/task"
)

// The project's three repositories, all GitHub here so the one forge stands in
// for all three.
const (
	pu2App     = "acme/app"
	pu2Sandbox = "acme/sandbox"
	pu2Tools   = "acme/tools"
)

// pu2Repos is the project's three repositories, in the order the run lists
// them: what every assertion below walks.
var pu2Repos = []string{pu2App, pu2Sandbox, pu2Tools}

// pu2Node is the policy node this installation is one release behind with: the
// converge rig's, with no repository on the project's allow-list.
//
// The empty list is what makes the fixture the shape PU2 is about. A repository
// the project both admits and a shared profile names runs on the project's
// shared jobs and has no per-repository job of its own (M7, D2312), so
// `reconcileRepoJobs` has nothing to move for it; the acceptance is about three
// repositories whose jobs are their own, which is the state an installation is
// in before any of them is admitted to a shared profile.
func pu2Node() map[string]any {
	n := currentNode()
	n["allow_repos"] = []string{}
	return n
}

// pu2RepoYAML is one repository's default branch: the project's own file, with
// the one workflow whose job the run has to move. Every repository of the
// fixture holds it, so the run resolves the same workflow for each and the
// only difference between them is the map's entry.
const pu2RepoYAML = "version: 1\nproject: " + initProjectName + "\ngit: { provider: github }\n" +
	"workflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// pu2ConfigRepos is the project's `repos:` block as the run has to read it:
// three GitHub repositories, each with the workflow whose job the run moves.
// It replaces the block the converge rig writes (one Bitbucket sibling and one
// GitHub checkout), because a fixture with three code hosts would need three
// forges.
const pu2ConfigRepos = "repos:\n" +
	"  acme/app: { provider: github, base_branch: main, workflows: [web], github_app_id: \"12345\" }\n" +
	"  acme/sandbox: { provider: github, base_branch: main, workflows: [web], github_app_id: \"12345\" }\n" +
	"  acme/tools: { provider: github, base_branch: main, workflows: [web], github_app_id: \"12345\" }\n"

// pu2ConvergeRepos is the block the converge rig writes in its place.
const pu2ConvergeRepos = "repos:\n" +
	"  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }\n" +
	"  acme/app: { provider: github, workflows: [app, api], github_app_id: \"12345\" }\n"

// pu2Entry is one repository's catalog entry name: the entry the map gives it,
// and the one whose record the fixture leaves behind this release's epoch, so
// the run has to submit its rebuild.
func pu2Entry(repo string) string {
	return "pu2-" + strings.ReplaceAll(strings.TrimPrefix(repo, "acme/"), "/", "-") + "-web"
}

// pu2Image is an image of the project's shared registry, named for the entry it
// is built from: what a job's container runs, and what the map asks the run to
// move it onto.
func pu2Image(entry string) string {
	return "us-east5-docker.pkg.dev/proj-1234/" + gcp.SharedRegistryRepoID() + "/catalog-" + entry + ":latest"
}

// pu2ProjectUpdateRig is the fixture the acceptance runs on.
type pu2ProjectUpdateRig struct {
	*convergeRig
	// built is the entries the run submitted a rebuild of, in order, and the
	// lock guards it: the stage rebuilds four at a time.
	built *[]string
	mu    sync.Mutex
}

// newPU2ProjectUpdateRig builds the three-repository project: the converge rig
// (an installation one release behind, every fake the update's tests use) with
// the real enrolled reader, a forge serving each repository's default branch, a
// read mint the credentials service is stood in at, the three repositories in
// the project's config, and a catalog whose three entries each carry a stale
// record. It also stands the catalog rebuild in for a recorder, because a
// hermetic test has no Cloud Build account: what is asserted is which entries
// the run submits, and that each is submitted once.
func newPU2ProjectUpdateRig(t *testing.T) *pu2ProjectUpdateRig {
	t.Helper()
	r := newConvergeRigRaw(t, pu2Node(), pu2RepoYAML)
	stubEnrolledRepos(t, readEnrolledRepos)
	mint := startReadMintStandInTLS(t)
	setReviewReadIdentity(t)
	// The forge serves every repository's default branch: this is what the run
	// reads instead of a checkout, and no checkout of any of the three is on
	// this machine.
	forgeFiles := make(map[string]map[string]string, len(pu2Repos))
	for _, repo := range pu2Repos {
		forgeFiles[repo] = map[string]string{repofiles.YAML: pu2RepoYAML}
	}
	startEnrolledForgePaths(t, forgeFiles)
	pu2ProjectConfig(t, mint.url)
	// The installation has a credentials service (R22): the enrolled read mints
	// through it, and an update of an installation whose outputs carry none
	// clears the block the read needs.
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": map[string]any{"name": infra.CredentialsServiceName, "region": "us-east5", "url": mint.url},
	})}
	r.save(t)
	// Each repository's secrets are stored, as an installation that has run
	// once already holds them: the secrets stage reads every repository the
	// project lists, and one with none would leave the run needing its owner.
	for _, repo := range pu2Repos {
		for _, logical := range []string{"github-app-key", "claude-oauth-token"} {
			seedNamedRepoSecret(t, r.initRig, gitprov.KindGitHub, repo, logical)
		}
	}
	// The two surfaces a fresh hermetic project does not have and a converged
	// installation does: a Firestore database, and a run index whose summary the
	// history job has already written. Settled here, they are the surfaces a
	// repeat run neither rebuilds nor rewrites (NU3's fixture settles them the
	// same way).
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})
	// Each repository's web workflow already has a build record, so no run of
	// this fixture is offered a per-repository image build: what the acceptance
	// is about is the catalog's entries and the jobs, and a billable build per
	// repository on every run would be the fixture's own noise.
	for _, repo := range pu2Repos {
		pu2SeedWebRecord(t, r, repo)
	}
	// The catalog's three entries, one per repository, each with the record the
	// release before this one wrote: built FROM its own base image and stating
	// no epoch, which is what makes it stale (D3445).
	stubCatalogCredential(t)
	stubCatalogProviderState(t, fake.State{Files: map[string]string{
		"images/app.Dockerfile":     "FROM example.invalid/base\nRUN true\n",
		"images/sandbox.Dockerfile": "FROM example.invalid/base\nRUN true\n",
		"images/tools.Dockerfile":   "FROM example.invalid/base\nRUN true\n",
	}})
	for _, repo := range pu2Repos {
		putCatalogRecord(t, mustSlug(gitprov.KindGitHub, repo), pu2Entry(repo), releaseBehindBuild())
	}
	out := &pu2ProjectUpdateRig{convergeRig: r, built: &[]string{}}
	prev := catalogRebuild
	catalogRebuild = func(_ *cobra.Command, entry string, _ imageBuildOptions) error {
		out.mu.Lock()
		defer out.mu.Unlock()
		*out.built = append(*out.built, entry)
		// The build writes the entry's record, as the real one's record step
		// does: the next update reads a current entry and leaves it alone.
		putCatalogRecord(t, mustSlug(gitprov.KindGitHub, pu2RepoOfEntry(entry)), entry, thisReleaseBuild())
		return nil
	}
	t.Cleanup(func() { catalogRebuild = prev })
	return out
}

// pu2SeedWebRecord stores one repository's web-workflow build record in both
// places the fixture's runs read one from (putWorkflowRecordBoth): the mem
// bucket openRecordBucket serves, which is where the checkout stage's refresh
// reads it (image_refresh_rules.go's readRefreshRecord), and the runs bucket
// the storage fake serves, which is where infra.NeedsBuild asks whether a
// first build is owed.
//
// Its base_ref is THIS release's pin (pinnedBase), not the placeholder pin the
// stale-rig helpers spell: the refresh keeps an image whose record names the
// pin the run resolves (refreshVerdict's "current"), and a record naming any
// other digest is rebuilt — which is the state "this repository's web image
// was built, from the base this release deploys", i.e. a converged
// installation.
func pu2SeedWebRecord(t *testing.T, r *convergeRig, repo string) {
	t.Helper()
	slug, err := task.Slug(gitprov.KindGitHub, repo)
	if err != nil {
		t.Fatal(err)
	}
	key := imagecheck.RecordKey(slug, "web")
	body := `{"version":1,"fugaro_version":"` + convergeRelease + `","base_ref":"` + r.pinnedBase(config.BaseKind, convergeRelease) + `"}`
	records[key] = body
	r.gcs.Put(initRunsBucket, key, []byte(body))
}

// pu2RepoOfEntry is the repository the fixture builds each entry in: the entry
// name states it (pu2Entry), which is what the recorder needs to write the
// record under the right slug.
func pu2RepoOfEntry(entry string) string {
	for _, repo := range pu2Repos {
		if pu2Entry(repo) == entry {
			return repo
		}
	}
	return pu2App
}

// pu2ProjectConfig rewrites the project's config as the fixture needs it: the
// three repositories, the catalog whose entries the map assigns, and the
// credentials service the read mint is stood in at. It writes the copy under
// projects/, which is the file the run selects (localcfg's selection, step 3),
// and not the rig's own.
func pu2ProjectConfig(t *testing.T, url string) {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), pu2ConvergeRepos, pu2ConfigRepos, 1)
	if !strings.Contains(text, pu2ConfigRepos) {
		t.Fatalf("the fixture's config does not carry the repositories it replaces:\n%s", text)
	}
	text += pu2CatalogYAML() + "credentials_service: { url: " + url + " }\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// pu2CatalogYAML is the catalog and the map the fixture's project holds: one
// entry per repository, each built in that repository, and each repository's
// workflows given its own entry.
func pu2CatalogYAML() string {
	var b strings.Builder
	b.WriteString("image_catalog:\n  entries:\n")
	for _, repo := range pu2Repos {
		b.WriteString("    - name: " + pu2Entry(repo) + "\n")
		b.WriteString("      source: { kind: dockerfile, repo: " + repo + ", path: images/" +
			strings.TrimPrefix(strings.TrimSuffix(pu2Entry(repo), "-web"), "pu2-") + ".Dockerfile }\n")
	}
	b.WriteString("image_map:\n")
	for _, repo := range pu2Repos {
		b.WriteString("  " + repo + ": " + pu2Entry(repo) + "\n")
	}
	return b.String()
}

// TestOneUpdateCoversEveryRepository is the acceptance: three enrolled
// repositories, run from a directory that is not a checkout, and one
// `fugaro update` moves every repository's jobs onto the entry the map gives
// it, submits each stale catalog entry once, and names no `--repo`. A second
// update of the same project touches nothing but its own update lease.
//
// The red step is the first assertion: while the run leaves any repository's
// jobs where they were — iterating this machine's config and not the project's
// enrolled list, as `reconcileRepoJobs` did before PU1 — this test fails
// naming the repository it left.
func TestOneUpdateCoversEveryRepository(t *testing.T) {
	r := newPU2ProjectUpdateRig(t)
	// A directory that is not a checkout: there is no working tree for the run
	// to read a repository out of, so everything it does is a fact of the
	// project.
	t.Chdir(t.TempDir())

	fakeTerminal(t)
	isolateGateCredentials(t)
	useSelf(t)
	currentRelease(t)
	// A settling run first, as NU3's fixture settles: the run that converges an
	// installation built by a fixture leaves the installation root to stamp once
	// more (the base image pin moves its inputs), and the acceptance's "second
	// update" has to be a run over an installation nothing is left to do in.
	pu2Settle(t, r)
	// The world is then put back to the state the acceptance is about: every
	// repository's web job on an image the map no longer gives it — the state
	// the owner's installation was in when a plain update said "No changes" over
	// a job that was never checked — and every catalog entry stale again.
	pu2ResetWorld(t, r)
	moved := len(r.run.Patches())

	first, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("one update did not cover the project (exit %d):\n%s\n%s", ExitCode(err), first, errOut)
	}

	// Every repository's job moved, and the run says which and onto what.
	for _, repo := range pu2Repos {
		want := repo + " web: job image catalog-old-" + pu2Entry(repo) + ":latest -> catalog-" + pu2Entry(repo) + ":latest"
		if !strings.Contains(first, want) {
			t.Errorf("the update does not say %q: a repository of the project was left on the image the map no longer gives it\n%s", want, first)
		}
	}
	if n := len(r.run.Patches()) - moved; n != len(pu2Repos) {
		t.Errorf("the update moved %d job(s), want one per repository (%d): one update covers every repository of the project\n%s",
			n, len(pu2Repos), first)
	}
	// Each stale entry was submitted once, and no submission was left out: the
	// catalog's entries are the images the map's jobs run, so an entry nobody
	// built is a launch that dies at its first run.
	if got, want := pu2BuiltEntries(r), pu2EntryList(); !slices.Equal(got, want) {
		t.Errorf("the update submitted %v, want each stale entry once, %v", got, want)
	}
	// The one command is one command: nothing in the run's account asks the
	// person to run a per-repository update for the project's work.
	//
	// The per-repository root's own stale-config-copy note is the one thing
	// taken out by name, and it is not this acceptance's: this release still
	// keeps a root per repository (ground-rules UO2 retires them, and PU2 waits
	// on it), and that note is the root's alone. Any other line naming --repo
	// still fails here, so the day that note goes the assertion only tightens.
	if rest := strings.ReplaceAll(first, "note: "+jobConfigCopyStaleLine, ""); strings.Contains(rest, "--repo") {
		t.Errorf("the update names --repo, so the project still takes a command per repository:\n%s", rest)
	}

	// And a second update of the same project touches nothing but its own lease.
	pu2SecondUpdateTouchesNothing(t, r)
}

// pu2Settle runs the door once over the fixture and throws the result away, so
// that the runs the acceptance measures are over an installation that has
// nothing left to settle (NU3's settle).
//
// It files its log in a state directory of its own, and the one the acceptance
// runs in is put back behind it. A log is named after the command, the second
// it was opened and this process's pid (report.OpenLog), and the acceptance is
// the second `fugaro update` in this one process: in one state directory it
// lands in the same second as this run, finds the name taken, and files no log
// — and a run with no log prints the detail it would have filed on the terminal
// instead (detailOut), which is the long STALE line the acceptance's --repo
// assertion reads. This run's own output is thrown away, so it is the one that
// logs elsewhere.
func pu2Settle(t *testing.T, r *pu2ProjectUpdateRig) {
	t.Helper()
	home := os.Getenv("XDG_STATE_HOME")
	isolateState(t)
	if _, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the settling run stopped (exit %d):\n%s", ExitCode(err), errOut)
	}
	t.Setenv("XDG_STATE_HOME", home)
}

// pu2ResetWorld puts the fixture back to the state the acceptance is about:
// each repository's web job deployed on an old catalog image, each catalog
// entry's record the release behind this one, and the rebuild recorder empty.
func pu2ResetWorld(t *testing.T, r *pu2ProjectUpdateRig) {
	t.Helper()
	for _, repo := range pu2Repos {
		deployPU2Job(t, r.initRig, repo, pu2Image("old-"+pu2Entry(repo)))
		putCatalogRecord(t, mustSlug(gitprov.KindGitHub, repo), pu2Entry(repo), releaseBehindBuild())
	}
	r.mu.Lock()
	*r.built = nil
	r.mu.Unlock()
}

// pu2SecondUpdateTouchesNothing is NU3's acceptance over this fixture's
// project: a repeat update of a project that has just covered every repository
// makes no plan, no apply, no mutating Cloud Run admin call and no bucket or
// RTDB write other than its own update lease (D3464, NU3).
func pu2SecondUpdateTouchesNothing(t *testing.T, r *pu2ProjectUpdateRig) {
	t.Helper()
	before := readNoopWorld(t, r.convergeRig)
	surfaces := noopSurfaces(r.convergeRig)
	world := noopCounts(t, r.convergeRig)
	beforeBuilt := len(*r.built)

	out, errOut, err := repeatUpdate(t, r.convergeRig)
	if err != nil {
		t.Fatalf("the second update stopped (exit %d), so a repeat update of the project is not a no-op:\n%s\n%s", ExitCode(err), out, errOut)
	}
	after := noopCounts(t, r.convergeRig)
	if n := after.applies - world.applies; n != 0 {
		t.Errorf("the second update applied %d root(s); want none: there is nothing left to change\n%s", n, out)
	}
	if n := after.builds - world.builds; n != 0 {
		t.Errorf("the second update submitted %d job image build(s); want none\n%s", n, out)
	}
	if n := len(*r.built) - beforeBuilt; n != 0 {
		t.Errorf("the second update rebuilt %d catalog image(s); want none: every entry's record is this release's now\n%s", n, out)
	}
	planned := after.roots[len(world.roots):]
	if len(planned) != 0 {
		t.Errorf("the second update planned %v; want none: a root whose inputs did not move is not planned (D3464, NU2)\n%s", planned, out)
	}
	noopMutatedNoRunAdmin(t, surfaces, out)
	if leases := noopWritesOnlyTheLease(t, surfaces, out); leases == 0 {
		t.Errorf("the second update's request log holds no update lease: a run takes the project's lease whether or not it finds work (UP1b)\n%s", out)
	}
	noopWorldSame(t, before, readNoopWorld(t, r.convergeRig))
}

// pu2BuiltEntries is the entries the run submitted, in the order it recorded
// them, taken under the recorder's lock.
func pu2BuiltEntries(r *pu2ProjectUpdateRig) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(*r.built)
	slices.Sort(out)
	return out
}

// pu2EntryList is the three entries the fixture's catalog holds, sorted as
// pu2BuiltEntries answers.
func pu2EntryList() []string {
	out := make([]string, 0, len(pu2Repos))
	for _, repo := range pu2Repos {
		out = append(out, pu2Entry(repo))
	}
	slices.Sort(out)
	return out
}

// deployPU2Job deploys one repository's web job on image, owned by the labels
// the run resolves for it: the state the owner's installation was in when the
// map named one entry and the job ran another.
func deployPU2Job(t *testing.T, r *initRig, repo, image string) {
	t.Helper()
	slug, label := checkJobOwner(t, gitprov.KindGitHub, repo)
	r.run.SetJob(gcp.JobName(slug, "web"), map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web",
	}, image)
}
