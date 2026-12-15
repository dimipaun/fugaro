package infra

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// Both names are in every job's environment, and the GCP ID is never
// under FUGARO_PROJECT.
func TestPlatformEnvNames(t *testing.T) {
	ws, err := Workflow(sandboxInputs(t, ""), "web")
	if err != nil {
		t.Fatal(err)
	}
	if ws.Env["FUGARO_PROJECT"] != "aurora" || ws.Env["FUGARO_GCP_PROJECT"] != "proj-1234" {
		t.Errorf("env = %v", ws.Env)
	}
	// The installation's own name wins over the local config's (the two
	// are checked against each other before this).
	in := sandboxInputs(t, "")
	in.Installation.ProjectName = ""
	ws, err = Workflow(in, "web")
	if err != nil || ws.Env["FUGARO_PROJECT"] != "aurora" {
		t.Errorf("without outputs: %v, %v", ws.Env, err)
	}
}

// The five names platformEnv writes into every job are the five the backends
// reserve a launch override for (backend.PlatformEnvNames, which Cloud Run asks
// backend.LaunchEnv for): the two lists are one fact, and a platform variable
// added here without being added there is an environment a launcher's entry
// silently rewrites — the value the run reads its own bucket, backend, project
// and region from. Both directions are checked, because a name reserved that
// nothing writes is the same claim made about the wrong fact.
func TestPlatformEnvIsWhatTheBackendsReserve(t *testing.T) {
	c, err := resolve(sandboxInputs(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(maps.Keys(c.platformEnv()))
	want := slices.Clone(backend.PlatformEnvNames)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("platformEnv writes %v, and the backends reserve %v: the two must be the same names", got, want)
	}
}

func TestWithDefaultsNameFromLocalConfig(t *testing.T) {
	lc := parseLC(t, m4LocalConfig)
	o := withDefaults(InstallationOutputs{}, lc, "fugaro-runs-proj-1234")
	if o.ProjectName != "aurora" {
		t.Errorf("ProjectName = %q", o.ProjectName)
	}
	o = withDefaults(InstallationOutputs{ProjectName: "borealis"}, lc, "fugaro-runs-proj-1234")
	if o.ProjectName != "borealis" {
		t.Errorf("ProjectName = %q, the installation's own name must stay", o.ProjectName)
	}
}

// infra.Repo with no installation outputs still resolves a spec (image
// build, the local check, the in-cloud check job), and it is the outputs'
// caller, runInitRepo, that refuses an unnamed installation.
func TestRepoWithoutOutputsResolves(t *testing.T) {
	in := sandboxInputs(t, m5Additions)
	in.Installation = InstallationOutputs{}
	rs, err := Repo(in)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Installation.ProjectName != "aurora" || rs.Workflows["web"].Env["FUGARO_PROJECT"] != "aurora" {
		t.Errorf("spec = %+v", rs.Installation)
	}
}

func TestRepoRefusesInstallationOfAnotherName(t *testing.T) {
	in := sandboxInputs(t, "")
	in.Installation.ProjectName = "borealis"
	_, err := Repo(in)
	var ue *UserError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "borealis") || !strings.Contains(err.Error(), "aurora") {
		t.Errorf("err = %v", err)
	}
}

func TestInstallationVarsCarryFugaroProject(t *testing.T) {
	s := installationSpec(t)
	if s.FugaroProject != "aurora" {
		t.Fatalf("FugaroProject = %q", s.FugaroProject)
	}
	vars, err := InstallationVars(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["fugaro_project"] != "aurora" || doc["project"] != "proj-1234" {
		t.Errorf("tfvars: fugaro_project %v, project %v", doc["fugaro_project"], doc["project"])
	}
}

func TestRepoVarsCarryFugaroProject(t *testing.T) {
	rs, err := Repo(sandboxInputs(t, m5Additions))
	if err != nil {
		t.Fatal(err)
	}
	vars, err := RepoVars(rs)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["fugaro_project"] != "aurora" || doc["project"] != "proj-1234" {
		t.Errorf("tfvars: fugaro_project %v, project %v", doc["fugaro_project"], doc["project"])
	}
}

func TestDiscoverRefusesForeignProjectLabel(t *testing.T) {
	inst := installationSpec(t)
	f := newCloud(t)
	f.gcs.AddBucket(inst.RunsBucket, testProjectNumber, with(managed, gcp.LabelProject, "borealis"))
	_, err := DiscoverInstallation(context.Background(), f.c, inst)
	var fe *ForeignError
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "fugaro_project=borealis") || !strings.Contains(err.Error(), "fugaro_project=aurora") {
		t.Fatalf("err = %v", err)
	}
	// A repository's discovery holds the same rule.
	spec := sandboxSpec(t)
	f = newCloud(t)
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, with(managed, gcp.LabelProject, "borealis"))
	_, _, err = DiscoverRepo(context.Background(), f.c, spec)
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "fugaro_project=borealis") {
		t.Fatalf("repo err = %v", err)
	}
}

// A bucket an earlier apply made has no label; the plan adds it, so it is
// adopted, not refused.
func TestDiscoverAdoptsUnlabelledBucket(t *testing.T) {
	inst := installationSpec(t)
	f := newCloud(t)
	f.gcs.AddBucket(inst.RunsBucket, testProjectNumber, managed)
	im, err := DiscoverInstallation(context.Background(), f.c, inst)
	if err != nil {
		t.Fatal(err)
	}
	if got := importMap(im); got["module.installation.google_storage_bucket.runs"] == "" {
		t.Errorf("imports = %v", got)
	}
	f = newCloud(t)
	f.gcs.AddBucket(inst.RunsBucket, testProjectNumber, with(managed, gcp.LabelProject, "aurora"))
	if _, err := DiscoverInstallation(context.Background(), f.c, inst); err != nil {
		t.Errorf("a matching label: %v", err)
	}
}

// The M4 golden's env changed in M9a: the names are FUGARO_GCP_PROJECT
// and FUGARO_PROJECT, and the README says why.
func TestM4GoldenEnvRenamed(t *testing.T) {
	golden, rows := readGolden(t)
	env := anyMap(golden["env"].(map[string]any))
	if env["FUGARO_GCP_PROJECT"] != "proj-1234" || env["FUGARO_PROJECT"] != "aurora" {
		t.Errorf("golden env = %v", env)
	}
	if !strings.Contains(rows["env"], "FUGARO_GCP_PROJECT=proj-1234") || !strings.Contains(rows["env"], "FUGARO_PROJECT=aurora") {
		t.Errorf("golden env row = %q", rows["env"])
	}
	readme, err := os.ReadFile("testdata/README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "the env names changed in M9a: FUGARO_PROJECT is the project name, the GCP ID is FUGARO_GCP_PROJECT") {
		t.Error("testdata/README.md has no note about the renamed env names")
	}
}

func TestReadProjectMarker(t *testing.T) {
	ctx := context.Background()
	write := func(f *cloud, bucket, body string) {
		t.Helper()
		if err := f.gcs.Bucket(t, bucket).Bucket.WriteAll(ctx, ProjectMarkerObject, []byte(body), nil); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		seed func(f *cloud)
		want *ProjectMarker
	}{
		"no bucket": {func(f *cloud) {}, nil},
		"no object": {func(f *cloud) { f.gcs.AddBucket("runs", testProjectNumber, managed) }, nil},
		"marker": {func(f *cloud) {
			f.gcs.AddBucket("runs", testProjectNumber, managed)
			write(f, "runs", `{"version":1,"name":"aurora","gcp_project":"proj-1234"}`)
		}, &ProjectMarker{Version: 1, Name: "aurora", GCPProject: "proj-1234"}},
		"a perfect mark in another project's bucket": {func(f *cloud) {
			f.gcs.AddBucket("runs", 999, managed)
			write(f, "runs", `{"version":1,"name":"aurora","gcp_project":"proj-1234"}`)
		}, nil},
		"an unlabelled bucket with a mark": {func(f *cloud) {
			f.gcs.AddBucket("runs", testProjectNumber, nil)
			write(f, "runs", `{"version":1,"name":"aurora","gcp_project":"proj-1234"}`)
		}, nil},
		"not json": {func(f *cloud) { f.gcs.AddBucket("runs", testProjectNumber, managed); write(f, "runs", "nope") }, nil},
		"wrong version": {func(f *cloud) {
			f.gcs.AddBucket("runs", testProjectNumber, managed)
			write(f, "runs", `{"version":2,"name":"aurora","gcp_project":"proj-1234"}`)
		}, nil},
		"no name": {func(f *cloud) {
			f.gcs.AddBucket("runs", testProjectNumber, managed)
			write(f, "runs", `{"version":1,"gcp_project":"proj-1234"}`)
		}, nil},
		"oversized": {func(f *cloud) {
			f.gcs.AddBucket("runs", testProjectNumber, managed)
			write(f, "runs", `{"version":1,"name":"aurora","gcp_project":"proj-1234","x":"`+strings.Repeat("a", 5000)+`"}`)
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloud(t)
			tc.seed(f)
			got, err := ReadProjectMarker(ctx, f.c, "runs", testProjectNumber)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, err %v; want %+v", got, err, tc.want)
			}
		})
	}
	if m, err := ReadProjectMarker(ctx, newCloud(t).c, "", testProjectNumber); m != nil || err != nil {
		t.Fatalf("no bucket name: %v, %v", m, err)
	}
}

// The names the one-confirmation allowlist trusts are the ones the code
// produces.
func TestCoverNamesAreTheCodes(t *testing.T) {
	has := func(l []string, v string) bool {
		for _, x := range l {
			if x == v {
				return true
			}
		}
		return false
	}
	for _, r := range []string{RoleLauncher, RoleJobRunner, RoleBuildSubmitter, RoleTagMover, MinterRoleID, "fugaroHistory"} {
		if !has(tf.FugaroRoles, r) {
			t.Errorf("role %s is not in tf.FugaroRoles", r)
		}
	}
	for _, a := range []string{SchedulerServiceAccountID, HistoryAccountID, SignerAccountID} {
		if !has(tf.FugaroAccounts, a) {
			t.Errorf("account %s is not in tf.FugaroAccounts", a)
		}
	}
	if CoordinatorAccountID != tf.CoordinatorAccountID || has(tf.FugaroAccounts, CoordinatorAccountID) {
		t.Errorf("the coordinator's writer %s must be tf.CoordinatorAccountID (%s), its own kind, and not one of tf.FugaroAccounts", CoordinatorAccountID, tf.CoordinatorAccountID)
	}
	// The resident orchestrator is the coordinator's case one step over: one
	// account of its own, granted section 4.3's rows one binding at a time. It
	// must NOT be in tf.FugaroAccounts, because every rule that admits that set
	// admits an account for every job — and this one is never a launcher.
	if OrchestratorAccountID != tf.OrchestratorAccountID || has(tf.FugaroAccounts, OrchestratorAccountID) {
		t.Errorf("the resident orchestrator %s must be tf.OrchestratorAccountID (%s), its own kind, and not one of tf.FugaroAccounts", OrchestratorAccountID, tf.OrchestratorAccountID)
	}
	// The project's build identity (B5, D2301) is one literal in two packages
	// for the reason the coordinator's is: the module creates the account under
	// this ID, this package derives the address from it, and the cover reads a
	// grant's member against its own constant — so a change on one side alone
	// would hand a catalog build an account the cover reads as a stranger. And
	// it is its own kind: the two packages read it as one, which is what keeps
	// a toAccounts row's role (a job's write, here) from reaching it.
	if BuildIdentityAccountID != tf.BuildIdentityAccountID || has(tf.FugaroAccounts, BuildIdentityAccountID) {
		t.Errorf("the project's build identity %s must be tf.BuildIdentityAccountID (%s), its own kind, and not one of tf.FugaroAccounts", BuildIdentityAccountID, tf.BuildIdentityAccountID)
	}
	project := tf.Cover{Projects: []string{"proj-1"}}
	projectGrant := func(role string) *tf.Plan {
		return &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: "m.google_project_iam_member.x", Type: "google_project_iam_member",
			Change: tf.Change{Actions: []string{"create"}, After: map[string]any{"member": "serviceAccount:" + BuildIdentityEmail("proj-1"), "role": role}, AfterUnknown: map[string]any{}}}}}
	}
	// The ONE project-level role it holds, and the one a catalog build cannot
	// run without: Cloud Build writes a build's step logs as the account the
	// build runs as and a catalog build submits with Logging: CLOUD_LOGGING_ONLY
	// (B6's third review found the build refused, or every step log lost, by an
	// account holding no roles/logging.logWriter). The role is project-wide
	// because Cloud Logging offers the write no narrower.
	if got := project.NotCovered(projectGrant("roles/logging.logWriter"), nil); len(got) != 0 {
		t.Errorf("roles/logging.logWriter to the build identity is not covered: %v — a build that names a user-specified service account is written to Cloud Logging as that account, so the identity has to hold the role", got)
	}
	// ... and every OTHER project role stays refused: its reach is the
	// credentials service's invoker bit, that one logging role, and the rows
	// whose own resource names it.
	if got := project.NotCovered(projectGrant("roles/datastore.user"), nil); len(got) == 0 {
		t.Error("a project role to the build identity is covered: its whole reach is the credentials service's invoker bit and the one logging role its own step logs need, and every other row's role is refused")
	}
	c := tf.Cover{Projects: []string{"proj-1"}}
	for _, id := range []string{testutil.ServiceAccountNamed("acme-web", "web"), legacyBuildAccountID("acme-web")} {
		if p := &(tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: "m.google_project_iam_member.x", Type: "google_project_iam_member",
			Change: tf.Change{Actions: []string{"create"}, After: map[string]any{"member": "serviceAccount:" + id + "@proj-1.iam.gserviceaccount.com", "role": "roles/logging.logWriter"}, AfterUnknown: map[string]any{}}}}}); len(c.NotCovered(p, nil)) != 0 {
			t.Errorf("%s: %v", id, c.NotCovered(p, nil))
		}
	}
}
