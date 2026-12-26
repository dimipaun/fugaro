package cli

//fugaro:labels project

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/runindex"
)

const (
	e2eGCP        = "proj-1234"
	e2eRunsBucket = "fugaro-runs-" + e2eGCP
	e2eStateTFB   = "fugaro-tfstate-" + e2eGCP
)

type destroyE2E struct {
	*destroyRig
	gcs   *gcpfake.GCS
	crm   *gcpfake.CRM
	fs    *gcpfake.Firestore
	sched *gcpfake.Scheduler
	sm    *gcpfake.Secrets
	log   string
	// script is the fake terraform's, written by save.
	script map[string]any
	dir    string
}

// newDestroyE2E is destroyRig with the real teardown over fakes: a project
// with an installation state, its two buckets and Fugaro's data.
func newDestroyE2E(t *testing.T) *destroyE2E {
	t.Helper()
	oldP, oldQ, oldA, oldC := planTeardown, quiesce, applyTeardown, teardownClients
	r := &destroyE2E{destroyRig: newDestroyRig(t), gcs: gcpfake.NewGCS(t), crm: gcpfake.NewCRM(t),
		fs: gcpfake.NewFirestore(t), sched: gcpfake.NewScheduler(t), sm: gcpfake.NewSecrets(t), dir: t.TempDir()}
	planTeardown, quiesce, applyTeardown, teardownClients = oldP, oldQ, oldA, oldC

	idle := gcpfake.NewRun(t).URL
	eps := "endpoints: { no_auth: true, run: " + idle + "/, secret_manager: " + r.sm.URL + "/, logging: " + idle + "/, iam: " + idle +
		"/, artifact_registry: " + idle + "/, firebase_rules: " + idle + "/, storage: " + r.gcs.URL + "/storage/v1/, resource_manager: " +
		r.crm.URL + "/, cloud_scheduler: " + r.sched.URL + "/, firestore: " + r.fs.URL + " }\n"
	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.path, []byte(strings.Replace(string(data), "endpoints: { no_auth: true }\n", eps, 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	r.crm.AddProject(e2eGCP, 42)
	r.gcs.AddProject(e2eGCP, 42)
	r.gcs.AddBucket(e2eRunsBucket, 42, map[string]string{"fugaro": "managed"})
	r.gcs.Put(e2eRunsBucket, "runs/x", []byte("x"))
	r.gcs.AddBucket(e2eStateTFB, 42, map[string]string{"fugaro": "tfstate"})
	r.gcs.Put(e2eStateTFB, "fugaro/installation/default.tfstate", []byte(`{"version":4}`))
	r.f.db.Set("runs/a", map[string]any{"b": 1})
	r.fs.Set(infra.FirestoreMetaCollection, infra.FirestoreMarkDoc, map[string]any{"managed_by": "fugaro", "version": infra.FirestoreMarkVersion, "project": "aurora", "gcp_project": e2eGCP, "firebase_project": e2eGCP})
	r.fs.Set(runindex.EntriesCollection, "one", map[string]any{"x": 1})
	r.sched.SetJob(e2eGCP, "us-east5", "fugaro-tick", "https://example.invalid", "tick@example.invalid")
	r.sched.SetState("projects/"+e2eGCP+"/locations/us-east5/jobs/fugaro-tick", "ENABLED")

	resource := func(address, typ string, values map[string]any) map[string]any {
		return map[string]any{"address": address, "mode": "managed", "type": typ, "values": values}
	}
	state, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{"resources": []any{
		resource("google_storage_bucket.runs", "google_storage_bucket", map[string]any{"name": e2eRunsBucket}),
		resource("google_cloud_scheduler_job.orchestrator_tick", "google_cloud_scheduler_job", map[string]any{"project": e2eGCP, "region": "us-east5", "name": "fugaro-tick"}),
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	r.log = filepath.Join(r.dir, "calls.jsonl")
	r.script = map[string]any{
		"show -json": map[string]any{"stdout": string(state)},
		"plan":       map[string]any{"exit": 2},
		"show":       map[string]any{"stdout": `{"format_version":"1.2","resource_changes":[]}`},
	}
	r.save(t)
	wrapper := "#!/bin/sh\nFAKE_TERRAFORM_LOG='" + r.log + "' FAKE_TERRAFORM_SCRIPT=\"$(cat '" + r.dir + "/script.json')\" exec '" + fakeTerraform(t) + "' \"$@\"\n"
	// After an apply, call the URL a test left in the file "hook".
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Fatal(err)
	}
	wrapper = strings.Replace(wrapper, "exec '", "'", 1) + "rc=$?\nif [ \"$1\" = apply ] && [ -f '" + r.dir + "/hook' ]; then '" + curl +
		"' -s \"$(cat '" + r.dir + "/hook')\" >/dev/null; fi\nexit $rc\n"
	if err := os.WriteFile(filepath.Join(r.dir, "terraform"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", r.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return r
}

func (r *destroyE2E) save(t *testing.T) {
	t.Helper()
	b, err := json.Marshal(r.script)
	if err == nil {
		err = os.WriteFile(filepath.Join(r.dir, "script.json"), b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// buckets are the ones still there.
func (r *destroyE2E) buckets(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, name := range []string{e2eRunsBucket, e2eStateTFB} {
		if r.get(t, "/storage/v1/b/"+name, nil) == http.StatusOK {
			out = append(out, name)
		}
	}
	return out
}

func (r *destroyE2E) get(t *testing.T, path string, into any) int {
	t.Helper()
	resp, err := http.Get(r.gcs.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func (r *destroyE2E) applies(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(r.log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), `"args":["apply"`)
}

func (r *destroyE2E) data(t *testing.T) (rtdb, firestore bool) {
	t.Helper()
	return r.f.db.Value("runs") != nil, len(r.fs.IDs(runindex.EntriesCollection)) > 0
}

func (r *destroyE2E) destroyed(t *testing.T) string {
	t.Helper()
	out, err := r.run(t, "proj-1234\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(r.path); !os.IsNotExist(err) {
		t.Errorf("the config is still there: %v", err)
	}
	return out
}

func TestProjectDestroyCreatedEndToEnd(t *testing.T) {
	r := newDestroyE2E(t)
	r.crm.SetLabels(e2eGCP, map[string]string{"fugaro_created": "true", "fugaro_managed": "true"})
	r.gcs.Put(e2eRunsBucket, "fugaro/managed.json", []byte(`{"version":1,"gcp_project":"`+e2eGCP+`"}`))
	out := r.destroyed(t)
	if !strings.Contains(out, "pending deletion") || r.applies(t) != 0 {
		t.Errorf("applies %d\n%s", r.applies(t), out)
	}
	if got := r.sched.Paused(); len(got) != 1 {
		t.Errorf("paused %v", got)
	}
}

func TestProjectDestroyInstalledEndToEnd(t *testing.T) {
	r := newDestroyE2E(t)
	// The fake fails the test if a value is ever read.
	var mine []string
	for _, s := range []struct {
		id     string
		labels map[string]string
	}{
		{gcp.ProjectSecretID("aurora", "token"), map[string]string{"fugaro": "managed", "fugaro_project": "aurora", "fugaro_secret": "token"}},
		{"fugaro_u_123_claude-oauth-token", map[string]string{"fugaro_scope": "user", "fugaro_owner_sub": "123"}},
	} {
		r.sm.SeedShape(s.id, s.labels, map[string]string{intake.AnnotationCreatedBy: "a@example.com"}, []byte("x"))
		mine = append(mine, s.id)
	}
	theirs := gcp.ProjectSecretID("borealis", "token")
	r.sm.Seed(theirs, map[string]string{"fugaro": "managed", "fugaro_project": "borealis", "fugaro_secret": "token"}, []byte("x"))
	r.sm.Seed("my-token", nil, []byte("x"))
	out := r.destroyed(t)
	slices.Sort(mine)
	if got := r.sm.Deleted(); !slices.Equal(got, mine) {
		t.Errorf("deleted %v, want %v", got, mine)
	}
	for _, want := range []string{"secrets: " + strings.Join(mine, ", "), "the secret " + theirs + ", not shown"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if want := "Fugaro's data in the Realtime Database and Firestore of proj-1234 is deleted"; !strings.Contains(out, want) {
		t.Errorf("no %q in\n%s", want, out)
	}
	db, fs := r.data(t)
	if got := r.buckets(t); !slices.Equal(got, []string{e2eRunsBucket}) || db || fs || r.applies(t) != 1 {
		t.Errorf("buckets %v, data %v %v, applies %d", got, db, fs, r.applies(t))
	}
	if r.f.db.Value(budget.PathMark) != nil {
		t.Error("the mark is left")
	}
}

// The order, seen from a failure at the roots: the buckets are already empty,
// the data and the state bucket are still there, and so is the config.
func TestProjectDestroyCloudFailureKeepsTheConfig(t *testing.T) {
	r := newDestroyE2E(t)
	r.script["apply"] = map[string]any{"exit": 1, "stderr": "quota"}
	r.save(t)
	out, err := r.run(t, "proj-1234\n")
	if err == nil || !strings.Contains(err.Error(), "config is kept") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	db, fs := r.data(t)
	if got := r.buckets(t); len(got) != 2 || !db || !fs {
		t.Errorf("buckets %v, data %v %v", got, db, fs)
	}
	var left struct{ Items []any }
	if r.get(t, "/storage/v1/b/"+e2eRunsBucket+"/o?versions=true", &left); len(left.Items) != 0 {
		t.Errorf("%d objects left in the runs bucket", len(left.Items))
	}
	if _, err := os.Stat(r.path); err != nil {
		t.Error(err)
	}
}

func TestProjectDestroyRetryAfterAPartialFailure(t *testing.T) {
	r := newDestroyE2E(t)
	r.script["apply"] = map[string]any{"exit": 1, "stderr": "quota"}
	r.save(t)
	if _, err := r.run(t, "proj-1234\n"); err == nil {
		t.Fatal("no failure")
	}
	delete(r.script, "apply")
	r.save(t)
	r.destroyed(t)
	db, fs := r.data(t)
	if got := r.buckets(t); !slices.Equal(got, []string{e2eRunsBucket}) || db || fs {
		t.Errorf("buckets %v, data %v %v", got, db, fs)
	}
}

func TestProjectDestroyRefusesUnderAnUpdatesLease(t *testing.T) {
	r := newDestroyE2E(t)
	r.gcs.Put(e2eStateTFB, infra.UpdateLeaseObject, []byte(`{"holder":{"host":"builder-7","pid":1,"command":"fugaro update"}}`))
	out, err := r.run(t, "proj-1234\n")
	if err == nil || !strings.Contains(err.Error(), "holds the update lease") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	db, fs := r.data(t)
	var runs struct{ Items []any }
	r.get(t, "/storage/v1/b/"+e2eRunsBucket+"/o", &runs)
	if !db || !fs || len(runs.Items) != 1 || len(r.sched.Paused()) != 0 {
		t.Errorf("something changed: data %v %v, objects %d, applies %d", db, fs, len(runs.Items), r.applies(t))
	}
	if _, err := os.Stat(r.path); err != nil {
		t.Error(err)
	}
}

func TestProjectDestroyStopsWhenTheLeaseIsLost(t *testing.T) {
	r := newDestroyE2E(t)
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		r.gcs.Put(e2eStateTFB, infra.UpdateLeaseObject, []byte(`{"holder":{"command":"fugaro update"}}`))
	}))
	t.Cleanup(hook.Close)
	if err := os.WriteFile(filepath.Join(r.dir, "hook"), []byte(hook.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, "proj-1234\n")
	if err == nil || !strings.Contains(err.Error(), "update lease") || r.applies(t) != 1 {
		t.Fatalf("applies %d, err = %v\n%s", r.applies(t), err, out)
	}
	db, fs := r.data(t)
	if got := r.buckets(t); len(got) != 2 || !db || !fs {
		t.Errorf("buckets %v, data %v %v", got, db, fs)
	}
	if _, err := os.Stat(r.path); err != nil {
		t.Error(err)
	}
}

func TestProjectDestroyRefusesAnotherInstallationsFirestore(t *testing.T) {
	r := newDestroyE2E(t)
	r.fs.Set(infra.FirestoreMetaCollection, infra.FirestoreMarkDoc, map[string]any{"managed_by": "fugaro", "version": infra.FirestoreMarkVersion,
		"project": "borealis", "gcp_project": e2eGCP, "firebase_project": e2eGCP})
	out, err := r.run(t, "proj-1234\n")
	if err == nil || !strings.Contains(err.Error(), "Firestore is marked") || strings.Contains(out, "Type the") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	db, fs := r.data(t)
	if got := r.buckets(t); len(got) != 2 || !db || !fs || len(r.sched.Paused()) != 0 {
		t.Errorf("something changed: buckets %v, data %v %v", got, db, fs)
	}
}

func TestProjectDestroyCreatedWithSeparateFirebaseEndToEnd(t *testing.T) {
	const fb = "fb-5678"
	r := newDestroyE2E(t)
	cfg, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.path, []byte(strings.Replace(string(cfg), "firebase_project: proj-1234", "firebase_project: "+fb, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	r.crm.SetLabels(e2eGCP, map[string]string{"fugaro_created": "true", "fugaro_managed": "true"})
	r.gcs.Put(e2eRunsBucket, "fugaro/managed.json", []byte(`{"version":1,"gcp_project":"`+e2eGCP+`"}`))
	r.gcs.Put(e2eStateTFB, "fugaro/firebase/default.tfstate", []byte("{}"))
	r.fs.Set(infra.FirestoreMetaCollection, infra.FirestoreMarkDoc, map[string]any{"managed_by": "fugaro", "version": infra.FirestoreMarkVersion,
		"project": "aurora", "gcp_project": e2eGCP, "firebase_project": fb})
	out, err := r.run(t, fb+"\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"Terraform roots: firebase\n", "Firestore of " + fb + " is deleted", "pending deletion", "delete the Firebase project " + fb} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	db, fs := r.data(t)
	if db || fs || r.applies(t) != 1 || len(r.buckets(t)) != 2 {
		t.Errorf("data %v %v, applies %d, buckets %v", db, fs, r.applies(t), r.buckets(t))
	}
}

// A lease lost while the secrets go leaves the state bucket.
func TestProjectDestroyChecksTheLeaseBeforeTheStateBuckets(t *testing.T) {
	r := newDestroyE2E(t)
	id := gcp.ProjectSecretID("aurora", "token")
	r.sm.Seed(id, map[string]string{"fugaro": "managed", "fugaro_project": "aurora", "fugaro_secret": "token"}, []byte("x"))
	r.sm.OnDelete = func(string) {
		r.gcs.Put(e2eStateTFB, infra.UpdateLeaseObject, []byte(`{"holder":{"command":"fugaro update"}}`))
	}
	out, err := r.run(t, "proj-1234\n")
	if err == nil || !strings.Contains(err.Error(), "update lease") || !slices.Equal(r.sm.Deleted(), []string{id}) {
		t.Fatalf("deleted %v, err = %v\n%s", r.sm.Deleted(), err, out)
	}
	if got := r.buckets(t); len(got) != 2 {
		t.Errorf("buckets %v", got)
	}
	if _, err := os.Stat(r.path); err != nil {
		t.Error(err)
	}
}
