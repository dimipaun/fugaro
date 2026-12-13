package infra

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// readyJob makes every workflow of spec deployable in every way but the
// project policy's own requirement: each secret it mounts has an enabled
// version and each image is built, so only the gate under test can hold a job
// back. spec must be built with no Firebase configured (budgetInputs(t, "")).
func readyJob(t *testing.T, f *cloud, spec RepoSpec) {
	t.Helper()
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
	for logical, id := range spec.Secrets {
		f.sm.Seed(id, with(managed, gcp.LabelRepo, spec.Label, gcp.LabelSecret, logical), []byte("v"))
	}
	// The registry the jobs' images live in, as hasLatest derives it: the
	// installation's host and the repository's own registry ID. The spec
	// names none of it any more (D3817), which is why the fixture cannot read
	// it off the spec.
	repoID := gcp.RegistryRepoID(spec.Slug)
	registryPath := spec.Installation.RegistryHost + "/" + repoID
	f.ar.AddRepository(spec.GCPProject, "us-east5", repoID, with(managed, gcp.LabelRepo, spec.Label))
	for _, ws := range spec.Workflows {
		pkg := strings.TrimSuffix(strings.TrimPrefix(ws.Image, registryPath+"/"), ":latest")
		f.ar.SetTag(spec.GCPProject, "us-east5", repoID, pkg, "latest")
	}
}

// readinessPolicy is readinessOf with the fact discovery cannot see: whether
// the project has published a policy.
func readinessPolicy(t *testing.T, f *cloud, spec RepoSpec, policy bool) (RepoSpec, []Missing) {
	t.Helper()
	_, ex, err := DiscoverRepo(context.Background(), f.c, spec)
	if err != nil {
		t.Fatal(err)
	}
	ex.PolicyExists = policy
	got, missing, err := Readiness(context.Background(), f.c, spec, ex, false, "update")
	if err != nil {
		t.Fatal(err)
	}
	return got, missing
}

// readinessPolicyErr is readinessPolicy for the applies Readiness refuses: it
// hands the error back instead of failing the test on it.
func readinessPolicyErr(t *testing.T, f *cloud, spec RepoSpec, policy bool) (RepoSpec, []Missing, error) {
	t.Helper()
	_, ex, err := DiscoverRepo(context.Background(), f.c, spec)
	if err != nil {
		t.Fatal(err)
	}
	ex.PolicyExists = policy
	return Readiness(context.Background(), f.c, spec, ex, false, "update")
}

// readinessPolicyPlanErr is readinessPolicyErr under --plan-only: Readiness is
// read-only there, so a refusal that exists to stop a change is skipped.
func readinessPolicyPlanErr(t *testing.T, f *cloud, spec RepoSpec, policy bool) (RepoSpec, []Missing, error) {
	t.Helper()
	_, ex, err := DiscoverRepo(context.Background(), f.c, spec)
	if err != nil {
		t.Fatal(err)
	}
	ex.PolicyExists = policy
	return Readiness(context.Background(), f.c, spec, ex, true, "update")
}

// The other half of D11's gate, which nothing pinned before (the review of
// PR #379: replacing carriesFirebase with true left this package green): a
// job whose environment carries both variables satisfies it, so a project
// that has published a policy and an installation that has the backend deploy
// exactly as they did without one.
func TestReadinessDeploysAJobThatCanReadAPublishedPolicy(t *testing.T) {
	f := newCloud(t)
	spec, err := Repo(budgetInputs(t, "budget:\n  mode: observe\n"+backendBlock))
	if err != nil {
		t.Fatal(err)
	}
	readyJob(t, f, spec)
	got, missing := readinessPolicy(t, f, spec, true)
	if slices.ContainsFunc(missing, func(m Missing) bool { return m.Kind == MissingFirebase }) {
		t.Errorf("missing = %v, want no Firebase gate for a job that carries %s and %s", missing, RTDBURLEnv, FirebaseAPIKeyEnv)
	}
	for name, ws := range got.Workflows {
		if !ws.DeployJob {
			t.Errorf("workflow %s is not deployed: %v", name, missing)
		}
	}
}

// D11 (plan task 1.4 step 2): a job that carries neither FUGARO_RTDB_URL nor
// FUGARO_FIREBASE_API_KEY cannot read a published policy, and the runner
// cannot tell that apart from "no policy" — it would run on the environment
// ceiling with the project's policy unenforced. Once a policy exists this
// gates the job.
func TestReadinessBlocksAJobThatCannotReadAPublishedPolicy(t *testing.T) {
	f := newCloud(t)
	spec, err := Repo(budgetInputs(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	readyJob(t, f, spec)
	got, missing := readinessPolicy(t, f, spec, true)
	for name, ws := range got.Workflows {
		if ws.DeployJob {
			t.Errorf("workflow %s is deployed though no run of it could read the project's policy: %v", name, missing)
		}
	}
	gate := ""
	for _, m := range missing {
		if m.Kind == MissingFirebase {
			gate = m.Reason
		} else if m.Kind != MissingSecret && m.Kind != MissingImage {
			t.Errorf("unexpected gate %v", m)
		}
	}
	if gate == "" {
		t.Fatalf("missing = %v, want a Firebase gate for each workflow", missing)
	}
	for _, want := range []string{RTDBURLEnv, FirebaseAPIKeyEnv, projectpolicy.PathShared(), "fugaro update"} {
		if !strings.Contains(gate, want) {
			t.Errorf("the gate does not say %q: %s", want, gate)
		}
	}
	// The check job calls no model and reads no policy, so the requirement
	// above was never about it — and it is not in this repository's plan at
	// all any more (D1900, IS2; the emission rule itself is
	// TestNoRepoCheckJobEmitted). What is left to pin is that none of the
	// gates is the check job's.
	for _, m := range missing {
		if m.Check {
			t.Errorf("the check job answered the policy requirement: %v", m)
		}
	}
}

// The same apply for an installation that names no budget is silent: a legacy
// installation must not be warned about a model it never adopted.
func TestReadinessSaysNothingAboutFirebaseWithoutABudget(t *testing.T) {
	f := newCloud(t)
	spec, err := Repo(budgetInputs(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	readyJob(t, f, spec)
	_, missing := readinessPolicy(t, f, spec, false)
	if slices.ContainsFunc(missing, func(m Missing) bool {
		return m.Kind == MissingNote && strings.Contains(m.Reason, "budget.rtdb_url")
	}) {
		t.Fatalf("missing = %v, want no Firebase note for an installation that names no budget", missing)
	}
}

// Before a policy exists the same job is not blocked: an installation that has
// not adopted the model keeps working exactly as it did, and the one that wants
// the shared budget hears what adopting it will need.
func TestReadinessWarnsBeforeAPolicyExists(t *testing.T) {
	f := newCloud(t)
	spec, err := Repo(budgetInputs(t, "budget: { mode: observe, per_run_usd: 5 }\n"))
	if err != nil {
		t.Fatal(err)
	}
	readyJob(t, f, spec)
	got, missing := readinessPolicy(t, f, spec, false)
	for name, ws := range got.Workflows {
		if !ws.DeployJob {
			t.Errorf("workflow %s is not deployed though the project has published no policy: %v", name, missing)
		}
	}
	if !slices.ContainsFunc(missing, func(m Missing) bool {
		return m.Kind == MissingNote && strings.Contains(m.Reason, RTDBURLEnv) && strings.Contains(m.Reason, FirebaseAPIKeyEnv)
	}) {
		t.Fatalf("missing = %v, want a note naming both variables", missing)
	}
	if slices.ContainsFunc(missing, func(m Missing) bool { return m.Kind == MissingFirebase }) {
		t.Errorf("missing = %v, want no gate before a policy exists", missing)
	}
	// And the note states this shape's outcome exactly. This config names no
	// budget.rtdb_url, which is the whole reason the gate above cannot fire
	// for it: the node is read through this machine's own config, so a config
	// with no address sees no policy however much the project has published,
	// and the deploy goes ahead with a job that will read none. The owner
	// accepted the gap; a note that promised a refusal once a policy exists
	// would be wrong in the direction that costs something — an operator would
	// wait for a block that never comes.
	for _, want := range []string{"names no database address", "nothing refuses this deploy"} {
		if !slices.ContainsFunc(missing, func(m Missing) bool {
			return m.Kind == MissingNote && strings.Contains(m.Reason, want)
		}) {
			t.Errorf("missing = %v, want a note saying %q", missing, want)
		}
	}
}

// The gate's one reachable shape, apart from the tests that inject
// PolicyExists into a spec with no backend at all (a combination the CLI
// cannot produce: it reads the node through the operator's own config, so a
// policy is only ever visible to a config that names budget.rtdb_url — the gap
// docs/gcp-setup.md states and TestReadinessWarnsBeforeAPolicyExists pins). A
// config that names the address and no budget.firebase_api_key deploys a job
// that can see a policy and could not read one, and that config is where the
// two halves of the gate both land: the note before a policy exists, the gate
// itself once one does.
func TestReadinessGatesTheKeylessBackendOnceAPolicyExists(t *testing.T) {
	f := newCloud(t)
	spec, err := Repo(budgetInputs(t, "budget:\n  mode: observe\n  rtdb_url: https://aurora-fp-default-rtdb.firebaseio.com\n"))
	if err != nil {
		t.Fatal(err)
	}
	readyJob(t, f, spec)
	for _, ws := range spec.Workflows {
		if ws.Env[RTDBURLEnv] == "" || ws.Env[FirebaseAPIKeyEnv] != "" {
			t.Fatalf("workflow %s carries %v, want the address and no key", ws.Job, ws.Env)
		}
	}
	got, missing := readinessPolicy(t, f, spec, false)
	for name, ws := range got.Workflows {
		if !ws.DeployJob {
			t.Errorf("workflow %s is not deployed though no policy is published: %v", name, missing)
		}
	}
	if !slices.ContainsFunc(missing, func(m Missing) bool {
		return m.Kind == MissingNote && strings.Contains(m.Reason, "sees a published policy") && strings.Contains(m.Reason, "stops being deployable")
	}) {
		t.Errorf("missing = %v, want the note to say this job stops being deployable once a policy exists", missing)
	}
	if slices.ContainsFunc(missing, func(m Missing) bool { return m.Kind == MissingFirebase }) {
		t.Errorf("missing = %v, want no gate before a policy exists", missing)
	}
	// The same spec, with a policy published: the gate holds the job back.
	if _, pub := readinessPolicy(t, f, spec, true); !slices.ContainsFunc(pub, func(m Missing) bool {
		return m.Kind == MissingFirebase && strings.Contains(m.Reason, FirebaseAPIKeyEnv)
	}) {
		t.Errorf("missing = %v, want the Firebase gate naming %s once a policy exists", pub, FirebaseAPIKeyEnv)
	}
}
