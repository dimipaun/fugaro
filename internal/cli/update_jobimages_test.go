package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/task"
)

// R1's own claim, through the launch: a project that holds a GitHub and a
// Bitbucket acme/app, each mapped to a different entry, gives each launch its
// own key (D3370). The project still holds the legacy image_map too — the state
// an installation is in until `fugaro update` rewrites it — and repo_images wins
// per member (R2), so the Bitbucket launch is answered by the Bitbucket key
// rather than by the bare name the old member maps.
//
// Mutation (read the map by bare name, as before L11): the Bitbucket launch
// reads the GitHub key's entry, so the first row is left silent about a job the
// project does give this repository, and the second admits one it does not.
func TestLaunchImageByProvider(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deployed string
		speaks   bool
	}{
		{"the Bitbucket key's entry", "sandbox-svc", true},
		{"the GitHub key's entry", "sandbox-web", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			launchOutsideAnyCheckout(t)
			// This machine's acme/app is the Bitbucket repository the launch is
			// for: the provider the map is read under comes from the local
			// config's own entry.
			f.rewriteConfig(t, "  acme/app: { provider: github,", "  acme/app: { provider: bitbucket,")
			f.appendConfig(t, twoEntryCatalogYAML)
			f.appendConfig(t, "image_map:\n  acme/app: sandbox-web\n")
			f.appendConfig(t, "repo_images:\n  bitbucket/acme/app: sandbox-svc\n")
			env := fileEnv(t, f)
			env.be = &mappedJob{codec: backend.CloudRunCodec(), image: catalogImageOf(tc.deployed)}
			slug, err := task.Slug("bitbucket", "acme/app")
			if err != nil {
				t.Fatal(err)
			}
			spec := &task.Spec{Version: 1, RunID: "20261126-100000-a1b2", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
			entry, speaks, _, err := deployedCatalogEntry(context.Background(), env, slug, spec)
			if err != nil {
				t.Fatalf("the launch was refused: %v", err)
			}
			if entry.Name != tc.deployed {
				t.Fatalf("the launch reads the deployed image as entry %q, want %q", entry.Name, tc.deployed)
			}
			if speaks != tc.speaks {
				t.Errorf("the launch of the Bitbucket acme/app speaks for the job = %v, want %v: repo_images gives bitbucket/acme/app the entry sandbox-svc", speaks, tc.speaks)
			}
		})
	}
}

// The owner's report of 2026-11-24, as the test that pins it: the project's
// map names a repository's workflows one catalog entry, its deployed job runs
// another entry's image, and a plain `fugaro update` moves the job — no
// checkout of that repository, no `fugaro update --repo`, no second command.
//
// The map is changed between the fixture's two entries and the job is deployed
// on the first, which is the state the owner's installation was in when the
// update before this one said "No changes" about a job that was never checked
// at all.
func TestUpdateMovesARepositoryJobToTheMappedEntry(t *testing.T) {
	r := newInitRig(t)
	installRepoJobImages(t, r, "sandbox-web-gh")
	e := repoJobImagesEngine(t, r)
	slug, label := checkJobOwner(t, "bitbucket", "acme/sandbox")
	job := gcp.JobName(slug, "web")
	r.run.SetJob(job, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web"}, oldEntryImage)
	useRepoFilesProvider(t, "acme/sandbox", repoFilesYAML)

	e.reconcileRepoJobs(t.Context())

	if n := len(r.run.Patches()); n != 1 {
		t.Fatalf("%d patches, want the job's image moved\n%s", n, e.r.w.(*syncBuf).String())
	}
	if got := e.r.w.(*syncBuf).String(); !strings.Contains(got, "acme/sandbox web: job image catalog-sandbox-web:latest -> catalog-sandbox-web-gh:latest") {
		t.Errorf("the run does not say which job moved and onto what:\n%s", got)
	}
}

// And the other direction, so the test above cannot pass on a step that moves
// every job it can see: a job already running the entry the map names is left
// alone, and the run says nothing about it — the plain update of a project
// whose map nobody changed writes nothing and prints no line.
func TestUpdateLeavesAJobRunningTheMappedEntry(t *testing.T) {
	r := newInitRig(t)
	installRepoJobImages(t, r, "sandbox-web-gh")
	e := repoJobImagesEngine(t, r)
	slug, label := checkJobOwner(t, "bitbucket", "acme/sandbox")
	r.run.SetJob(gcp.JobName(slug, "web"), map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web"}, newEntryImage)
	useRepoFilesProvider(t, "acme/sandbox", repoFilesYAML)

	e.reconcileRepoJobs(t.Context())

	if n := len(r.run.Patches()); n != 0 {
		t.Fatalf("%d patches, want none: the job already runs the entry the map names", n)
	}
	if got := e.r.w.(*syncBuf).String(); strings.Contains(got, "job image") {
		t.Errorf("a job that needed no move was reported as one:\n%s", got)
	}
}

// The door's own rule: this is the upgrade's step and the converge's tail, so
// a `fugaro setup` that has just created an installation — and a run that
// applies nothing (--plan-only) — moves no job. The fixture is the first
// test's, which fails without this guard.
func TestUpdateMovesNoJobOutsideItsOwnDoor(t *testing.T) {
	for _, o := range []*initOptions{{door: setupDoor.name}, {door: updateDoor.name, planOnly: true}} {
		r := newInitRig(t)
		installRepoJobImages(t, r, "sandbox-web-gh")
		e := repoJobImagesEngine(t, r, o)
		slug, label := checkJobOwner(t, "bitbucket", "acme/sandbox")
		r.run.SetJob(gcp.JobName(slug, "web"), map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web"}, oldEntryImage)
		useRepoFilesProvider(t, "acme/sandbox", repoFilesYAML)

		e.reconcileRepoJobs(t.Context())

		if n := len(r.run.Patches()); n != 0 {
			t.Errorf("%s: %d patches, want none", o.doorName(), n)
		}
	}
}

// A repository whose job runs an image that is not a workflow's, and the
// workflow the map names: the job the step reads carries the entry it was
// deployed on, named as the owner's did.
var (
	oldEntryImage = "us-east5-docker.pkg.dev/proj-1234/" + gcp.SharedRegistryRepoID() + "/catalog-sandbox-web:latest"
	newEntryImage = "us-east5-docker.pkg.dev/proj-1234/" + gcp.SharedRegistryRepoID() + "/catalog-sandbox-web-gh:latest"
)

// repoFilesYAML is the repository's own default-branch fugaro.yaml, as the
// step reads it through the provider: no checkout anywhere.
const repoFilesYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// installRepoJobImages gives the fixture's project a catalog of the two
// entries and a map naming the one the test says: mapped is the entry
// acme/sandbox's web workflow resolves to, which is what the step must move
// the job onto.
//
// It also publishes the credentials service, because that is the step's read
// path: the enrolled list is read through the service's mint (D3343), and a
// project that publishes no service has none at all, so the step leaves
// (jobRepos) and no test here would exercise anything.
func installRepoJobImages(t *testing.T, r *initRig, mapped string) {
	t.Helper()
	// The credentials service goes first: a test that names a second mapped
	// repository appends its line after this block, and the map has to be the
	// last key of it for that line to land inside the map.
	r.appendConfig(t, "credentials_service: { url: "+jobImagesCredentialsServiceURL+" }\n"+
		`image_catalog:
  entries:
    - name: sandbox-web
      tags: [web]
      source: { kind: inline, inline: "FROM scratch\n" }
    - name: sandbox-web-gh
      tags: [web]
      source: { kind: inline, inline: "FROM scratch\n" }
image_map:
  acme/sandbox: `+mapped+"\n")
}

// jobImagesCredentialsServiceURL stands in for the installation's credentials
// service address. It is what the step's enrolled read is minted by, and no
// test reaches a host with it: the mint is the opener a test stubs.
const jobImagesCredentialsServiceURL = "https://fugaro-credentials-abc123-ue.a.run.app"

// repoJobImagesEngine is the engine the step runs in: the update door's, with
// the installation's outputs the converge has read by the time the step runs,
// which is what a spec is built from.
func repoJobImagesEngine(t *testing.T, r *initRig, o ...*initOptions) *initEngine {
	t.Helper()
	opts := &initOptions{door: updateDoor.name}
	if len(o) > 0 {
		opts = o[0]
	}
	e := rigEngine(t, r, opts)
	e.r.res.Outputs = &infra.InstallationOutputs{
		ProjectName: initProjectName, RunsBucket: initRunsBucket,
		RegistryHost: "us-east5-docker.pkg.dev/proj-1234", LogView: initLogView,
	}
	return e
}

// useRepoFilesProvider hands the step a git provider that answers without a
// network: one repository, whose default branch holds yaml.
//
// Both reads the step can make are answered with that repository — the enrolled
// list through the credentials service's mint (enrolledReadOpener), and this
// machine's own provider (openRepoJobFiles) — so a test pins one repository
// whichever path the session takes, and the step never reaches a host.
func useRepoFilesProvider(t *testing.T, repo, yaml string) {
	t.Helper()
	p := &fake.Provider{Repo: repo, State: fake.State{Files: map[string]string{"fugaro.yaml": yaml}}}
	old := openRepoJobFiles
	openRepoJobFiles = func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", gitprov.Static(p), nil
	}
	t.Cleanup(func() { openRepoJobFiles = old })
	useEnrolledJobProviders(t, nil, map[string]string{repo: yaml})
}

// useEnrolledJobProviders answers the enrolled read with the repositories a
// test means the step to see: every admit in admits, and every entry of yamls,
// each read through the credentials service's mint (enrolledReadOpener) rather
// than this machine's provider. A repository the test did not name is not
// opened at all, so a step that read one it should not have fails here.
func useEnrolledJobProviders(t *testing.T, admits []string, yamls map[string]string) {
	t.Helper()
	oldAdmits, oldOpen := enrolledAdmits, enrolledReadOpener
	enrolledAdmits = func(context.Context, enrolledIn) []string { return admits }
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		return func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
			yaml, ok := yamls[repo]
			if !ok {
				return nil, nil, fmt.Errorf("this test pins no provider for %s", repo)
			}
			return held(repo, nil, yaml), nil, nil
		}
	}
	t.Cleanup(func() { enrolledAdmits, enrolledReadOpener = oldAdmits, oldOpen })
}

// deployRepoJobImage deploys repository's web job on image, owned by the labels
// the step resolves for it: the state the owner's installation was in when the
// map named one entry and the job ran another.
func deployRepoJobImage(t *testing.T, r *initRig, repo, image string) {
	t.Helper()
	slug, label := checkJobOwner(t, "bitbucket", repo)
	r.run.SetJob(gcp.JobName(slug, "web"), map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web"}, image)
}

// The same case as TestUpdateMovesARepositoryJobToTheMappedEntry, driven the
// way the owner met it: one plain `fugaro update`, at a terminal, with no
// --repo and no second command. The step's own test above says what it does;
// this one says that a converge reaches it — the tail hook is wired into the
// loop, the door and the session guards let it through, and the job moves
// before the command ends.
func TestAPlainUpdateMovesARepositoryJobToTheMappedEntry(t *testing.T) {
	r := newInitRig(t)
	// A managed project's steps file an audit record naming the account the
	// run is running as (D1014), and this rig's default is a managed
	// installation (newInitRig): the account is answered by the test.
	isolateGateCredentials(t)
	r.stateBucket()
	installRepoJobImages(t, r, "sandbox-web-gh")
	// The installation's own record carries the credentials service, which is
	// what an installation `fugaro update` has converged holds: the run writes
	// the local config's block FROM these outputs (init.go's writeConfig), so a
	// rig that answers none converges a config with no service -- and, this
	// step's read being the service's mint (D3343), no read path for the job.
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
	})}
	r.save(t)
	slug, label := checkJobOwner(t, "bitbucket", "acme/sandbox")
	r.run.SetJob(gcp.JobName(slug, "web"), map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web"}, oldEntryImage)
	useRepoFilesProvider(t, "acme/sandbox", repoFilesYAML)
	fakeTerminal(t)

	out, err := updateRun(t, r, "update")
	if err != nil {
		t.Fatalf("a plain update failed: %v\n%s", err, out)
	}
	if n := len(r.run.Patches()); n != 1 {
		t.Fatalf("%d patches, want the job's image moved\n%s", n, out)
	}
	if !strings.Contains(out, "acme/sandbox web: job image catalog-sandbox-web:latest -> catalog-sandbox-web-gh:latest") {
		t.Errorf("the update does not say which job moved and onto what:\n%s", out)
	}
}

// PU1's first claim: the list this step iterates is the project's enrolled
// list and not this machine's config, so a repository the local config does
// not name -- one the published allow-list admits -- has its job checked and
// moved too (F8, spec §Requirement 2).
//
// Mutation (keep iterating lc.Repos): the admitted repository's job is never
// looked at, and the run leaves it on the entry the map no longer gives it.
func TestJobMovesCoverEnrolledRepos(t *testing.T) {
	r := newInitRig(t)
	installRepoJobImages(t, r, "sandbox-web-gh")
	// A second repository the project admits and this machine's config does not
	// list: the map names it the same entry.
	r.appendConfig(t, "  acme/other: sandbox-web-gh\n")
	e := repoJobImagesEngine(t, r)
	deployRepoJobImage(t, r, "acme/sandbox", oldEntryImage)
	deployRepoJobImage(t, r, "acme/other", oldEntryImage)
	useEnrolledJobProviders(t, []string{"bitbucket/acme/other"}, map[string]string{
		"acme/sandbox": repoFilesYAML,
		"acme/other":   repoFilesYAML,
	})

	e.reconcileRepoJobs(t.Context())

	if n := len(r.run.Patches()); n != 2 {
		t.Fatalf("%d patches, want both repositories' jobs moved: the list is the project's, not this machine's config\n%s", n, e.r.w.(*syncBuf).String())
	}
	for _, repo := range []string{"acme/sandbox", "acme/other"} {
		want := repo + " web: job image catalog-sandbox-web:latest -> catalog-sandbox-web-gh:latest"
		if got := e.r.w.(*syncBuf).String(); !strings.Contains(got, want) {
			t.Errorf("the run does not say %q:\n%s", want, got)
		}
	}
}

// And the credential every one of those reads is made with: the installation's
// credentials service's mint and never the environment's provider, so no App
// key and no token of the operator's reaches a repository nobody could read
// without one (D3343, R1).
//
// Mutation (keep openRepoJobFiles = OpenProvider): the step opens the
// repositories with whatever credential the machine's environment holds.
func TestJobMovesReadThroughService(t *testing.T) {
	r := newInitRig(t)
	installRepoJobImages(t, r, "sandbox-web-gh")
	e := repoJobImagesEngine(t, r)
	deployRepoJobImage(t, r, "acme/sandbox", oldEntryImage)

	minted := 0
	oldAdmits, oldOpen := enrolledAdmits, enrolledReadOpener
	enrolledAdmits = func(context.Context, enrolledIn) []string { return nil }
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		return func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
			minted++
			return held(repo, nil, repoFilesYAML), nil, nil
		}
	}
	t.Cleanup(func() { enrolledAdmits, enrolledReadOpener = oldAdmits, oldOpen })

	checkout := false
	oldFiles := openRepoJobFiles
	openRepoJobFiles = func([]string, func(string)) (string, gitprov.Opener, error) {
		checkout = true
		return "", nil, nil
	}
	t.Cleanup(func() { openRepoJobFiles = oldFiles })

	e.reconcileRepoJobs(t.Context())

	if checkout {
		t.Error("the step opened a repository with the environment's provider: every enrolled read is the credentials service's mint (D3343)")
	}
	if minted == 0 {
		t.Error("the step read no repository through the credentials service's mint")
	}
	if n := len(r.run.Patches()); n != 1 {
		t.Fatalf("%d patches, want the job moved\n%s", n, e.r.w.(*syncBuf).String())
	}
}

// The guard this step has always had, unchanged: a coding agent's session
// outside the managed gate reads nothing and moves nothing, because what this
// step does is a cloud write and such a session "changes nothing outside this
// machine".
//
// Mutation (drop the guard): an agent's session reads the project's
// repositories and moves its jobs.
func TestJobMovesAgentGuardUnchanged(t *testing.T) {
	r := newInitRig(t)
	installRepoJobImages(t, r, "sandbox-web-gh")
	e := repoJobImagesEngine(t, r)
	deployRepoJobImage(t, r, "acme/sandbox", oldEntryImage)
	t.Setenv("CLAUDECODE", "1") // a coding agent's session, and no gate

	reads := 0
	stubEnrolledRead(t, nil, func(*cloudEnv) gitprov.Opener {
		reads++
		return func(context.Context, string, string) (gitprov.Provider, []string, error) {
			return nil, nil, fmt.Errorf("the step read a repository in a coding agent's session")
		}
	})

	e.reconcileRepoJobs(t.Context())

	if n := len(r.run.Patches()); n != 0 {
		t.Errorf("%d patches, want none: a coding agent's session writes nothing outside this machine", n)
	}
	if reads != 0 {
		t.Errorf("the step read the project's repositories in a coding agent's session: %d reads", reads)
	}
}

// And the exception, which is why the guard alone is not the whole rule: in a
// coding agent's session UNDER the managed gate the service's read mint is
// refused (D3352) and the enrolled read answers nothing, so the step keeps this
// machine's own config and the provider its environment holds, and the job
// moves (F38).
//
// Mutation (take the enrolled path in a gated session too): every repository
// reads as unread, and a gated update moves no job at all.
func TestGatedJobMovesStillRun(t *testing.T) {
	r := newInitRig(t)
	installRepoJobImages(t, r, "sandbox-web-gh")
	e := repoJobImagesEngine(t, r)
	deployRepoJobImage(t, r, "acme/sandbox", oldEntryImage)
	t.Setenv("CLAUDECODE", "1")
	e.r.gate = &initGate{managed: true}
	useRepoFilesProvider(t, "acme/sandbox", repoFilesYAML)

	e.reconcileRepoJobs(t.Context())

	if n := len(r.run.Patches()); n != 1 {
		t.Fatalf("%d patches, want the job moved: a gated job move does not stop\n%s", n, e.r.w.(*syncBuf).String())
	}
}
