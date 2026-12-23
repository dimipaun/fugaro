package infra

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	scheduler "google.golang.org/api/cloudscheduler/v1"
	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/tf"
)

const rdGCP = "proj-1234"

// teardownState is a state document of resources written as address, type and
// values.
func teardownState(t *testing.T, resources ...[3]string) string {
	t.Helper()
	var rs []map[string]any
	for _, r := range resources {
		rs = append(rs, map[string]any{"address": r[0], "mode": "managed", "type": r[1], "values": json.RawMessage(r[2])})
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"child_modules": []any{map[string]any{"resources": rs}}}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type teardownRig struct {
	in    rootDestroy
	run   *gcpfake.Run
	gcs   *gcpfake.GCS
	sched *gcpfake.Scheduler
	log   string
	// script is the fake terraform's; a test may change it before destroying.
	script map[string]any
}

const (
	rdJob  = `module.installation.google_cloud_run_v2_job.history[0]`
	rdDB   = `module.firebase.google_firebase_database_instance.this`
	rdUser = `module.installation.google_project_iam_member.launcher["user:a@example.com"]`
	rdOurs = `module.firebase.google_project_iam_member.history_database`
)

// scriptedDelete is a fake plan that deletes one resource.
func scriptedDelete(typ, before string) map[string]any {
	return map[string]any{"stdout": `{"format_version":"1.2","resource_changes":[{"address":"x.y","mode":"managed","type":"` +
		typ + `","change":{"actions":["delete"],"before":` + before + `}}]}`}
}

// newTeardownRig is an installation with an installation, a firebase, a legacy
// repository and a managed state, on a fake terraform.
func newTeardownRig(t *testing.T) *teardownRig {
	t.Helper()
	ctx := context.Background()
	bin := filepath.Join(t.TempDir(), "terraform")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/dimipaun/fugaro/internal/infra/tf/faketerraform").CombinedOutput(); err != nil {
		t.Fatalf("building the fake terraform: %v\n%s", err, out)
	}
	r := &teardownRig{run: gcpfake.NewRun(t), gcs: gcpfake.NewGCS(t), sched: gcpfake.NewScheduler(t), log: filepath.Join(t.TempDir(), "calls.jsonl")}
	crmFake := gcpfake.NewCRM(t)
	crmFake.AddProject(rdGCP, 42)
	r.gcs.AddProject(rdGCP, 42)
	for _, b := range []string{"fugaro-tfstate-" + rdGCP, "fugaro-managed-tfstate-" + rdGCP} {
		r.gcs.AddBucket(b, 42, map[string]string{"fugaro": "tfstate"})
	}
	for _, o := range []string{"fugaro/installation", "fugaro/firebase", "fugaro/repos/acme-0123456789abcdef"} {
		r.gcs.Put("fugaro-tfstate-"+rdGCP, o+"/default.tfstate", []byte("{}"))
	}
	r.gcs.Put("fugaro-managed-tfstate-"+rdGCP, "fugaro/managed/default.tfstate", []byte("{}"))
	r.run.AddJob("fugaro-history", "1", "512Mi")

	sa := [3]string{"module.installation.google_service_account.history", "google_service_account", `{"email":"history@proj-1234.iam.gserviceaccount.com"}`}
	r.script = map[string]any{
		"show -json@installation": map[string]any{"stdout": teardownState(t, sa,
			[3]string{rdJob, "google_cloud_run_v2_job", `{"project":"proj-1234","location":"us-east5","name":"fugaro-history","deletion_protection":true}`},
			[3]string{rdUser, "google_project_iam_member", `{"project":"proj-1234","role":"roles/run.invoker","member":"user:a@example.com"}`},
			[3]string{"module.installation.google_cloud_scheduler_job.orchestrator_tick[0]", "google_cloud_scheduler_job", `{"project":"proj-1234","region":"us-east5","name":"fugaro-tick"}`})},
		"show -json@firebase": map[string]any{"stdout": teardownState(t,
			[3]string{rdDB, "google_firebase_database_instance", `{"project":"proj-1234","instance_id":"proj-1234-default-rtdb"}`},
			[3]string{rdOurs, "google_project_iam_member", `{"project":"proj-1234","role":"roles/firebasedatabase.admin","member":"serviceAccount:history@proj-1234.iam.gserviceaccount.com"}`})},
		"show -json": map[string]any{"stdout": teardownState(t)},
		"plan":       map[string]any{"exit": 2},
		"show":       scriptedDelete("google_project_iam_member", `{"member":"serviceAccount:history@proj-1234.iam.gserviceaccount.com"}`),
	}
	opts := func(url string) []option.ClientOption {
		return []option.ClientOption{option.WithEndpoint(url), option.WithoutAuthentication()}
	}
	c := &Clients{}
	var err error
	if c.Run, err = run.NewService(ctx, opts(r.run.URL+"/")...); err != nil {
		t.Fatal(err)
	}
	if c.CRM, err = crm.NewService(ctx, opts(crmFake.URL+"/")...); err != nil {
		t.Fatal(err)
	}
	if c.Storage, err = storage.NewService(ctx, opts(r.gcs.URL+"/storage/v1/")...); err != nil {
		t.Fatal(err)
	}
	if c.Scheduler, err = scheduler.NewService(ctx, opts(r.sched.URL+"/")...); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	r.in = rootDestroy{c: c, gcpProject: rdGCP, region: "us-east5", workdir: t.TempDir(),
		stateBucket: "fugaro-tfstate-" + rdGCP, managedStateBucket: "fugaro-managed-tfstate-" + rdGCP,
		terraform: func(w *Workdir) (*tf.TF, error) {
			env, err := tf.Env(os.Environ(), w.Dir, cache)
			if err != nil {
				return nil, err
			}
			script, err := json.Marshal(r.script)
			if err != nil {
				return nil, err
			}
			return tf.New(bin, w.Root, append(env, "FAKE_TERRAFORM_LOG="+r.log, "FAKE_TERRAFORM_SCRIPT="+string(script)))
		}}
	return r
}

// calls are the terraform invocations, as "<root> <args>".
func (r *teardownRig) calls(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(r.log)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var c struct {
			Args []string `json:"args"`
			Dir  string   `json:"dir"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.Base(c.Dir)+" "+strings.Join(c.Args, " "))
	}
	return out
}

func (r *teardownRig) destroy(t *testing.T) []string {
	t.Helper()
	left, err := destroyRootsFromState(context.Background(), r.in)
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func withPrefix(calls []string, sub string) []string {
	var out []string
	for _, c := range calls {
		if root, args, _ := strings.Cut(c, " "); strings.HasPrefix(args, sub) {
			out = append(out, root)
		}
	}
	return out
}

func TestTeardownDestroysEveryRootFromState(t *testing.T) {
	r := newTeardownRig(t)
	r.destroy(t)
	calls := r.calls(t)
	want := []string{"managed", "acme-0123456789abcdef", "firebase", "installation"}
	for _, sub := range []string{"plan -destroy", "apply"} {
		if got := withPrefix(calls, sub); !slices.Equal(got, want) {
			t.Errorf("%s in %v, want %v", sub, got, want)
		}
	}
	main, err := os.ReadFile(filepath.Join(r.in.workdir, "installation", "installation", "main.tf"))
	if err != nil || strings.Contains(string(main), "\nresource ") || strings.Contains(string(main), "\nmodule ") {
		t.Errorf("the destroy root declares something: %v\n%s", err, main)
	}

	// Only the firebase root, as for a separate Firebase project.
	r = newTeardownRig(t)
	r.in.only = []string{"firebase"}
	r.destroy(t)
	if got := withPrefix(r.calls(t), "apply"); !slices.Equal(got, []string{"firebase"}) {
		t.Errorf("apply in %v", got)
	}

	// A state nobody knows destroys nothing.
	r = newTeardownRig(t)
	r.gcs.Put(r.in.stateBucket, "other/default.tfstate", []byte("{}"))
	if _, err := destroyRootsFromState(context.Background(), r.in); err == nil {
		t.Error("an unknown state is accepted")
	}
	if len(r.run.JobDeletes()) != 0 {
		t.Error("a job was deleted")
	}
}

func TestTeardownDeletesProtectedJobsThroughTheAPI(t *testing.T) {
	r := newTeardownRig(t)
	r.destroy(t)
	if got := r.run.JobDeletes(); !slices.Equal(got, []string{"fugaro-history"}) || r.run.HasJob("fugaro-history") {
		t.Errorf("deleted %v", got)
	}
	calls := strings.Join(r.calls(t), "\n")
	rm := strings.Index(calls, rdJob)
	if rm < 0 || rm > strings.Index(calls, "installation plan -destroy") {
		t.Errorf("the job did not leave the state before the destroy:\n%s", calls)
	}
	// A job already gone counts as done.
	r.destroy(t)
}

func TestTeardownLeavesWhatSetupAdopted(t *testing.T) {
	r := newTeardownRig(t)
	left := strings.Join(r.destroy(t), "\n")
	for _, want := range []string{"Realtime Database proj-1234-default-rtdb", "Firestore default database of proj-1234", "user:a@example.com"} {
		if !strings.Contains(left, want) {
			t.Errorf("left does not name %q:\n%s", want, left)
		}
	}
	if strings.Contains(left, "history@") {
		t.Errorf("a grant to Fugaro's own account is left:\n%s", left)
	}
	var removed []string
	for _, c := range r.calls(t) {
		if _, args, _ := strings.Cut(c, " "); strings.HasPrefix(args, "state rm") {
			removed = append(removed, c)
		}
	}
	all := strings.Join(removed, "\n")
	if !strings.Contains(all, rdDB) || !strings.Contains(all, rdUser) || strings.Contains(all, rdOurs) {
		t.Errorf("state rm:\n%s", all)
	}
}

func TestTeardownPausesTheOrchestratorTick(t *testing.T) {
	r := newTeardownRig(t)
	ctx := context.Background()
	plan, err := planRootDestroy(ctx, r.in)
	if err != nil {
		t.Fatal(err)
	}
	full := "projects/proj-1234/locations/us-east5/jobs/fugaro-tick"
	r.sched.SetJob(rdGCP, "us-east5", "fugaro-tick", "https://example.invalid", "tick@example.invalid")
	r.sched.SetState(full, "ENABLED")
	pause := func() {
		t.Helper()
		if err := pauseOrchestratorTick(ctx, r.in.c, plan.tick.project, plan.tick.region, plan.tick.name); err != nil {
			t.Fatal(err)
		}
	}
	pause()
	pause() // a rerun finds it paused
	if got := r.sched.Paused(); !slices.Equal(got, []string{full}) {
		t.Errorf("paused %v", got)
	}
	// Gone, or none at all, is done.
	if err := pauseOrchestratorTick(ctx, r.in.c, rdGCP, "us-east5", "gone"); err != nil {
		t.Error(err)
	}
	if err := pauseOrchestratorTick(ctx, r.in.c, "", "", ""); err != nil {
		t.Error(err)
	}
}

func TestTeardownRefusesAnUnlistedTypeInTheState(t *testing.T) {
	r := newTeardownRig(t)
	r.script["show -json@managed"] = map[string]any{"stdout": teardownState(t,
		[3]string{"google_sql_database_instance.x", "google_sql_database_instance", `{}`})}
	if _, err := destroyRootsFromState(context.Background(), r.in); err == nil || !strings.Contains(err.Error(), "google_sql_database_instance") {
		t.Errorf("err %v", err)
	}
	calls := r.calls(t)
	if len(withPrefix(calls, "apply")) != 0 || len(withPrefix(calls, "state rm")) != 0 || len(r.run.JobDeletes()) != 0 {
		t.Errorf("something changed: %v", calls)
	}
}

func TestTeardownRefusesAPlanThatDeletesWhatIsLeft(t *testing.T) {
	for name, del := range map[string][2]string{
		"unlisted type": {"google_sql_database_instance", `{}`},
		"database":      {"google_firebase_database_instance", `{}`},
		"other's grant": {"google_project_iam_member", `{"member":"user:a@example.com"}`},
		"protected job": {"google_cloud_run_v2_job", `{"deletion_protection":true}`},
		"disabling API": {"google_project_service", `{"disable_on_destroy":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTeardownRig(t)
			r.script["show"] = scriptedDelete(del[0], del[1])
			if _, err := destroyRootsFromState(context.Background(), r.in); err == nil || !strings.Contains(err.Error(), "x.y") {
				t.Errorf("err %v", err)
			}
			if got := withPrefix(r.calls(t), "apply"); len(got) != 0 {
				t.Errorf("applied in %v", got)
			}
		})
	}
}

func TestTeardownFirebaseRootUsesItsOwnProject(t *testing.T) {
	r := newTeardownRig(t)
	r.in.firebaseProject = "fb-5678"
	r.destroy(t)
	for root, want := range map[string]string{"firebase": "fb-5678", "installation": rdGCP} {
		b, err := os.ReadFile(filepath.Join(r.in.workdir, root, root, VarsFile))
		var vars map[string]string
		if err == nil {
			err = json.Unmarshal(b, &vars)
		}
		if err != nil || vars["project"] != want {
			t.Errorf("%s: project %q, want %q (%v)", root, vars["project"], want, err)
		}
	}
}

func TestTeardownRefusesAStateThatWouldDisableAnAPI(t *testing.T) {
	r := newTeardownRig(t)
	r.script["show -json@managed"] = map[string]any{"stdout": teardownState(t,
		[3]string{"google_project_service.x", "google_project_service", `{"disable_on_destroy":true}`})}
	if _, err := destroyRootsFromState(context.Background(), r.in); err == nil || !strings.Contains(err.Error(), "disable_on_destroy") {
		t.Errorf("err %v", err)
	}
	if calls := r.calls(t); len(withPrefix(calls, "apply")) != 0 || len(r.run.JobDeletes()) != 0 {
		t.Errorf("something changed: %v", calls)
	}
}

func TestTeardownPlanRefusesAnotherProjectsBucket(t *testing.T) {
	r := newTeardownRig(t)
	r.gcs.AddBucket("theirs", 42, map[string]string{"fugaro": "managed", "fugaro_project": "borealis"})
	r.script["show -json@installation"] = map[string]any{"stdout": teardownState(t,
		[3]string{"google_storage_bucket.runs", "google_storage_bucket", `{"name":"theirs"}`})}
	crmFake := gcpfake.NewCRM(t)
	crmFake.AddProject(rdGCP, 42)
	var err error
	if r.in.c.CRM, err = crm.NewService(context.Background(), option.WithEndpoint(crmFake.URL+"/"), option.WithoutAuthentication()); err != nil {
		t.Fatal(err)
	}
	_, err = PlanTeardown(context.Background(), TeardownInput{Clients: r.in.c, Project: "acme", GCPProject: rdGCP, Region: "us-east5",
		StateBucket: r.in.stateBucket, ManagedStateBucket: r.in.managedStateBucket, Workdir: r.in.workdir, Terraform: r.in.terraform})
	if err == nil || !strings.Contains(err.Error(), "borealis") {
		t.Errorf("err %v", err)
	}
}
