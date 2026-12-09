package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// M2 (D2303): `fugaro update` retires the WHOLE root of a repository a
// deployed profile admits — the migration itself. A repository that ran on its
// own jobs in the release behind keeps them until this update takes them apart:
// the state removal, the destroy plan behind the confirmation the update asks,
// the apply, and the API delete of the jobs no apply can finish.
//
// The addresses of that root, in the spelling the module tree writes them
// (deploy/terraform/gcp/roots/repo/main.tf:28, modules/repo/check.tf:20,
// modules/repo/workflows.tf:15).
const (
	sharedWorkflowJobAddr = `module.repo.module.workflow["app"].google_cloud_run_v2_job.this[0]`
	sharedJobSaAddr       = `module.repo.module.workflow["app"].google_service_account.job`
	sharedCheckJobAddr    = `module.repo.google_cloud_run_v2_job.check[0]`
	// The build account and the registry have two spellings, and the whole
	// update is between them: the state the release behind wrote names them
	// un-counted, IM3's count moved that object to [0] with the module's own
	// moved blocks, and so every plan of that state -- a whole root's destroy
	// plan included -- spells it the counted way. The rig's state is the
	// release behind's and its scripted plan is Terraform's answer to it.
	sharedBuildSaAddr       = `module.repo.google_service_account.build[0]`
	sharedRegistryAddr      = `module.repo.google_artifact_registry_repository.images[0]`
	sharedBuildSaStateAddr  = `module.repo.google_service_account.build`
	sharedRegistryStateAddr = `module.repo.google_artifact_registry_repository.images`
	sharedSecretAddr        = `module.repo.google_secret_manager_secret.this["claude-oauth-token"]`

	sharedWorkflowJobName = "fugaro-acme-sandbox-app"
	sharedCheckJobName    = "fugarochk-acme-sandbox"
	sharedOAuthName       = "claude-oauth-token"
	sharedRegion          = "us-east5"
)

// sharedRetireOpts are the rig's knobs: each one is a fact of the world the
// retirement is judged in, never a switch inside the program.
type sharedRetireOpts struct {
	// proxy is whether the published node forwards this repository's Bitbucket
	// token. False is M2's second structural fact missing: the repository has
	// no shared job that can clone it.
	proxy bool
	// nodeVersion is the version the published node states.
	nodeVersion int
	// noState is a repository with no state object of its own: the repository
	// that was never applied has no root to retire.
	noState bool
	// runningOn is a job an execution is still executing on: deleting it would
	// kill a person's run.
	runningOn string
	// emptyState is a root whose state object is there and manages nothing:
	// what a first shared run that stopped between its destroy and its forget
	// leaves behind.
	emptyState bool
	// unprotected is a state whose jobs say deletion_protection = false: the
	// plan deletes them and no API delete is owed.
	unprotected bool
	// forget is a versioned state bucket, so the emptied state object goes and
	// the repository is left the way one that was never applied is.
	forget bool
	// noTree is a workdir that holds no copy of the repository root the release
	// behind wrote there: an installation that skipped that release, so the root
	// it still has in its state is one this machine cannot take apart (D3457).
	noTree bool
}

// sharedRetireRig is the world M2 is about: an installation that publishes a
// policy node admitting this repository on a shared job, whose repository has
// the whole root of the release behind it in its own state.
type sharedRetireRig struct {
	*initRig
	db    *gcpfake.RTDB
	slug  string
	label string
}

func newSharedRetireRig(t *testing.T, o sharedRetireOpts) *sharedRetireRig {
	t.Helper()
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
	canonical := proxiedRepoCanonical(t)
	publishMigratedNode(t, db, o.nodeVersion, o.proxy, canonical)

	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case o.emptyState:
		writeRepoStateObject(t, r, slug, emptyStateDoc)
	case !o.noState:
		writeRepoStateObject(t, r, slug, sharedRootStateDoc(t, o))
	}
	// The tree the release behind wrote into this repository's workdir: UO6's
	// retirement opens that copy and never one of its own. A repository with no
	// state of its own (noState) is a machine that never ran that release, and
	// its workdir stays as empty as this one.
	if !o.noState && !o.noTree {
		seedRepoRootWorkdir(t, slug, repoRootTreeFiles())
	}
	if o.forget {
		// The bucket a fugaro installation creates keeps noncurrent versions,
		// which is what lets the emptied state object go at all
		// (infra.StateBucketVersioned, forgetRetiredRoot).
		r.gcs.SetVersioning(initStateBucket, true)
	}

	// Both of the repository root's reads, scripted apart: "show -json" with no
	// plan file is the state the retirement reads, and "show" is the plan.
	doc := sharedRootStateDoc(t, o)
	if o.emptyState {
		doc = emptyStateDoc
	}
	state := map[string]any{"stdout": doc}
	if o.forget {
		// The second read is forgetRetiredRoot's, after the apply: the state of
		// a root whose every address is gone.
		r.script["show -json@repo"] = []map[string]any{state, {"stdout": emptyStateDoc}}
	} else {
		r.script["show -json@repo"] = state
	}
	r.script["show@repo"] = map[string]any{"stdout": sharedDestroyPlan(t)}
	r.script["plan"] = map[string]any{"exit": 2} // the destroy plan changes something
	r.save(t)

	// The cloud the repository's jobs are in: the API delete looks them up by
	// the labels the module writes (modules/repo/check.tf:22-26,
	// modules/workflow/job.tf).
	r.run.SetJob(sharedWorkflowJobName, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "app",
	}, "us-east5-docker.pkg.dev/proj-1234/fugaro/acme-sandbox-app:1")
	r.run.SetJob(sharedCheckJobName, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelRole: gcp.RoleCheck,
	}, "us-east5-docker.pkg.dev/proj-1234/fugaro/acme-sandbox-check:1")
	if o.runningOn != "" {
		r.run.Start(o.runningOn)
	}

	t.Chdir(sharedRepoCheckout(t))
	return &sharedRetireRig{initRig: r, db: db, slug: slug, label: label}
}

// emptyStateDoc is a state object that manages nothing: the shape
// forgetRetiredRoot reads after the apply.
const emptyStateDoc = `{"format_version":"1.0","values":{"root_module":{"resources":[]}}}`

// publishMigratedNode is the published node of a project whose shared jobs
// serve this repository: the rules marker, the profile that admits it (M6),
// and — where the installation forwards the token — the bitbucket_token block
// with proxy: true (G15). One node carries both, which is the whole of what
// the retirement's precondition reads.
func publishMigratedNode(t *testing.T, db *gcpfake.RTDB, version int, proxy bool, repos ...string) {
	t.Helper()
	node := map[string]any{
		"version":     version,
		"allow_repos": repos,
		"profiles": map[string]any{
			projectpolicy.DefaultProfileName: map[string]any{
				"provider": "bitbucket", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
				"allow_repos": repos,
			},
		},
	}
	if proxy {
		node["bitbucket_token"] = map[string]any{"allow_repos": repos, "proxy": true}
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), node)
}

// noProjectLayer points findLayer's bucket at a directory of this test's own:
// the rig's local config computes a gs:// runs bucket, which TestMain leaves
// panicking rather than reaching storage.googleapis.com, and this installation
// has published no layer (the bucket is empty, so none applies). The
// same seam repoBuildRig uses for its layer fixture.
func noProjectLayer(t *testing.T) {
	t.Helper()
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	dir := t.TempDir()
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+dir)
	}
}

// writeRepoStateObject puts the repository's own state in the installation's
// state bucket, where RepoStateObjects finds it: the object a migrated
// repository has and a repository that was never applied has not.
func writeRepoStateObject(t *testing.T, r *initRig, slug, doc string) {
	t.Helper()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.RepoStatePrefix(slug)+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// sharedRootStateDoc is the repository root's state as the release behind it
// wrote it: the variant's job and its own account, the repository's build
// account and registry, the check job, and the OAuth container no workflow
// mounts any more.
func sharedRootStateDoc(t *testing.T, o sharedRetireOpts) string {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	protection := !o.unprotected
	workflow := []any{
		map[string]any{"address": sharedJobSaAddr, "mode": "managed", "type": "google_service_account",
			"name": "job", "values": map[string]any{"account_id": sharedWorkflowJobName}},
		map[string]any{"address": sharedWorkflowJobAddr, "mode": "managed", "type": "google_cloud_run_v2_job",
			"name": "this", "values": map[string]any{
				"name": sharedWorkflowJobName, "location": sharedRegion, "deletion_protection": protection}},
	}
	repo := []any{
		map[string]any{"address": sharedBuildSaStateAddr, "mode": "managed", "type": "google_service_account",
			"name": "build", "values": map[string]any{"account_id": "fugaro-build"}},
		map[string]any{"address": sharedRegistryStateAddr, "mode": "managed", "type": "google_artifact_registry_repository",
			"name": "images", "values": map[string]any{"repository_id": "acme-sandbox"}},
		map[string]any{"address": sharedSecretAddr, "mode": "managed", "type": "google_secret_manager_secret",
			"name": "this", "values": map[string]any{"secret_id": gcp.SecretID(slug, sharedOAuthName)}},
		map[string]any{"address": sharedCheckJobAddr, "mode": "managed", "type": "google_cloud_run_v2_job",
			"name": "check", "values": map[string]any{
				"name": sharedCheckJobName, "location": sharedRegion, "deletion_protection": protection}},
	}
	return stateDoc(t, repo, workflow)
}

// stateDoc is one state document with the repository's own resources under
// module.repo and the variant's under module.repo.module.workflow["app"].
func stateDoc(t *testing.T, repo, workflow []any) string {
	t.Helper()
	doc := map[string]any{
		"format_version": "1.0",
		"values": map[string]any{"root_module": map[string]any{
			"resources": []any{},
			"child_modules": []any{map[string]any{
				"address":   "module.repo",
				"resources": repo,
				"child_modules": []any{map[string]any{
					"address": `module.repo.module.workflow["app"]`, "resources": workflow,
				}},
			}},
		}},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// sharedDestroyPlan is the plan a whole root's retirement makes: the
// destruction of what the state still manages after the removal — the
// registry, the build account and the variant's own account. The jobs and the
// container are not here: the jobs are out of the state by then (the API
// delete finishes them) and the container is Kept.
func sharedDestroyPlan(t *testing.T) string {
	t.Helper()
	return planJSON(t,
		retireChange(sharedRegistryAddr, "google_artifact_registry_repository", "delete"),
		retireChange(sharedBuildSaAddr, "google_service_account", "delete"),
		retireChange(sharedJobSaAddr, "google_service_account", "delete"),
	)
}

// update drives the program's own door in the repository's checkout.
func (r *sharedRetireRig) update(t *testing.T) (string, error) {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update", "--repo")
	return out + errOut, err
}

// updateReadOnly is the same door with --plan-only: it writes the workdir, reads
// the state and prints the summary, and retires nothing — the one run that can
// tell a workdir's own file from what the binary ships.
func (r *sharedRetireRig) updateReadOnly(t *testing.T) (string, error) {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
	return out + errOut, err
}

// guardlessRegistryTF is the repository module's registry as the release
// behind ground-rules DG3 wrote it: no lifecycle.prevent_destroy, so the
// destroy plan of a whole root's retirement can write its delete.
const guardlessRegistryTF = `resource "google_artifact_registry_repository" "images" {
  count = var.registry ? 1 : 0
}
`

// repoRootTreeFiles is what the repository root's tree has to carry for a rig
// whose terraform is scripted: the root terraform runs in, and the module file
// the retirement reads and lifts a guard out of.
func repoRootTreeFiles() map[string]string {
	return map[string]string{
		filepath.Join("roots", "repo", "main.tf"):       "# the repository root of the release behind\n",
		filepath.Join("modules", "repo", "registry.tf"): guardlessRegistryTF,
	}
}

// seedRepoRootWorkdir writes the tree the release behind left in the
// repository's own workdir. Ground-rules UO6 deleted gcp/roots/repo and
// gcp/modules/repo from the binary, so the retirement of a root that release
// applied opens the copy it wrote there (infra.ReuseWorkdir) instead of one
// this binary would rebuild — and a workdir with no copy is a machine that
// never ran that release, which retires nothing and says so (D3457).
func seedRepoRootWorkdir(t *testing.T, slug string, files map[string]string) {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	seedRepoRootTree(t, wd, files)
}

// seedRepoRootTree writes the release behind's tree into the workdir dir.
func seedRepoRootTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, "gcp", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// repoRootFixtureTerraform is a terraform over a workdir holding the tree the
// release behind left for a repository root: ground-rules UO6 deleted
// gcp/roots/repo from the binary, so a rig that reaches the root opens that
// copy (repoRootTerraform, infra.ReuseWorkdir) rather than one this binary
// would rebuild.
func repoRootFixtureTerraform(t *testing.T, r *initRun, dir string) (*infra.Workdir, *tf.TF) {
	t.Helper()
	seedRepoRootTree(t, dir, repoRootTreeFiles())
	wd, tfr, err := r.repoRootTerraform("terraform", dir)
	if err != nil {
		t.Fatal(err)
	}
	return wd, tfr
}

// workdirFile is a path under the repository root's own workdir: the tree the
// release behind wrote there, which no run of this binary rebuilds.
func (r *sharedRetireRig) workdirFile(t *testing.T, name string) string {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, r.slug)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(wd, "gcp", name)
}

// registryTF is the workdir's copy of the repository module's registry: the
// file the retirement's destroy plan reads, and the one the release behind
// wrote there.
func (r *sharedRetireRig) registryTF(t *testing.T) string {
	t.Helper()
	return r.workdirFile(t, filepath.Join("modules", "repo", "registry.tf"))
}

// stateObjects is what the installation's state bucket holds under this
// repository's prefix: the root that is still there, and nothing once the
// retirement has forgotten it.
func (r *sharedRetireRig) stateObjects(t *testing.T) []string {
	t.Helper()
	names, err := infra.RepoStateObjects(t.Context(), retireClients(t, r.initRig), initStateBucket, r.slug)
	if err != nil {
		t.Fatalf("listing the repository's state objects: %v", err)
	}
	return names
}

// retireCalls is the terraform subcommands the run made, one line each, with
// a state subcommand's own word kept.
func (r *sharedRetireRig) retireCalls(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range r.calls(t) {
		out = append(out, strings.Join(c, " "))
	}
	return out
}

// TestUpdateRetiresTheRepoJobsOfAMigratedRepo: the migration itself. One
// `fugaro update` in the checkout of a repository a deployed profile admits,
// whose own root the release behind left behind, takes that root apart: the
// jobs and the account leave Terraform's state, the plan that could not run
// before (a destroy plan: an ordinary one would CREATE the jobs the repository
// no longer wants) carries the rest, the apply makes it so, and the jobs the
// state's own deletion_protection kept out of the plan are deleted through the
// Cloud Run API.
//
// The confirmation is `update`'s own and never a second command (CLAUDE.md's
// HARD RULE): the summary is printed, the person at the terminal is the
// confirmation the retirement has always asked for, and the run reaches its
// end with exit 0.
func TestUpdateRetiresTheRepoJobsOfAMigratedRepo(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, forget: true})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("one fugaro update did not retire a migrated repository's root: %v\n%s", err, out)
	}
	for _, want := range []string{
		"⚠ This change retires",
		"This is the repository's whole root: the apply destroys its image registry and every image in it, its jobs, its accounts and its grants.",
		"removed 3 addresses from Terraform's state; nothing was destroyed",
		"deleted the orphaned Cloud Run job " + sharedWorkflowJobName,
		"deleted the orphaned Cloud Run job " + sharedCheckJobName,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
	}
	// The plan is the destroy plan, and it is the only plan of this root: the
	// ordinary plan of a migrated repository's root would create the jobs it
	// no longer wants (retireSharedRoot).
	if !callsPlanDestroy(r.calls(t)) {
		t.Errorf("the retirement planned with no -destroy, so it planned the root the module still declares:\n%s", strings.Join(r.retireCalls(t), "\n"))
	}
	if n := len(r.ran(t, "apply")); n != 1 {
		t.Errorf("apply ran %d time(s), want the retirement's one: %q", n, r.retireCalls(t))
	}
	if n := len(r.ran(t, "state rm")); n != 3 {
		t.Fatalf("state rm ran %d time(s), want one per address the removal set holds: %q", n, r.retireCalls(t))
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
	if strings.Contains(rm, sharedRegistryStateAddr) {
		t.Errorf("the state removal took the registry out of the state, which leaves it alive with nothing managing it: the apply's own delete is what destroys it: %s", rm)
	}
	// Both jobs carry deletion_protection = true in the state, so no apply can
	// delete them and the API delete is what finishes them — looked up by the
	// labels the module writes, never by a name this program guessed.
	deletes := r.run.JobDeletes()
	if len(deletes) != 2 {
		t.Fatalf("the API delete ran for %v, want both of the repository's jobs", deletes)
	}
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if r.run.HasJob(job) {
			t.Errorf("%s is still there after the update", job)
		}
	}
	// The state object goes with the root, so the repository is left the way
	// one that was never applied is and the next update has nothing to retire.
	if names, err := infra.RepoStateObjects(t.Context(), retireClients(t, r.initRig), initStateBucket, r.slug); err != nil {
		t.Fatalf("listing the repository's state objects: %v", err)
	} else if len(names) != 0 {
		t.Errorf("the retired repository still holds %v in gs://%s", names, initStateBucket)
	}
}

// callsPlanDestroy is whether one of the run's plans was a destroy plan:
// tf.TF.PlanDestroy's own flag, read off the fake's log.
func callsPlanDestroy(calls [][]string) bool {
	for _, c := range calls {
		if len(c) > 0 && c[0] == "plan" && slices.Contains(c, "-destroy") {
			return true
		}
	}
	return false
}

// TestUpdateRetiringARootLeavesItsSecretContainers: the containers hold the
// values a returning repository-level secrets feature will want (M1, D2313),
// so the retirement takes them out of the root's state and destroys nothing:
// they are in the summary's KEPT list, the state removal names them, no plan
// deletes them, and Secret Manager is untouched afterwards.
func TestUpdateRetiringARootLeavesItsSecretContainers(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true})
	id := gcp.SecretID(r.slug, sharedOAuthName)
	r.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue}, []byte(tokenValue))
	before := logNames(t, "update")
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update did not retire the root: %v\n%s", err, out)
	}
	// The KEPT list is the log's: the terminal carries the one line and the
	// file the lists are in (retireLine).
	log := logsAdded(t, before, "update")
	if !strings.Contains(log, "KEPT — Fugaro never deletes a secret or a secret version:") {
		t.Errorf("the retirement does not say what it keeps:\n%s", log)
	}
	if !strings.Contains(log, "leaves Terraform's state, unmanaged; Secret Manager is untouched") {
		t.Errorf("a secret container is not in the KEPT list, so the retirement claims to destroy one:\n%s", log)
	}
	if strings.Contains(out, "KEPT —") {
		t.Errorf("the terminal carries the KEPT list rather than the log the summary is in:\n%s", out)
	}
	var removed []string
	for _, call := range r.ran(t, "state rm") {
		removed = append(removed, call[len(call)-1])
	}
	if !slices.Contains(removed, sharedSecretAddr) {
		t.Errorf("the state removal does not name %s, so the container is left in the state of a root nothing applies any more: %v", sharedSecretAddr, removed)
	}
	// The value is readable as it was: a container this run had destroyed would
	// answer nothing, and a version it had destroyed would be gone.
	if got := string(r.sm.Latest(id)); got != tokenValue {
		t.Errorf("the container's version reads %q after the retirement, want the value it held: Secret Manager is not this step's to write", got)
	}
	for _, gone := range r.sm.Destroyed() {
		t.Errorf("%s was destroyed by the retirement, which never deletes a secret version", gone)
	}
	if gone := r.sm.Deleted(); len(gone) != 0 {
		t.Errorf("the retirement deleted the secret container(s) %v, and Fugaro never deletes one (M1, D2313)", gone)
	}
}

// TestUpdateRetiringARootDestroysTheRegistryWithItGuardless: the whole root is
// destroyed, the registry with it (F18: a retired root that left its registry
// behind would leave one per repository forever), and nothing in the module
// stands in the destroy plan's way while it does — the registry carries no
// lifecycle.prevent_destroy since ground-rules DG3 (D3430, an Artifact
// Registry repository is recreatable), so the apply that deletes it is one the
// configuration itself can make.
func TestUpdateRetiringARootDestroysTheRegistryWithItGuardless(t *testing.T) {
	const block = "prevent_destroy = true"
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, forget: true})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update did not retire the root: %v\n%s", err, out)
	}
	if !strings.Contains(out, "the apply destroys its image registry and every image in it") {
		t.Errorf("the retirement does not name the registry it destroys:\n%s", out)
	}
	// The copy the retirement ran against is the release behind's own, and it is
	// the file the destroy plan read: a block there would abort the very plan
	// that deletes the registry. Nothing of this run puts one back (UO6: no
	// binary rebuilds that tree any more).
	path := r.registryTF(t)
	if b, err := os.ReadFile(path); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), block) {
		t.Errorf("%s carries %s, so the destroy plan of the retirement cannot write the registry's delete\ncalls:\n%s\nout:\n%s", path, block, strings.Join(r.retireCalls(t), "\n"), out)
	}
	// Nothing of the root is left to retire — the state object went with it — so
	// the next update of the same workdir reaches terraform not at all.
	before := len(r.calls(t))
	if out, err := r.update(t); err != nil {
		t.Fatalf("the second update failed: %v\n%s", err, out)
	}
	if b, err := os.ReadFile(path); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), block) {
		t.Errorf("%s carries %s again, and the tree ships none (DG3, D3430)", path, block)
	}
	if calls := r.calls(t)[before:]; callsHave(calls, "plan") || callsHave(calls, "apply") || callsHave(calls, "state") {
		t.Errorf("a run over a retired root reached terraform, and nothing of that repository is left to plan: %q", calls)
	}
}

// TestUpdateLiftsTheRegistryGuardTheReleaseBehindLeft: ground-rules UO6, the
// retirement runs terraform against the tree the release behind wrote into the
// repository's own workdir and never one this binary rebuilds. That tree can be
// older than DG3, and Terraform reads lifecycle.prevent_destroy from the
// CONFIGURATION: the destroy plan of a copy that still carries the block aborts,
// so the retirement lifts it out of that copy before it plans
// (infra.LiftRegistryPreventDestroy). It is the end-to-end proof that the tree
// the retirement opens is the workdir's own.
func TestUpdateLiftsTheRegistryGuardTheReleaseBehindLeft(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true})
	path := r.registryTF(t)
	guarded := strings.Replace(guardlessRegistryTF,
		"  count = var.registry ? 1 : 0\n",
		"  count = var.registry ? 1 : 0\n  lifecycle {\n    prevent_destroy = true\n  }\n", 1)
	if err := os.WriteFile(path, []byte(guarded), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update did not retire the root: %v\n%s", err, out)
	}
	if b, err := os.ReadFile(path); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), "prevent_destroy") {
		t.Errorf("the workdir's copy still carries the guard, so the destroy plan of the retirement aborts on it:\n%s\nout:\n%s", b, out)
	}
}

// TestUpdateRetiresNothingWithoutTheReleaseBehind: D3457. The tree the
// retirement runs against is the one the release behind wrote into the
// repository's workdir, so an installation that skipped that release has no
// copy of it — and no way to plan a destroy of the root it still has in its
// state. That is one line naming the manual removal the release notes
// describe, never a failed update (CLAUDE.md's HARD RULE), and it reaches
// terraform not at all.
func TestUpdateRetiresNothingWithoutTheReleaseBehind(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, noTree: true})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("an update with no copy of the release behind's tree failed: %v\n%s", err, out)
	}
	want := "note: acme/sandbox's own root is not retired here: this machine holds no copy of the tree it was applied with; the release notes say how to remove it by hand"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not name the missing tree and the manual removal the release notes describe:\n%s", out)
	}
	// No call names the repository's own state: the workdir holds no tree to
	// plan against, so the run reaches terraform for that root not at all. The
	// installation's own root is what this update is for and is not this
	// check's business.
	prefix := infra.RepoStatePrefix(r.slug)
	for _, c := range r.calls(t) {
		if slices.ContainsFunc(c, func(a string) bool { return strings.Contains(a, prefix) }) {
			t.Errorf("terraform ran with %s, the repository's own state, for a root this machine holds no tree of: %q", prefix, c)
		}
	}
	if names := r.stateObjects(t); len(names) == 0 {
		t.Fatal("the state object went, and nothing of this run may touch it without a tree to plan against")
	}
}

// TestUpdateDoesNotRetireBeforeThePrecondition: the acceptance's structural
// precondition, and the mutation check the review asks for — with a fact of the
// world missing, the update says why and leaves the repository's jobs exactly
// where they are. The two facts this flow judges before it asks about
// executions are the project's image for its shared jobs, which a repository
// would have nowhere to run without, and the Bitbucket proxy, without which no
// shared job can clone the repository. The third — an execution running on a
// job — is the test below.
func TestUpdateDoesNotRetireBeforeThePrecondition(t *testing.T) {
	// The proxy: a whole update over a repository whose token the installation
	// does not forward. Nothing of the root goes, and the run goes on to do the
	// rest of the update — a hold is a note, never a failure.
	t.Run("the Bitbucket proxy is off", func(t *testing.T) {
		r := newSharedRetireRig(t, sharedRetireOpts{})
		out, err := r.update(t)
		if err != nil {
			t.Fatalf("the update failed over a repository it may not retire: %v\n%s", err, out)
		}
		want := "note: acme/sandbox's own root is not retired here: the Bitbucket proxy is off; a later update retires it once that holds"
		if !strings.Contains(out, want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
		for _, sub := range []string{"state rm", "apply"} {
			if got := r.ran(t, sub); len(got) != 0 {
				t.Errorf("terraform %s ran for a held retirement: %q", sub, got)
			}
		}
		if callsPlanDestroy(r.calls(t)) {
			t.Errorf("the run planned the destroy of a root it may not retire: %q", r.retireCalls(t))
		}
		for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
			if !r.run.HasJob(job) {
				t.Errorf("%s is gone: a held retirement deletes no job", job)
			}
		}
		if len(r.run.JobDeletes()) != 0 {
			t.Errorf("the run deleted %v through the API", r.run.JobDeletes())
		}
		if names := r.stateObjects(t); len(names) == 0 {
			t.Errorf("the state object is gone, so the next update has nothing to retire")
		}
	})
	// The image: an installation whose config names no base image and whose
	// catalog marks no default. No checkout this program loads can reach that
	// state — a config that names a base image is what an installation is
	// written with (D2305), and a project layer that stopped naming one is
	// refused before any repository is — so the precondition is asked here, of
	// the hold itself. A repository whose shared job would run the empty image
	// has no shared job at all, which is the whole reason the hold is asked.
	t.Run("the project's image does not resolve", func(t *testing.T) {
		e, out := stageEngine(t, "", nil)
		lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: sharedRegion}
		spec := infra.RepoSpec{Name: "acme/sandbox", Provider: "bitbucket", BitbucketProxied: true}
		holds, err := e.r.rootRetireHolds(t.Context(), nil, lc, nil, spec, nil, true)
		if err != nil {
			t.Fatalf("the precondition's read failed: %v", err)
		}
		if holds {
			t.Fatalf("the retirement went ahead with no image for the project's shared jobs: the repository would have nowhere to run")
		}
		want := "note: acme/sandbox's own root is not retired here: the project's image for its shared jobs does not resolve; a later update retires it once that holds"
		if !strings.Contains(out.String(), want) {
			t.Errorf("the hold does not say %q:\n%s", want, out.String())
		}
	})
}

// TestUpdateDoesNotRetireAJobWithARunningExecution: a job an execution is
// running on is a person's work, and deleting the job kills the run with it
// (infra.InFlightJobs). The update names the job and leaves the whole root
// alone — the later update retires it once that run has finished.
func TestUpdateDoesNotRetireAJobWithARunningExecution(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, runningOn: sharedWorkflowJobName})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed over a repository whose job is running a run: %v\n%s", err, out)
	}
	want := "note: acme/sandbox's own root is not retired here: a run is executing on " + sharedWorkflowJobName + "; a later update retires it once that run has finished"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not say %q:\n%s", want, out)
	}
	if callsPlanDestroy(r.calls(t)) || len(r.ran(t, "state rm")) != 0 || len(r.ran(t, "apply")) != 0 {
		t.Errorf("the retirement ran over a job with a run in flight: %q", r.retireCalls(t))
	}
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if !r.run.HasJob(job) {
			t.Errorf("%s is gone, and deleting it takes the execution running on it with it", job)
		}
	}
	if len(r.run.JobDeletes()) != 0 {
		t.Errorf("the update deleted %v through the API", r.run.JobDeletes())
	}
}

// TestUpdateRepairsAFailedFirstSharedRun: a first shared run that stopped
// between its destroy and its forget leaves a state object that manages
// nothing. The next update finishes the job: the emptied object goes, so the
// repository is left the way one that was never applied is and the door's note
// about the runs in flight stops naming a retirement it does not owe. Nothing
// else is touched — there is nothing of the root left to take apart, and a job
// delete is not this step's.
func TestUpdateRepairsAFailedFirstSharedRun(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, emptyState: true, forget: true})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update did not repair a run that stopped mid-retirement: %v\n%s", err, out)
	}
	if names := r.stateObjects(t); len(names) != 0 {
		t.Errorf("the emptied state object %v is still in gs://%s, so the next update reads the repository as one with a root to retire", names, initStateBucket)
	}
	for _, sub := range []string{"state rm", "plan", "apply"} {
		if got := r.ran(t, sub); len(got) != 0 {
			t.Errorf("terraform %s ran over a root whose state manages nothing: %q", sub, got)
		}
	}
	if got := r.run.JobDeletes(); len(got) != 0 {
		t.Errorf("the repair deleted %v through the Cloud Run API, and a root with no state left is not a root to take apart", got)
	}
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if !r.run.HasJob(job) {
			t.Errorf("%s is gone", job)
		}
	}
}

// TestUpdatePreviousVersionConvergesToSharedJobs: the installation the release
// behind left — a node written one version back that admits this repository,
// the per-repository root still deployed — converges in ONE update, which is
// the HARD RULE: the node's version is read carried forward (repoPolicyRead),
// so the same run that enrols the repository also takes its old root apart. The
// second update has nothing left to do about it.
func TestUpdatePreviousVersionConvergesToSharedJobs(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, nodeVersion: projectpolicy.Version - 1, forget: true})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("one update did not converge an installation at the previous version: %v\n%s", err, out)
	}
	for _, want := range []string{
		"This is the repository's whole root: the apply destroys its image registry and every image in it, its jobs, its accounts and its grants.",
		"deleted the orphaned Cloud Run job " + sharedWorkflowJobName,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
	}
	if n := len(r.ran(t, "apply")); n != 1 {
		t.Errorf("apply ran %d time(s), want the retirement's one: %q", n, r.retireCalls(t))
	}
	if names := r.stateObjects(t); len(names) != 0 {
		t.Errorf("the retired repository still holds %v in gs://%s", names, initStateBucket)
	}
	// The repository is enrolled by the same run: the local config is the record
	// of that (M7), and the second update is the one that must find nothing to
	// do.
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.Repos["acme/sandbox"]; len(got.Workflows) != 1 || got.Workflows[0] != "app" {
		t.Errorf("the local config records %+v, want the repository this run enrolled", got)
	}
	before := len(r.calls(t))
	if out, err := r.update(t); err != nil {
		t.Fatalf("the second update failed: %v\n%s", err, out)
	}
	if calls := r.calls(t)[before:]; callsPlanDestroy(calls) || callsHave(calls, "state rm") {
		t.Errorf("the second update retired something: %q", calls)
	}
}

// inFlightNote is the update door's note about the runs in flight for this
// world, with one run of the project in the registry: the engine's own
// announcement, which is what the door prints before any stage writes and
// before its own confirmation (init_stages.go).
func (r *sharedRetireRig) inFlightNote(t *testing.T) string {
	t.Helper()
	r.db.Set("agents", map[string]any{
		initProject: map[string]any{"20260101-000000-0000": map[string]any{"repo": "bitbucket/acme/sandbox"}},
	})
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetOut(out)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetErr(&syncBuf{})
	o := &initOptions{door: updateDoor.name}
	run := newInitRun(cmd, o)
	run.setProject(lc)
	e := &initEngine{r: run, lc: lc, c: retireClients(t, r.initRig), path: r.cfg}
	if err := e.announceRunsInFlight(t.Context()); err != nil {
		t.Fatalf("the door's note about the runs in flight failed: %v", err)
	}
	return out.String()
}

// TestUpdateLeavesARunInFlightRunningOverAMigratedRoot: M2's own step under the
// door's note about the runs in flight, which no door named before it: the
// migration takes a repository's whole root apart — the jobs with whatever is
// executing on them — so the note names it, one short line, rather than leaving
// a person to find out that the update they are confirming deletes jobs.
//
// The line is about a retirement still owed, which is what the door can read
// before the repository stage runs: the state object under the repository's own
// prefix. Once the root is retired that object is gone, and the note goes quiet
// for the repository rather than naming a step every later update would not
// take.
func TestUpdateLeavesARunInFlightRunningOverAMigratedRoot(t *testing.T) {
	const line = "retirement: takes a migrated repository's root apart; a job with a run waits"
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, forget: true})
	if out := r.inFlightNote(t); !strings.Contains(out, line) {
		t.Errorf("the door's note does not name M2's step over a migrated root that is still deployed:\n%s", out)
	}
	if out, err := r.update(t); err != nil {
		t.Fatalf("the update did not retire the root: %v\n%s", err, out)
	}
	if names := r.stateObjects(t); len(names) != 0 {
		t.Fatalf("the retired repository still holds %v in gs://%s, so this test cannot tell a line about a retirement owed from one about a root that is gone", names, initStateBucket)
	}
	if out := r.inFlightNote(t); strings.Contains(out, "retirement: takes a migrated repository's root apart") {
		t.Errorf("the note names a retirement that is no longer owed, on every update of the project:\n%s", out)
	}
}

// TestRetireHoldsOnANilPolicy: a run whose policy could not be read -- a failed
// read, or an installation whose local config names no budget.rtdb_url -- has
// no admission to ask, so it retires nothing and names the real cause (R2),
// never a generic "could not be read" that hides which of the two it was. The
// retirement returns before it touches terraform, the state bucket or the Cloud
// Run API: there is nothing here for it to act on.
func TestRetireHoldsOnANilPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		lc   *localcfg.Config
		err  error
		want string
	}{
		{
			name: "a failed read",
			lc:   &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: sharedRegion},
			err:  errors.New("the database refused the read"),
			want: "the project's policy could not be read (the database refused the read)",
		},
		{
			name: "no database address",
			lc:   &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: sharedRegion},
			want: "the local config names no budget.rtdb_url",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, out := stageEngine(t, "", nil)
			spec := infra.RepoSpec{Name: "acme/sandbox", Provider: "bitbucket", BitbucketProxied: true}
			why := repoPolicyHoldCause(tc.lc, tc.err)
			if why != tc.want {
				t.Fatalf("the cause is %q, want %q", why, tc.want)
			}
			if err := e.r.retireSharedRoot(t.Context(), nil, "", "", tc.lc, nil, why, spec, initStateBucket, "acme-sandbox", infra.RepoRootOptions{}, true); err != nil {
				t.Fatalf("a nil policy failed the run: %v", err)
			}
			if e.r.retired || len(e.r.res.Retire) != 0 {
				t.Errorf("the run retired %v with no policy to admit the repository", e.r.res.Retire)
			}
			want := "note: acme/sandbox's own root is not retired here: " + tc.want + "; a later update retires it once that read answers"
			if !strings.Contains(out.String(), want) {
				t.Errorf("the hold does not name the real cause %q:\n%s", want, out.String())
			}
		})
	}
}

// TestRetireHoldsAnAccountNoProfileServes: R5. A launch on a shared job picks
// the job its account maps to, so a repository whose profile serves none of the
// accounts the repository records would have no job for a run on that account
// once its own root is gone. The hold names every account left out.
func TestRetireHoldsAnAccountNoProfileServes(t *testing.T) {
	e, out := stageEngine(t, "", nil)
	lc := &localcfg.Config{
		Name: "aurora", GCPProject: "proj-1234", Region: sharedRegion,
		BaseImages: map[string]string{config.BaseKind: "us-east5-docker.pkg.dev/proj-1234/fugaro/fugaro-base:1"},
		Repos:      map[string]localcfg.Repo{"acme/sandbox": {Provider: "bitbucket", ClaudeAccounts: []string{"team-a", "team-b"}}},
	}
	spec := infra.RepoSpec{Name: "acme/sandbox", Provider: "bitbucket", BitbucketProxied: true}
	policy := &projectpolicy.Policy{
		AllowRepos: []string{"bitbucket/acme/sandbox"},
		Profiles: map[string]projectpolicy.Profile{
			projectpolicy.DefaultProfileName: {JobProfile: config.JobProfile{Provider: "bitbucket", ClaudeAccounts: []string{"team-a"}}},
		},
	}
	holds, err := e.r.rootRetireHolds(t.Context(), nil, lc, policy, spec, nil, true)
	if err != nil {
		t.Fatalf("the precondition's read failed: %v", err)
	}
	if holds {
		t.Fatalf("the retirement went ahead although profile %s serves no job for team-b", projectpolicy.DefaultProfileName)
	}
	want := "note: acme/sandbox's own root is not retired here: its shared jobs serve no account named team-b; a later update retires it once that holds"
	if !strings.Contains(out.String(), want) {
		t.Errorf("the hold does not name the account left out %q:\n%s", want, out.String())
	}
}

// callsHave is whether the run made a terraform subcommand: the same reading
// ran does, over a slice of calls a test has already taken.
func callsHave(calls [][]string, sub string) bool {
	for _, c := range calls {
		if len(c) > 0 && c[0] == sub {
			return true
		}
	}
	return false
}

// TestRetireForgetsTheRetiredReposCredentialsRows pins J5c's drop at the door
// that owns it. A repository root's retirement takes the repository's
// per-repository jobs down whole, so the credentials service's table loses
// their rows there and nowhere else: the table's refresh is a pure union
// (infra.RefreshCredentialsServiceJobAccounts), because a retirement that is
// HELD leaves those jobs deployed and the run executing on one of them must
// stay admitted (rootRetireHolds; J5b's acceptance). The row that names no job
// stays here too — it is the repository's own, it binds no caller, it is what
// the launch scope resolves a run's slug with, and the repository itself is not
// gone.
//
// The switch is the drop's gate, exactly as it is for the root's own workflow
// set: a switch-off installation still plans those jobs, so a row of them names
// a job its deployment holds.
func TestRetireForgetsTheRetiredReposCredentialsRows(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	vars := []byte(`{"credentials_service":{"url":"https://creds.invalid","job_accounts":[
		{"provider":"github","repo":"acme/webapp"},
		{"provider":"github","repo":"acme/webapp","workflow":"api"}]}}`)
	run := func(t *testing.T, lc *localcfg.Config, repo string) []byte {
		t.Helper()
		dir, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
		if err != nil {
			t.Fatal(err)
		}
		path := infra.WorkdirVarsPath(dir, "installation")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, vars, 0o600); err != nil {
			t.Fatal(err)
		}
		out := &strings.Builder{}
		r := &initRun{o: &initOptions{}, w: out}
		r.forgetRetiredRepoJobAccounts(lc, repo)
		if out.Len() > 0 {
			t.Fatalf("the drop warned: %s", out)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	switched := &localcfg.Config{
		Name:       "aurora",
		GCPProject: "proj-1234",
		Repos:      map[string]localcfg.Repo{"acme/webapp": {Provider: "github", Workflows: []string{"api"}}},
		WorkflowImages: map[string]string{
			"github/acme/webapp/api": "base",
		},
	}
	if !infra.ProjectJobModelSwitchOn(switched) {
		t.Fatal("the fixture's config does not switch the job model, so the drop this test is about would never run")
	}
	var doc struct {
		CredentialsService struct {
			URL  string                 `json:"url"`
			Jobs []infra.CredentialsJob `json:"job_accounts"`
		} `json:"credentials_service"`
	}
	if err := json.Unmarshal(run(t, switched, "acme/webapp"), &doc); err != nil {
		t.Fatal(err)
	}
	want := []infra.CredentialsJob{{Provider: "github", Repo: "acme/webapp"}}
	if !slices.Equal(doc.CredentialsService.Jobs, want) {
		t.Errorf("the retired repository's table is %+v, want %+v: the rows of the jobs the retirement took down are accounts the service would still admit", doc.CredentialsService.Jobs, want)
	}
	if doc.CredentialsService.URL != "https://creds.invalid" {
		t.Errorf("the drop lost another member of the block: url is %q", doc.CredentialsService.URL)
	}
	// A switch-off installation keeps every row it has: its root still plans
	// those jobs, so a row of them names a job its deployment holds.
	off := &localcfg.Config{
		Name:       "aurora",
		GCPProject: "proj-1234",
		Repos:      map[string]localcfg.Repo{"acme/webapp": {Provider: "github", Workflows: []string{"api"}}},
	}
	if infra.ProjectJobModelSwitchOn(off) {
		t.Fatal("the switch-off fixture switches the job model")
	}
	if got := run(t, off, "acme/webapp"); !slices.Equal(got, vars) {
		t.Errorf("a switch-off installation's table changed:\n%s", got)
	}
}
