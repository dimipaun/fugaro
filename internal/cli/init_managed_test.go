package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	crm "google.golang.org/api/cloudresourcemanager/v1"
	apistorage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
)

// The gate at the call site, which internal/infra/managed's own test cannot
// pin: managed.WriteMarker trusts its created argument, and this is the one
// place that argument is read off a run — init's r.res.Created, or a creation
// the run resumed (fugaro_created=true, see (c')). A run that neither created
// nor resumed a project must write no marker, whatever else it did; the
// mutation this exists to catch is dropping that check and marking the project
// the run installs into (r.res.Created = r.gcpProject in markCreated), which in
// production would mark every installation an ordinary converge touches
// — fugaro's own, belong, the owner's — as managed, and turn the
// confirmations off for them (design D73: adding Firebase to a project is
// never what makes it managed).
//
// The bucket is seeded in every case, labelled and numbered as the
// installation's own, so a mutation that writes really does write: what is
// asserted is the gate, not the bucket check.
func TestMarkCreatedWritesOnlyForACreationThisRunCreatedOrResumed(t *testing.T) {
	// (a) The ordinary run of an existing installation: no project created,
	// and none of the buckets gets the object.
	t.Run("an existing installation", func(t *testing.T) {
		r := newInitRig(t)
		r.markedRuns(t, initProjectName, initProject)
		fakeTerminal(t)
		if _, _, err := executeStdin(t, initProjectName+"\n", "setup"); err != nil {
			t.Fatal(err)
		}
		noMarkerWrite(t, r.gcs, initRunsBucket)
	})

	// (b) update --firebase-project: Firebase is added to a project that already
	// exists, which this run did not create.
	t.Run("update --firebase-project on an existing project", func(t *testing.T) {
		r := newFBRig(t)
		r.markedRuns(t, initProjectName, initProject)
		fakeTerminal(t)
		if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
			t.Fatal(err)
		}
		noMarkerWrite(t, r.gcs, initRunsBucket)
		if n := len(r.crm.Creates()); n != 0 {
			t.Errorf("%d project(s) created: this run must not have created one", n)
		}
	})

	// (c) --create-project: exactly one, about the project this run
	// created, in that project's own runs bucket. The positive case, so the
	// two above cannot pass by the object being unwritable.
	t.Run("--create-project", func(t *testing.T) {
		r := newProjectRig(t)
		bucket := "fugaro-runs-" + newProj
		// The created project, as the fakes know one the run creates through
		// projects.create: its number is the fake's first, and the bucket the
		// fact goes into has to be numbered with it (WriteMarker proves the
		// bucket against it).
		r.gcs.AddProject(newProj, gcpfake.FirstCreatedProjectNumber)
		r.gcs.AddBucket(bucket, gcpfake.FirstCreatedProjectNumber, managedBucketLabels)
		// The created project's own runs bucket, as the installation would
		// name it: init's owner() and Task 0.2's read of the fact both look
		// for the default name (init_review.go:183), and markCreated writes
		// nowhere else.
		roles := map[string]string{}
		for _, r := range []string{"launcher", "job_runner", "build_submitter", "tag_mover"} {
			roles[r] = "projects/" + newProj + "/roles/fugaro" + strings.ToUpper(r[:1]) + r[1:]
		}
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
			"runs_bucket":               bucket,
			"registry_host":             "us-east5-docker.pkg.dev/" + newProj,
			"scheduler_service_account": "fugaro-scheduler@" + newProj + ".iam.gserviceaccount.com",
			"role_ids":                  roles,
		})}
		r.save(t)
		r.bill.AddAccount(billingAcc, true)
		out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n"+initProjectName+"\n", "--create-project", "--link-billing", billingAcc, "--display-name", "Fugaro New")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if n := len(r.crm.Creates()); n != 1 {
			t.Fatalf("%d project(s) created:\n%s", n, out)
		}
		b, ok := markerAt(t, r.gcs, bucket)
		if !ok {
			t.Fatalf("no %s in gs://%s after the run that created the project:\n%s", managed.MarkerObject, bucket, out)
		}
		// The fact records the budget this run created the alert with: the
		// defaults, since a run that creates the project has no installation
		// whose figures the flags could leave to (D2211, D2212, T2a).
		if want := defaultCreationFact(newProj); b != want {
			t.Errorf("gs://%s/%s = %s, want %s", bucket, managed.MarkerObject, b, want)
		}
		if strings.Contains(out, "no alert was created") {
			t.Errorf("the run says it created no alert, and the account it links is the one its budget block is on:\n%s", out)
		}
		// And the other half of the same fact, written by the same step
		// (Task 3.0): the label on the project itself, which the read
		// requires. Both, or the project is not managed at all.
		if got := r.crm.Labels(newProj)[managed.ProjectLabelKey]; got != managed.ProjectLabelValue {
			t.Errorf("%s on the created project %s = %q, want %q: the run that creates a project writes both halves of the fact", managed.ProjectLabelKey, newProj, got, managed.ProjectLabelValue)
		}
	})

	// (c'') The label write refused: the project can be read and not written
	// (no resourcemanager.projects.update — the shape every credential a run
	// holds is in), so the object lands and the label does not. It is the one
	// state where the two halves disagree, and what it must not do is report
	// the project as marked: the read answers "not managed" for a project
	// with the object and no label, so a run that said it marked one would be
	// telling the operator that confirmations are skipped for a project they
	// are not.
	t.Run("--create-project with the label refused", func(t *testing.T) {
		r := newProjectRig(t)
		bucket := "fugaro-runs-" + newProj
		r.gcs.AddProject(newProj, gcpfake.FirstCreatedProjectNumber)
		r.gcs.AddBucket(bucket, gcpfake.FirstCreatedProjectNumber, managedBucketLabels)
		roles := map[string]string{}
		for _, r := range []string{"launcher", "job_runner", "build_submitter", "tag_mover"} {
			roles[r] = "projects/" + newProj + "/roles/fugaro" + strings.ToUpper(r[:1]) + r[1:]
		}
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
			"runs_bucket":               bucket,
			"registry_host":             "us-east5-docker.pkg.dev/" + newProj,
			"scheduler_service_account": "fugaro-scheduler@" + newProj + ".iam.gserviceaccount.com",
			"role_ids":                  roles,
		})}
		r.save(t)
		r.bill.AddAccount(billingAcc, true)
		r.crm.DenyUpdate(newProj)
		out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n"+initProjectName+"\n", "--create-project", "--link-billing", billingAcc, "--display-name", "Fugaro New")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if _, ok := markerAt(t, r.gcs, bucket); !ok {
			t.Fatalf("no %s in gs://%s: the object is written first and this run wrote it\n%s", managed.MarkerObject, bucket, out)
		}
		if got := r.crm.Labels(newProj)[managed.ProjectLabelKey]; got != "" {
			t.Errorf("%s on %s = %q, want it unwritten: the API refused the update", managed.ProjectLabelKey, newProj, got)
		}
		if !strings.Contains(out, "not marked as managed") {
			t.Errorf("the run did not say the project is unmarked, and the read answers \"not managed\" for it:\n%s", out)
		}
		if strings.Contains(out, "recorded that this run created project "+newProj) {
			t.Errorf("the run reported a project marked when only half the fact was written:\n%s", out)
		}
		// And the state bucket is set up anyway: it is D77's, what an apply
		// under the deployer needs, and markCreated is its only writer in the
		// tree — a later run creates no project and returns before it. So a
		// run that stopped at the refused label takes with it the one step
		// that no command of ours can take later, and the paths a person is
		// sent to for the half-written mark end in a managed apply.
		state := managedmode.ManagedStateBucketName(newProj)
		if r.gcs.Inserted(state) == nil {
			t.Fatalf("the run that could not write the label created no gs://%s: a project no later run can make applyable\n%s", state, out)
		}
		member := "serviceAccount:" + managedmode.DeployerAccount(newProj)
		var bound bool
		for _, b := range r.gcs.BucketPolicy(state) {
			if b.Role == managedmode.DeployerStateRole && slices.Contains(b.Members, member) {
				bound = true
			}
		}
		if !bound {
			t.Errorf("%s is not bound to gs://%s: the state bucket step is the deployer's binding and nothing else does it (D75, Task 1.5): %v", member, state, r.gcs.BucketPolicy(state))
		}
		// The half-written mark's own account of itself: which owner-run
		// commands complete it, and the one route that works for the fact a
		// --managed creation writes. The warning this replaced gave both
		// marks to the creating run alone ("written once, by the run that
		// creates the project") and offered a command that refuses for a
		// fact that already records an amount.
		s := out
		if !strings.Contains(s, "records no amount") || !strings.Contains(s, "already records one") {
			t.Errorf("the unmarked warning does not split the two states the owner's commands answer to (a fact that records no amount, and one that does):\n%s", s)
		}
		if strings.Contains(s, "written once, by the run that creates the project") {
			t.Errorf("the unmarked warning still gives both marks to the creating run alone, and the owner's own flag writes both:\n%s", s)
		}
	})

	// (c') --create-project on a project that already exists and has no
	// Firebase: the stage adds Firebase where the project is, and creates
	// nothing. This is where D73's "adding Firebase is never what makes a
	// project managed" is decided — the AddFirebase branch of the same stage
	// that creates — so it is pinned here and not only through fugaro update
	// --firebase-project (b), a different stage. The bucket is the project's
	// own, seeded and numbered as (c) seeds it, so a mutation that marks the
	// project on adding Firebase really writes.
	//
	// It carries fugaro_created=true, though, so it is a creation this run is
	// resuming rather than a project an installation merely lives in, and the
	// resumed mark IS written — behind the one confirmation that is now the
	// person at the terminal (T7) — which is what this case pins.
	t.Run("--create-project adding Firebase to a resumed project", func(t *testing.T) {
		r := newProjectRig(t)
		const number = 424242
		bucket := "fugaro-runs-" + newProj
		r.crm.AddProject(newProj, number)
		r.crm.SetLabels(newProj, map[string]string{infra.CreatedLabelKey: infra.CreatedLabelValue})
		r.gcs.AddProject(newProj, number)
		r.bill.SetBilling(newProj, true)
		r.gcs.AddBucket(bucket, number, managedBucketLabels)
		roles := map[string]string{}
		for _, r := range []string{"launcher", "job_runner", "build_submitter", "tag_mover"} {
			roles[r] = "projects/" + newProj + "/roles/fugaro" + strings.ToUpper(r[:1]) + r[1:]
		}
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
			"runs_bucket":               bucket,
			"registry_host":             "us-east5-docker.pkg.dev/" + newProj,
			"scheduler_service_account": "fugaro-scheduler@" + newProj + ".iam.gserviceaccount.com",
			"role_ids":                  roles,
		})}
		r.save(t)
		out, _, err := r.run(t, true, newProj+"\n"+initProjectName+"\n", "--create-project")
		if n := len(r.crm.Creates()); n != 0 {
			t.Fatalf("%d project(s) created (err %v):\n%s", n, err, out)
		}
		if n := len(r.fb.Adds()); n != 1 {
			t.Fatalf("Firebase added %d time(s), want once (err %v):\n%s", n, err, out)
		}
		if !strings.Contains(out, "added Firebase to project "+newProj) {
			t.Fatalf("the run did not reach the add (err %v):\n%s", err, out)
		}
		if !strings.Contains(out, "this MARKS project "+newProj+" as Fugaro-managed") {
			t.Errorf("the resumed mark's banner is missing:\n%s", out)
		}
		b, ok := markerAt(t, r.gcs, bucket)
		if want := defaultCreationFact(newProj); !ok || b != want {
			t.Errorf("the resumed project's fact = %q (present %v), want %s", b, ok, want)
		}
	})

	// (c'') --create-project with --firebase-project set to the same project: the
	// one-project layout the docs tell the owner to run ("One project or
	// two: either is supported", docs/managed-projects/spec.md, and the live checklist's
	// init step), where the Firebase backend lives in the project the run
	// creates. It is a different path to the same fact: with --firebase-project the
	// installation is the Firebase engine's first apply and the installation
	// stage is skipped (init_stages.go, newInstallationStage), so the
	// outputs markCreated reads — the runs bucket among them — are set by
	// that engine's writeConfig rather than by the installation stage, and
	// the fact still lands, once.
	//
	// Against a *different* Firebase project the flag is refused before
	// anything is called (TestFirebaseProjectPairingRuleIsUnchanged); this is
	// the
	// accepted combination, and until this case existed no test ran it.
	t.Run("--create-project with Firebase on the created project", func(t *testing.T) {
		r := newCreatedFBRig(t)
		bucket := "fugaro-runs-" + newProj
		out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n"+names(1)+"us-east5\n"+names(1),
			"--create-project", "--link-billing", billingAcc, "--display-name", "Fugaro New",
			"--firebase-project", newProj, "--budget-mode", "observe")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if n := len(r.crm.Creates()); n != 1 {
			t.Fatalf("%d project(s) created:\n%s", n, out)
		}
		b, ok := markerAt(t, r.gcs, bucket)
		if !ok {
			t.Fatalf("no %s in gs://%s after the run that created the project and put Firebase on it:\n%s", managed.MarkerObject, bucket, out)
		}
		if want := defaultCreationFact(newProj); b != want {
			t.Errorf("gs://%s/%s = %s, want %s", bucket, managed.MarkerObject, b, want)
		}
		// The same account the installation's variables carry, from the other
		// engine's write: the alert is created either way, so the run does not
		// tell the owner to add one.
		if strings.Contains(out, "no alert was created") {
			t.Errorf("the run says it created no alert, and it linked the account its budget block is on:\n%s", out)
		}
		// Once, and on its own first try: a second write would have to get
		// past WriteMarker's IfGenerationMatch(0), and the run says so
		// exactly once. The warning below is what the run prints instead
		// when the fact cannot be written.
		if n := strings.Count(out, "recorded that this run created project "+newProj); n != 1 {
			t.Errorf("the run recorded the fact %d time(s), want once:\n%s", n, out)
		}
		if strings.Contains(out, "not marked as managed") {
			t.Errorf("the run warned that the created project is unmarked:\n%s", out)
		}
	})

	// (d) The project created, but with a runs bucket that is not the
	// project's own under the default name: a marker there would be a fact
	// nothing reads — the read of Task 0.2 locates the bucket the way init's
	// owner() does (init_review.go:183), by the default name — so the write
	// is refused with a warning rather than made where it cannot be found.
	t.Run("--create-project with a custom runs bucket", func(t *testing.T) {
		r := newProjectRig(t)
		r.gcs.AddProject(newProj, gcpfake.FirstCreatedProjectNumber)
		r.gcs.AddBucket("fugaro-runs-shared", gcpfake.FirstCreatedProjectNumber, managedBucketLabels)
		// The default-named bucket exists too, labelled and the project's
		// own, so a run that fell through to the name the read knows would
		// succeed in writing there, and the assertion below would see it.
		r.gcs.AddBucket("fugaro-runs-"+newProj, gcpfake.FirstCreatedProjectNumber, managedBucketLabels)
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"runs_bucket": "fugaro-runs-shared"})}
		r.save(t)
		r.bill.AddAccount(billingAcc, true)
		out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n"+initProjectName+"\n", "--runs-bucket", "fugaro-runs-shared",
			"--create-project", "--link-billing", billingAcc, "--display-name", "Fugaro New")
		if err != nil && ExitCode(err) != ExitUserError {
			t.Fatalf("%v\n%s", err, out)
		}
		if n := len(r.crm.Creates()); n != 1 {
			t.Fatalf("%d project(s) created (err %v):\n%s", n, err, out)
		}
		noMarker(t, r.gcs, "fugaro-runs-shared")
		noMarker(t, r.gcs, "fugaro-runs-"+newProj)
		if !strings.Contains(out, "not fugaro-runs-"+newProj) {
			t.Errorf("the run did not say which bucket name it needs:\n%s", out)
		}
	})

	// (e) The project created, and the run stopped before any Google client
	// was built (no --link-billing: the run leaves billing for the owner and
	// never reaches the installation). There is no fact to write and no
	// client to write it with; what must not happen either way is silence:
	// the project is not managed, and the run says which project that is, so
	// the owner can mark it (D58's owner-run command, Task 6.1).
	t.Run("--create-project with no client built", func(t *testing.T) {
		r := newProjectRig(t)
		// The bucket a marker for the created project would go in, so the
		// assertion of absence reads a bucket that exists.
		r.gcs.AddBucket("fugaro-runs-"+newProj, gcpfake.FirstCreatedProjectNumber, managedBucketLabels)
		out, _, err := r.run(t, true, newProj+"\n", "--create-project", "--display-name", "Fugaro New")
		if err == nil {
			t.Fatalf("the run finished without a client:\n%s", out)
		}
		if n := len(r.crm.Creates()); n != 1 {
			t.Fatalf("%d project(s) created (err %v):\n%s", n, err, out)
		}
		if !strings.Contains(out, "is not marked as managed yet") || !strings.Contains(out, newProj) {
			t.Errorf("the run did not warn that the project it created is unmarked:\n%s", out)
		}
		// The bucket a marker for newProj would go in: the runs bucket of the
		// project this run created, not the rig's own installation bucket,
		// which no marker of this run could ever be written into.
		noMarker(t, r.gcs, "fugaro-runs-"+newProj)
	})
}

// createdFBRig is the rig of the one-project layout: the create rig (the
// project, its billing and Firebase Management) with the Firebase engine's
// own fakes on top, for `fugaro setup --create-project --gcp-project P
// --firebase-project P`. The Firebase project is the one this run creates, so its
// database, its admins and its billing exist as the run itself leaves them,
// not as a rig seeds them.
type createdFBRig struct {
	*projectRig
	db    *gcpfake.RTDB
	fbdb  *gcpfake.FirebaseDB
	idt   *gcpfake.IdentityToolkit
	fs    *gcpfake.Firestore
	rules *gcpfake.FirebaseRules
	keys  *gcpfake.APIKeys
}

func newCreatedFBRig(t *testing.T) *createdFBRig {
	t.Helper()
	p := newProjectRig(t)
	r := &createdFBRig{projectRig: p, db: gcpfake.NewRTDB(t), fbdb: gcpfake.NewFirebaseDB(t)}
	r.idt = gcpfake.NewIdentityToolkit(t, nil, "key", newProj)
	r.fs, r.rules = gcpfake.NewFirestore(t), gcpfake.NewFirebaseRules(t, newProj)
	r.fs.RemoveDatabase() // a fresh Firebase project has none
	r.keys = gcpfake.NewAPIKeys(t)
	r.fbdb.AddInstanceFull(newProj, "us-central1", newProj+"-default-rtdb", "DEFAULT_DATABASE", "ACTIVE", r.db.URL)

	// The rest of the Firebase engine's endpoints, beside the ones the
	// create rig already wrote (cloud_billing, firebase_management).
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(string(b), "no_auth: true }", "firebase_database: "+r.fbdb.URL+"/, api_keys: "+r.keys.URL+
		"/, identity_toolkit: "+r.idt.URL+"/, firestore: "+r.fs.URL+", firebase_rules: "+r.rules.URL+", no_auth: true }", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// Who may change a cap in the created project: the Firebase engine reads
	// the installation project's owners and editors before its first apply
	// and refuses a project with none.
	r.crm.SetPolicy(newProj, gcpfake.Binding{Role: "roles/owner", Members: []string{"user:owner@example.com"}})
	r.bill.AddAccount(billingAcc, true)

	// The created project's own runs bucket, as the installation would make
	// it, and the number both the bucket check and the fact's write are made
	// against (the number the fake gives the first project created through
	// projects.create).
	bucket := "fugaro-runs-" + newProj
	r.gcs.AddProject(newProj, gcpfake.FirstCreatedProjectNumber)
	r.gcs.AddBucket(bucket, gcpfake.FirstCreatedProjectNumber, managedBucketLabels)
	roles := map[string]string{}
	for _, role := range []string{"launcher", "job_runner", "build_submitter", "tag_mover"} {
		roles[role] = "projects/" + newProj + "/roles/fugaro" + strings.ToUpper(role[:1]) + role[1:]
	}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"runs_bucket":               bucket,
		"registry_host":             "us-east5-docker.pkg.dev/" + newProj,
		"scheduler_service_account": "fugaro-scheduler@" + newProj + ".iam.gserviceaccount.com",
		"role_ids":                  roles,
		"history_service_account":   "fugaro-history@" + newProj + ".iam.gserviceaccount.com",
		"history_job":               nil,
	})}
	r.script["output@firebase"] = map[string]any{"stdout": r.firebaseOutputs(t)}
	r.save(t)

	// The history image the images stage mirrors into the created project's
	// registry, so the installation-2 apply (the history job) has one.
	r.ar.AddRepository(newProj, "us-east5", infra.BaseRegistry, managedBucketLabels)
	r.ar.SetTag(newProj, "us-east5", infra.BaseRegistry, infra.HistoryImagePackage, "latest")
	return r
}

// firebaseOutputs is the Firebase root's outputs, about the project this rig
// puts Firebase on.
func (r *createdFBRig) firebaseOutputs(t *testing.T) string {
	t.Helper()
	out := map[string]any{}
	for k, v := range map[string]string{"rtdb_url": r.db.URL, "firebase_api_key": fpAPIKey,
		"token_signer": "fugaro-token-signer@" + newProj + ".iam.gserviceaccount.com", "firebase_project": newProj} {
		out[k] = map[string]any{"value": v, "type": "string", "sensitive": false}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestMarkCreatedWarningsAreInThePrintedResult pins the ordering rather than
// an end-to-end run, because under --json there is no end-to-end run that
// reaches it: the project stage is one --yes never covers (initflow's noYes),
// so a --json run leaves it for the user and creates no project — with
// --json, r.res.Created is always empty and markCreated has nothing to record
// or warn about. What must hold is the ordering itself: outcome records the
// creation fact before it prints the result, so a warning markCreated adds is
// in the object --json prints and not on stderr alone. Before the fix the
// marker warnings were the one thing appended to r.res after printResult had
// encoded it, so the day any path lets a --json run create a project (a
// programmatic project creation, or Task 6.1's marker command) it would have
// shipped a run whose account said "warnings": [] while the run said the
// project it had just created was not marked.
func TestMarkCreatedWarningsAreInThePrintedResult(t *testing.T) {
	var out, errOut bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	r := &initRun{cmd: cmd, w: &errOut, o: &initOptions{asJSON: true}, gcpProject: newProj, projectName: initProjectName}
	r.res.GCPProject, r.res.Created = newProj, newProj
	// No client: markCreated's first warning branch, and the one a run that
	// stopped before the installation stage takes.
	e := &initEngine{r: r}
	if err := e.outcome(context.Background(), &initflow.Result{}, nil); err != nil {
		t.Fatalf("%v", err)
	}
	var doc struct {
		Created  string   `json:"created_project"`
		Warnings []string `json:"warnings"`
	}
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
		t.Fatalf("stdout is not the result object (%v):\n%s", jerr, out.String())
	}
	if doc.Created != newProj {
		t.Errorf("created_project = %q, want %q:\n%s", doc.Created, newProj, out.String())
	}
	var found bool
	for _, w := range doc.Warnings {
		if strings.Contains(w, "is not marked as managed yet") && strings.Contains(w, newProj) {
			found = true
		}
	}
	if !found {
		t.Errorf("the marker warning is not in the printed result's warnings (%v):\n%s", doc.Warnings, out.String())
	}
	if strings.Contains(errOut.String(), "is not marked as managed yet") && !found {
		t.Errorf("the warning went to stderr alone:\n%s", errOut.String())
	}
}

// managedBucketLabels is the label the installation puts on the runs bucket,
// and which WriteMarker proves before writing: a bucket without it is
// refused, so a test seeding one has to seed this too.
var managedBucketLabels = map[string]string{"fugaro": "managed"}

// markerAt is the creation fact's bytes in bucket, and whether it is there.
// Only an absent object is "not there": a bucket that does not exist, or a
// read that fails any other way, fails the test, since an assertion of
// absence against a bucket nothing could write into passes whatever the run
// did.
func markerAt(t *testing.T, g *gcpfake.GCS, bucket string) (string, bool) {
	t.Helper()
	ctx := context.Background()
	h := g.Client(t).Bucket(bucket)
	if _, err := h.Attrs(ctx); err != nil {
		t.Fatalf("gs://%s is unreadable (%v): an assertion about its marker would prove nothing", bucket, err)
	}
	rd, err := h.Object(managed.MarkerObject).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatalf("gs://%s/%s: %v", bucket, managed.MarkerObject, err)
	}
	defer rd.Close()
	b, err := io.ReadAll(rd)
	if err != nil {
		t.Fatalf("gs://%s/%s: %v", bucket, managed.MarkerObject, err)
	}
	return string(b), true
}

// noMarker asserts the run wrote no creation fact into bucket, a bucket that
// exists (markerAt fails on one that does not): nothing is skipped for a
// project nothing recorded.
func noMarker(t *testing.T, g *gcpfake.GCS, bucket string) {
	t.Helper()
	if b, ok := markerAt(t, g, bucket); ok {
		t.Fatalf("gs://%s/%s is there (%s): this run must not have written one", bucket, managed.MarkerObject, b)
	}
}

// noMarkerWrite asserts the run sent no write of the creation fact into
// bucket, whatever the bucket now holds. It is noMarker's assertion for a world
// the fixture's own fact is in (managedInstallation seeds the object without a
// request, Put): the object's name travels in an upload's metadata body rather
// than in its URL (gcpfake's multipart and startResumable read it there), so
// what the run did to the fact is what its own requests carry.
func noMarkerWrite(t *testing.T, g *gcpfake.GCS, bucket string) {
	t.Helper()
	for _, q := range g.Requests() {
		if q.Method != http.MethodPost && q.Method != http.MethodPut {
			continue
		}
		if strings.Contains(q.Path, "/b/"+bucket+"/o") && strings.Contains(string(q.Body), managed.MarkerObject) {
			t.Fatalf("the run wrote gs://%s/%s (%s %s): this run must not have written one", bucket, managed.MarkerObject, q.Method, q.Path)
		}
	}
}

// managedRuns is markedRuns plus the creation fact: the project's runs bucket
// is the installation's own and holds fugaro/managed.json naming this GCP
// project, which is what Task 0.2's read (IsManaged) answers managed with. A
// marker for another project, or none, is the not-managed direction, and the
// tests below use both.
func (r *initRig) managedRuns(t *testing.T, name, gcp string) {
	t.Helper()
	r.markedRuns(t, name, gcp)
	// The project's own half of the fact (Task 3.0): a world with the object
	// and no label is not managed, so a test that means "managed" needs both.
	labelled(r.crm, gcp)
	body := fmt.Sprintf(`{"version":1,"gcp_project":%q}`, gcp)
	if err := r.gcs.Bucket(t, initRunsBucket).Bucket.WriteAll(context.Background(), managed.MarkerObject, []byte(body), nil); err != nil {
		t.Fatal(err)
	}
}

// managedInstallation is the default of every rig: the two marks a managed
// installation carries — the project's own fugaro_managed label and, in its
// runs bucket, the creation fact this release's own creation writes (version 4,
// carrying the amount D2211 defaults to) — together with the bucket's own
// labels and policy.
//
// It is the default because both front doors stop on an installation the
// managed read answers is not managed (TN1's stop, T3 of
// docs/managed-flag-ergonomics), and a rig is a project a Fugaro run created.
// A test about a project that is not managed takes the marks back out and says
// so — the label alone (removeManagedInstallation) or both halves
// (unmarkedInstallation) — and one about the fact's own bytes writes its own
// (managedRuns, seedFlagFact).
//
// It is the marks alone: the gate's own credentials are NOT stubbed here. They
// are what a run that reaches the gate is answered with, and a rig that stubs
// authenticatedUser for every test in this package is a rig no test of a
// person's own identity can share (isolateGateCredentials, which the gate's own
// tests call for themselves).
func (r *initRig) managedInstallation(t *testing.T) {
	t.Helper()
	body, err := managed.Marker{
		Version:    managed.MarkerVersionNoBuilds,
		GCPProject: initProject,
		Budget:     &managed.Budget{Amount: managed.DefaultBudgetAmount, Currency: managed.DefaultBudgetCurrency},
	}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	// No policy on the bucket: the installation this release's own creation
	// writes removes the convenience bindings the create added (the step that
	// says so is the bucket's own), so a rig that seeded them would be the
	// older world, and every run in it would ask its owner about a removal it
	// has already made. A test whose subject IS that removal seeds them itself.
	r.gcs.AddBucket(initRunsBucket, initProjectNumber, managedBucketLabels)
	labelled(r.crm, initProject)
	// Seeded without a request (Put): the fixture's own object is not something
	// the run did, and a test that counts what a run sent to the runs bucket
	// must not count it.
	r.gcs.Put(initRunsBucket, managed.MarkerObject, body)
}

// removeManagedInstallation takes the default's verdict out of the world: the
// project's fugaro_managed label is left with no value, and the read answers
// "not managed" from the label alone (read.go), whatever the runs bucket then
// holds. That is the state D1541's refusal is written about — a project an
// installation is really in whose own half of the fact is not there — and the
// object stays where the default put it, so a test can still assert what a run
// did to the fact itself.
//
// A value rather than a removal because gcpfake's SetLabels only adds (a test
// sets the labels a project carries without wiping the ones an update wrote).
// The empty one and not another, because internal/infra/managed is explicit
// that the key with no value "is not the label" (writeManagedLabel): the read
// answers "not managed" for it as it does for an absent key — its sentence is
// the one about a value that is not this build's — and the flag command's own
// writer takes it for an absent label and writes one, which is what lets a test
// follow the refusal with the command the refusal names.
func (r *initRig) removeManagedInstallation(t *testing.T) {
	t.Helper()
	r.crm.SetLabels(initProject, map[string]string{managed.ProjectLabelKey: ""})
}

// unmarkedInstallation is a world no installation is in at all: both halves of
// the default's fact are gone — the project's label, and the creation fact the
// default put in the runs bucket. It is what a rig that means "the read answers
// not managed, and there is nothing there to answer otherwise" takes.
//
// removeManagedInstallation is the narrower world, the one the refusals that
// point at the fact itself are written for: the label alone is emptied and the
// object stays where the default put it, so a test can still assert what a run
// did to the object. A test whose assertion is about the OBJECT an unmanaged
// project must not gain — the flag command's own refusals, which read the
// bucket back and must find nothing — needs both halves gone, or the default's
// own bytes answer the assertion for it.
func (r *initRig) unmarkedInstallation(t *testing.T) {
	t.Helper()
	r.removeManagedInstallation(t)
	r.gcs.Remove(initRunsBucket, managed.MarkerObject)
}

// stubManagedFact makes init's creation-fact read answer ok and err for this
// test, and counts the reads: the fake APIs answer a 403 or a 404 as "not
// managed" (by design) and the client retries a 5xx, so an error of the read
// itself is reached only through isManagedFact.
func stubManagedFact(t *testing.T, ok bool, err error) *int {
	t.Helper()
	reads := new(int)
	old := isManagedFact
	isManagedFact = func(context.Context, *apistorage.Service, *crm.Service, string, string) (bool, string, error) {
		*reads++
		return ok, "stubbed", err
	}
	t.Cleanup(func() { isManagedFact = old })
	return reads
}

// managedRefusal checks the text of a managed project's init refusal: it names
// the refused address, carries no flag, no agent marker and no DeleteHints
// line, and does not point at the owner's delete list (which approves nothing
// in fugaro's own roots). advice says whether it must end with
// initManagedDeleteAdvice or carry none at all.
func managedRefusal(t *testing.T, err error, address string, advice bool) {
	t.Helper()
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v; want the guard's refusal", ExitCode(err), err)
	}
	msg := err.Error()
	if !strings.Contains(msg, address) {
		t.Errorf("the managed refusal does not name %q:\n%s", address, msg)
	}
	if got := strings.Contains(msg, initManagedDeleteAdvice); got != advice {
		t.Errorf("the managed refusal carries the advice: %v, want %v:\n%s", got, advice, msg)
	}
	noFlagName(t, msg)
	for _, never := range []string{"hint: ", "allow-delete.json", "fugaro allow-delete", "Name an address"} {
		if strings.Contains(msg, never) {
			t.Errorf("the managed refusal carries %q:\n%s", never, msg)
		}
	}
	for _, marker := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_REMOTE", "CURSOR_AGENT", "AI_AGENT"} {
		if strings.Contains(msg, marker) {
			t.Errorf("the managed refusal names the marker %s:\n%s", marker, msg)
		}
	}
}

// Task 3.2 at the call site: in a managed project the converge's guard
// refusal ends with the managed sentence — no flag, no DeleteHints line, the
// owner as the one who decides — and in any project that is not managed it is
// today's, byte for byte, hints and all. Only the text differs: what is
// refused is the same in both (the next test).
func TestManagedInitRefusalNamesNoFlag(t *testing.T) {
	const a = "user:a@example.com"
	address := `module.installation.google_storage_bucket_iam_member.state["` + a + `"]`

	// (a) A managed project, read through the real creation fact.
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	r.setPlan(t, grantChange("state", a, "roles/storage.objectAdmin", "delete"))
	out, _, err := executeStdin(t, "", "setup")
	managedRefusal(t, err, address, true)
	if len(r.ran(t, "apply")) != 0 {
		t.Fatalf("a plan the guard refused was applied\n%s", out)
	}

	// (b) The same plan where the project is not managed is today's refusal.
	// A run that converges an installation is a managed project's own (TN1's
	// stop refuses every other one before it reads anything), so the text a
	// project that is not managed gets is read off the preview of one:
	// --plan-only is the run the stop does not take, and it is the plan's own
	// guard either way.
	r2 := newInitRig(t)
	r2.unmarkedInstallation(t)
	r2.stateBucket()
	r2.setPlan(t, grantChange("state", a, "roles/storage.objectAdmin", "delete"))
	out2, _, err := executeStdin(t, "", "setup", "--plan-only")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, out2)
	}
	want := "the plan would delete or replace 1 resource(s), or do something the guard doesn't know; nothing was applied. " +
		"update never deletes an irreplaceable resource:\n  " + address + " (delete): an irreplaceable removal: an apply cannot put it back"
	if !strings.HasPrefix(err.Error(), want) {
		t.Errorf("the unmanaged refusal is not Guard's own sentence and the change:\n%q\nwant it to start\n%q", err, want)
	}
	if !strings.Contains(err.Error(), "--operator and --admin") {
		t.Errorf("the unmanaged refusal carries no hint naming the flag that would have kept the grant:\n%s", err)
	}
	if strings.Contains(err.Error(), "--allow-delete") {
		t.Errorf("the unmanaged refusal names a flag, and no flag admits an irreplaceable removal:\n%s", err)
	}
	if len(r2.ran(t, "apply")) != 0 {
		t.Fatal("a plan the guard refused was applied")
	}
}

// Task 3.2's review, finding 2 (the owner's ruling): the refusal TEXT is all
// Task 3.2 changes. In fugaro's own roots a managed project's init approves
// and refuses exactly what any other project's does: the owner's delete list
// approves nothing here (D72/D74 scope it to a managed apply of the
// agent-authored root), a recreatable removal is applied in both modes with no
// flag at all (D3431), and a plan with no delete is never refused because of
// the list.
func TestManagedInitApprovesExactlyWhatAnyInitApproves(t *testing.T) {
	const a = "user:a@example.com"
	// A grant to one of Fugaro's own accounts is the removal the guard admits
	// with no flag: it is a binding Fugaro wrote and the apply writes again.
	recreatable := "serviceAccount:" + infra.CredentialsAccountID + "@" + initProject + ".iam.gserviceaccount.com"
	// The person at the terminal confirms the applies (T11,
	// docs/no-prompt-policy): (c) is still the guard's own refusal, before
	// any confirmation, and (d) and (e) are the applies that go through.
	fakeTerminal(t)

	// (c) An address on the owner's list does not permit a fugaro setup
	// delete, and the entry here is the strongest one there is: it names this
	// plan's own address and the identity this plan's own before view carries
	// (identityOf reads it back through the plan, so the two cannot drift).
	// The before view carries time_created because the gate binds it: a
	// bucket's identity includes its per-instance attribute
	// (tf.removalInstanceAttributes), and a view without it identifies
	// nothing — Identifies is false, and tf.Approves refuses the removal for
	// its own reason (see the positive control below) — so an entry built from
	// it would match nothing and this case would pass even with an init that
	// honoured the owner's list. Every part the identity needs is in that
	// view, the per-instance one included. A list that matched is the only way
	// this row says anything — an object whose before view identified nothing,
	// or a version-1 object a reader takes for no entries at all, would be
	// refused whatever init did with the list — and what it says is the
	// SCOPING: fugaro setup's guard is the address half over fugaro's own roots
	// (tf.Guard over the plan's own removals, D72/D74, D3431), and the
	// owner's entries are read by a managed apply of the project's
	// agent-authored root alone.
	const bucket = "module.installation.google_storage_bucket.runs"
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	ch := planChange{"address": bucket, "type": "google_storage_bucket",
		"change": map[string]any{"actions": []string{"delete"},
			"before": map[string]any{"id": "fugaro-runs-" + initProject, "name": "fugaro-runs-" + initProject, "project": initProject,
				"time_created": "2026-01-02T03:04:05.678Z"},
			"after": nil}}
	entry := tf.DeleteEntry{Address: bucket, Before: identityOf(t, ch)}
	// The positive control, in both the halves the gate asks for: the entry
	// this row records is one that really would clear this removal under the
	// entries rule, so init's refusal of the same plan is a refusal to consult
	// the owner's list and not an entry that could never have matched. Without
	// it the row passes for the wrong reason — the fixture above once left
	// time_created out, Identifies was false, and tf.GuardEntries refuses an
	// unidentified removal with a sentence of its own, so no guard change
	// could have made this row fail.
	if !identifies(t, ch) {
		t.Fatalf("the fixture's before view identifies nothing (%q): an entry built from it approves nothing, so this case could not tell an init that honours the owner's list from one that does not", entry.Before)
	}
	var plan tf.Plan
	if err := json.Unmarshal([]byte(planJSON(t, ch)), &plan); err != nil {
		t.Fatal(err)
	}
	if err := tf.GuardEntries(&plan, []tf.DeleteEntry{entry}, ""); err != nil {
		t.Fatalf("the entry this row records does not clear the removal it is about under the entries rule (%v): the row then says nothing about which list init consults, because a guard that read the owner's entries would refuse it too", err)
	}
	r.allowDeleteList(t, initProject, entry)
	r.setPlan(t, ch)
	_, _, err := executeStdin(t, "", "setup")
	managedRefusal(t, err, bucket, true)
	if len(r.ran(t, "apply")) != 0 {
		t.Fatal("the owner's delete list approved a delete in fugaro's own root")
	}

	// (d) A removal the guard judges recreatable is applied in any project:
	// managed or not, the same plan with no flag at all goes through.
	for name, managedProject := range map[string]bool{"managed": true, "not managed": false} {
		r := newInitRig(t)
		if managedProject {
			r.managedRuns(t, initProjectName, initProject)
		} else {
			r.stateBucket()
		}
		r.setPlan(t, grantChange("state", recreatable, "roles/storage.objectAdmin", "delete"))
		out, _, err := executeStdin(t, "", "setup")
		if err != nil || len(r.ran(t, "apply")) != 1 {
			t.Errorf("%s: a recreatable delete needs no flag: err %v, %d applies\n%s", name, err, len(r.ran(t, "apply")), out)
		}
	}

	// (e) A plan with no delete is never refused because of the list: not with
	// an unreadable one, and not with one naming nothing in the plan, now that
	// no command line flag takes part in the guard at all (D3431). The creation
	// fact is read once for it, and not by
	// the guard: the installation's managed_deployer_scoped is written from it
	// (installRoot, which is what gives an installation that uses managed
	// projects the deployer's fence), so the read is the plan's own and not the
	// refusal's — the guard reads the fact only once a plan is refused.
	r = newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	if err := r.gcs.Bucket(t, initRunsBucket).Bucket.WriteAll(context.Background(), managed.AllowDeleteObject, []byte("not a list"), nil); err != nil {
		t.Fatal(err)
	}
	reads := stubManagedFact(t, false, nil)
	out, _, err := executeStdin(t, "", "setup")
	if err != nil || len(r.ran(t, "apply")) != 1 {
		t.Fatalf("a plan with no delete: err %v, %d applies\n%s", err, len(r.ran(t, "apply")), out)
	}
	if *reads != 1 {
		t.Errorf("the creation fact was read %d time(s) for a plan the guard admits, want 1 (installRoot's managed_deployer_scoped read)", *reads)
	}
}

// TestManagedInitWritesTheDeployerScopeFromTheCreationFact is the wiring the
// flip added, asserted where it lands: installRoot writes the installation
// module's managed_deployer_scoped from the project's own creation fact, and
// that variable is the whole of what creates the deployer's seven scoped roles
// and their seven conditioned bindings (deployer.tf's count on every one of
// them). Both directions are asserted, because the value is a bool and a
// regression can drop it as easily as invert it: a managed project's
// terraform.tfvars.json carries the key as true, and a project that is not
// managed writes the document it wrote before the variable existed — the
// field is `omitempty`, so "off" is the absent key and not a false one.
//
// The fact is read through the fake APIs, not through stubManagedFact: the
// marker object and the project label managedRuns writes are what the real
// managed.IsManaged answers true for, so this test also pins that the value
// comes from the project's record rather than from anything the run knows
// about itself.
//
// Mutation (run, restore): drop the spec.ManagedDeployerScoped assignment from
// installRoot, or write its negation, and the managed row fails — the key is
// absent or false where the fence is owed, so the installation plans no scoped
// role and no conditioned binding at all.
func TestManagedInitWritesTheDeployerScopeFromTheCreationFact(t *testing.T) {
	// The person at the terminal is what confirms the apply the flag used to
	// (T11, docs/no-prompt-policy).
	fakeTerminal(t)
	for name, managedProject := range map[string]bool{"managed": true, "not managed": false} {
		r := newInitRig(t)
		args := []string{"setup"}
		if managedProject {
			r.managedRuns(t, initProjectName, initProject)
		} else {
			// A run that converges an installation is a managed project's own
			// (TN1's stop), so the direction which plans the deployer's scoped
			// roles is read off the preview of one that is not managed — the
			// plan is where installRoot writes these tfvars, and a preview
			// writes nothing else.
			r.unmarkedInstallation(t)
			args = append(args, "--plan-only")
		}
		if out, _, err := executeStdin(t, "", args...); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if n := len(r.ran(t, "apply")); managedProject && n != 1 {
			t.Fatalf("%s: the installation root was applied %d time(s), want 1: the tfvars read below are the ones that apply was planned from", name, n)
		}
		got, ok := r.tfvars(t)["managed_deployer_scoped"]
		if managedProject {
			if !ok || got != true {
				t.Errorf("managed: tfvars[managed_deployer_scoped] = %v (present %v), want true: the installation plans no scoped deployer role, so the fence does not exist for the project the fact describes", got, ok)
			}
			continue
		}
		if ok {
			t.Errorf("not managed: tfvars[managed_deployer_scoped] = %v, want the key absent: an installation that never asked for managed plans the deployer's scoped roles", got)
		}
	}
}

// TestForgetRefusesAManagedInstallation: the rollback stops on an installation
// whose project reads managed — the live creation fact is one of the two
// records the refusal is decided from — and it stops before anything of the
// installation is read, planned or written. (The run's own preflight has already
// read the project's number by then, as every run of this door does; what the
// sentence refuses to touch is the installation.)
//
// The installation's own resources include the managed deployer's fence — the
// seven scoped roles and their seven conditioned bindings, created by the same
// apply because the project is managed — and this command's second phase is one
// `terraform state rm module.installation` over every address the installation
// holds: the fourteen would leave Terraform's state with the rest, live in the
// project and tracked by nothing. What the managed apply reads before it plans
// (the whole-project inventory against what the installation's states account
// for) would then find them unaccounted on every later run, and no converge
// could put them back: its plan creates roles that already exist. The fence is
// the one thing in the project that is there BECAUSE the project is managed, so
// forgetting the installation is not something a managed project has.
//
// The refusal names the record that says the installation holds the fence — the
// project's two marks here — and it offers no flag: there is nothing to pass to
// get past it, which is the same reason the guard's own managed refusal names
// none (Task 3.2). The other record it can be decided from, and the one the live
// fact cannot answer for, is the installation's own tfvars
// (TestForgetRefusesAFenceTheMarksNoLongerAdmitTo). This rig has no workdir at
// all, which is this refusal at its plainest; the same marks read against an
// installation that is on disk, with its own tfvars to leave alone, is
// TestForgetRefusesAManagedInstallationAndLeavesTheWorkdirAlone.
//
// Mutation (run, restore): drop the marks' read from the door: the run reads the
// state bucket, plans, applies and runs state rm on the fence, and every
// assertion here fails.
func TestForgetRefusesAManagedInstallation(t *testing.T) {
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	r.setPlan(t, forgetPlan()...)
	out, _, err := executeStdin(t, "", "update", "--forget")
	if err == nil {
		t.Fatalf("the rollback of a managed installation ran:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v; want the refusal (exit 1)", ExitCode(err), err)
	}
	msg := err.Error()
	for _, want := range []string{
		initProject,
		"managed",
		"seven scoped roles",
		"fugaro_managed",
		"fugaro/managed.json",
		"docs/managed-projects/spec.md",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not carry %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "--allow-delete") {
		t.Errorf("the refusal offers --allow-delete, which --forget never takes and a managed project never needs:\n%s", msg)
	}
	// Nothing of the rollback ran: not the init, not the read of the state's
	// outputs, not the plan, not the apply and not the state rm. (The rig's
	// terraform answers `version -json` before a stage's own work; that one is
	// the CLI's own preflight and not a step of this command.)
	for _, sub := range []string{"init", "output", "plan", "show", "apply", "state rm"} {
		if ran := r.ran(t, sub); len(ran) != 0 {
			t.Errorf("a refused rollback ran terraform %s: %q", sub, ran)
		}
	}
	if _, err := os.Stat(filepath.Join(r.root(), infra.VarsFile)); err == nil {
		t.Errorf("a refused rollback wrote the installation's tfvars: %s", filepath.Join(r.root(), infra.VarsFile))
	}
}

// TestForgetRefusesAManagedInstallationAndLeavesTheWorkdirAlone: the same
// refusal decided from the project's marks, and the disk it must not touch.
//
// The installation here is the one the marks refuse and the document does not:
// its tfvars carry the keys an installation carries — the credentials service's
// opt-in among them, for which prepare has a carry of its own — and no
// managed_deployer_scoped, so the door's read of the document answers "no fence
// recorded" and the marks are what stops the run. Where that read happens is
// what this test is about: the preparation of the workdir (PrepareWorkdir)
// rebuilds the tree afresh, and the first thing it takes out of the tree is the
// installation's tfvars — so a refusal decided after it would delete every key
// the installation carried and write none of them back, the embedded tree
// shipping no tfvars at all. A refused run changes nothing on disk.
//
// Mutation (run, restore): move the marks' read back into the rollback, where it
// stood before this test: the refusal still comes, and the tree comparison and
// the missing tfvars fail. Mutation (run, restore): drop the marks' read at the
// door: the run exits 0 and runs state rm on the fence.
func TestForgetRefusesAManagedInstallationAndLeavesTheWorkdirAlone(t *testing.T) {
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	// An installation from an earlier run: a document with the keys an
	// installation carries, none of them the fence's.
	vars := filepath.Join(r.root(), infra.VarsFile)
	if err := os.MkdirAll(filepath.Dir(vars), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vars, []byte("{\n  \"credentials_service\": true\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := workdirTree(t, r.workdir())
	// A state bucket and a plan, so that a run which did NOT refuse would go on
	// and run terraform: the assertions below are what make the mutation loud,
	// and one that stopped for a missing bucket would not.
	r.stateBucket()
	r.setPlan(t, forgetPlan()...)
	out, _, err := executeStdin(t, "", "update", "--forget")
	if err == nil {
		t.Fatalf("the rollback of an installation the project's marks call managed ran:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v; want the refusal (exit 1)", ExitCode(err), err)
	}
	msg := err.Error()
	for _, want := range []string{
		initProject,
		"seven scoped roles",
		// The record that answered: the project's own marks, which is what this
		// run has and the document above is not.
		"flagged managed",
		"fugaro_managed",
		"fugaro/managed.json",
		"docs/managed-projects/spec.md",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not carry %q:\n%s", want, msg)
		}
	}
	// And it must not claim the installation's own document says so: that
	// document does not carry the key, and a refusal that misnames its record is
	// one an operator goes looking in the wrong place for.
	if strings.Contains(msg, infra.ManagedDeployerScopedKey) {
		t.Errorf("the refusal names the installation's own record, and its tfvars do not carry %s:\n%s", infra.ManagedDeployerScopedKey, msg)
	}
	// Nothing of the rollback ran, and nothing of the workdir changed: every
	// file of the installation as it was, byte for byte, and no file added.
	for _, sub := range []string{"init", "output", "plan", "show", "apply", "state rm"} {
		if ran := r.ran(t, sub); len(ran) != 0 {
			t.Errorf("a refused rollback ran terraform %s: %q", sub, ran)
		}
	}
	if diff := workdirDiff(before, workdirTree(t, r.workdir())); diff != "" {
		t.Errorf("a refused rollback changed the installation's workdir, its own tfvars among the files:\n%s", diff)
	}
}

// workdirTree is every file under dir with the bytes it holds, keyed by its path
// relative to dir: the shape a "changed nothing on disk" comparison needs.
func workdirTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// workdirDiff is what two of those trees differ by — files gone, written or
// rewritten — one line each, and empty when the two are the same tree byte for
// byte.
func workdirDiff(before, after map[string]string) string {
	paths := make([]string, 0, len(before)+len(after))
	for p := range before {
		paths = append(paths, p)
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	var lines []string
	for _, p := range paths {
		want, inBefore := before[p]
		got, inAfter := after[p]
		switch {
		case !inAfter:
			lines = append(lines, p+": gone")
		case !inBefore:
			lines = append(lines, p+": written")
		case want != got:
			lines = append(lines, fmt.Sprintf("%s: rewritten, %d bytes where the run found %d", p, len(got), len(want)))
		}
	}
	return strings.Join(lines, "\n")
}

// TestForgetRefusesAFenceTheMarksNoLongerAdmitTo: the same refusal for the
// installation the live creation fact does NOT admit to — the project's marks
// have come off, and what still records the fence is the installation's own
// tfvars, which every rewrite carries the key into.
//
// This is the run the refusal would otherwise miss, and it is the one the
// guide's undo of managed mode used to lead an owner into: the live fact answers
// "not managed", prepare carries managed_deployer_scoped = true out of the
// document the workdir holds, the plan therefore declares the fourteen and
// deletes none of them — so the guard has no deletion to refuse — and the second
// phase's unconditional `terraform state rm module.installation` takes the fence
// out of Terraform's state while it stays live in the project and accounted for
// by nothing. Flags the project a managed apply would then find unaccounted for
// on every later run.
//
// The record is read before the workdir is prepared, and the run stops there:
// so this is also the test that the refusal leaves the document where it found
// it. A refusal that ran after the preparation would have deleted the record it
// was decided from, and the next attempt — and every converge after it — would
// have nothing left to carry the key out of.
//
// Mutation (run, restore): decide the refusal from the live fact alone (drop
// the door's read, installationFenceRecorded): the run exits 0 and runs state rm
// on the installation, and this fails. Mutation (run, restore): make the read
// inside the rollback instead of before the workdir is prepared: the refusal
// still comes, and the assertion that the document is still there fails.
func TestForgetRefusesAFenceTheMarksNoLongerAdmitTo(t *testing.T) {
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	// The person at the terminal is what confirms the fixture's apply the flag
	// used to (T11, docs/no-prompt-policy); the rollback itself is refused for
	// the fence before any confirmation, so a terminal changes nothing there.
	fakeTerminal(t)
	// The fixture's own run writes the fence into the installation's document,
	// which is the record this test is about; without it the second run has
	// nothing to refuse for and this test would pass for the wrong reason.
	if out, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatalf("the fixture's setup of a managed project: %v\n%s", err, out)
	}
	if got := r.tfvars(t)["managed_deployer_scoped"]; got != true {
		t.Fatalf("the fixture's setup wrote tfvars[managed_deployer_scoped] = %v, want true", got)
	}
	// The marks come off the project — the object here, which alone is enough,
	// because the read requires both halves (docs/managed-projects/spec.md, "What makes a
	// project managed" is the same step by hand).
	if err := r.gcs.Bucket(t, initRunsBucket).Delete(context.Background(), managed.MarkerObject); err != nil {
		t.Fatal(err)
	}
	// The rollback's own terraform calls are counted from here, because the
	// fixture's setup above is a converge and its init, plan, show and apply are
	// in the same log.
	steps := []string{"init", "output", "plan", "show", "apply", "state rm"}
	before := map[string]int{}
	for _, sub := range steps {
		before[sub] = len(r.ran(t, sub))
	}
	// A state bucket, so that a run which did NOT refuse would go on and run
	// terraform: the assertions below are what make the mutation loud, and one
	// that stopped for a missing bucket would not.
	r.stateBucket()
	r.setPlan(t, forgetPlan()...)
	out, _, err := executeStdin(t, "", "update", "--forget")
	if err == nil {
		t.Fatalf("the rollback of an installation whose marks no longer admit to the fence ran:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v; want the refusal (exit 1)", ExitCode(err), err)
	}
	msg := err.Error()
	for _, want := range []string{
		initProject,
		"seven scoped roles",
		// The record that said so, so a reader can check the one that answers
		// when the marks do not.
		"managed_deployer_scoped",
		// And that un-managing is not the way past it.
		"taking the project out of managed mode does not remove it",
		"docs/managed-projects/spec.md",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not carry %q:\n%s", want, msg)
		}
	}
	// And it must not claim the project's marks say so: they do not, and a
	// refusal that misnames its record is one an operator goes looking in the
	// wrong place for.
	if strings.Contains(msg, managed.MarkerObject) {
		t.Errorf("the refusal says the project's marks record the fence, and they have been removed:\n%s", msg)
	}
	for _, sub := range steps {
		if ran := r.ran(t, sub); len(ran) != before[sub] {
			t.Errorf("a refused rollback ran terraform %s: %q", sub, ran[before[sub]:])
		}
	}
	// The document is still there, and still records the fence: the refusal is
	// decided from it before the workdir is prepared, so the record the next
	// attempt is refused from is the one this run found.
	if got := r.tfvars(t)["managed_deployer_scoped"]; got != true {
		t.Errorf("a refused rollback left the installation's tfvars rewritten: managed_deployer_scoped = %v, want true", got)
	}
}

// TestForgetKeepsTheManagedDeployerScope used to stand here: it pinned the
// rollback's own read of the creation fact (forget planned this root the way
// installRoot does, so a forget run of a managed installation kept the key and
// its plan deleted no role and no binding). The two refusals above are what
// replaced it — an installation that holds the fence never reaches the plan this
// command makes, whether the project reads managed or not — and the key's own
// two halves keep their tests elsewhere, on the paths that still plan or
// re-serialize this root: installRoot writes it from the fact
// (TestManagedInitWritesTheDeployerScopeFromTheCreationFact), prepare carries it
// (TestConfigOnlyKeepsTheManagedDeployerScope) and --print-vars prints it
// (TestPrintVarsKeepsTheManagedDeployerScope).

// TestConfigOnlyKeepsTheManagedDeployerScope: --config-only rewrites the
// installation root's tfvars from a spec that never carries the deployer's
// scope, and it reads no creation fact of its own, so the key can only come
// from the document the workdir held — the carry in prepare. What it protects
// is the reading: the document is the installation, and one that has lost the
// key says the installation has no fence, which is what a later --print-vars
// prints and what the Check 68 procedure reads.
//
// The first run is the control: a setup of a managed project writes the key,
// so the second run's snapshot has something to carry.
//
// Mutation (run, restore): drop the CarriedManagedDeployerScoped loop from
// prepare: the second run writes the key away and this fails.
func TestConfigOnlyKeepsTheManagedDeployerScope(t *testing.T) {
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	// The person at the terminal is what confirms the fixture's apply the flag
	// used to (T11, docs/no-prompt-policy).
	fakeTerminal(t)
	if out, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := r.tfvars(t)["managed_deployer_scoped"]; got != true {
		t.Fatalf("the fixture's own run wrote tfvars[managed_deployer_scoped] = %v, want true: without it the second run has nothing to carry and this test would pass for the wrong reason", got)
	}
	out, _, err := executeStdin(t, "", "update", "--config-only")
	if err != nil {
		t.Fatalf("update --config-only: %v\n%s", err, out)
	}
	if got := r.tfvars(t)["managed_deployer_scoped"]; got != true {
		t.Errorf("tfvars[managed_deployer_scoped] = %v after --config-only, want true: the document now reads as an installation without the deployer's fence, and the next --print-vars prints that", got)
	}
}

// TestPrintVarsKeepsTheManagedDeployerScope: --print-vars prints the
// installation as it STANDS, and it touches no cloud and no Terraform by
// design, so the deployer's scope cannot be read from the creation fact here:
// it is carried from the workdir's own document, the same carry the credentials
// service's opt-in gets. Printed without it, the document the owner reads (and
// the one Check 68 is written against) says the fence is off.
//
// Mutation (run, restore): drop the CarriedManagedDeployerScoped call from the
// --print-vars branch: the printed document carries no key and this fails.
func TestPrintVarsKeepsTheManagedDeployerScope(t *testing.T) {
	r := newInitRig(t)
	r.managedRuns(t, initProjectName, initProject)
	// The person at the terminal is what confirms the fixture's apply the flag
	// used to (T11, docs/no-prompt-policy).
	fakeTerminal(t)
	if out, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _, err := executeStdin(t, "", "setup", "--print-vars")
	if err != nil {
		t.Fatalf("setup --print-vars: %v\n%s", err, out)
	}
	var printed map[string]any
	if err := json.Unmarshal([]byte(out), &printed); err != nil {
		t.Fatalf("--print-vars printed no JSON document: %v\n%s", err, out)
	}
	if got := printed["managed_deployer_scoped"]; got != true {
		t.Errorf("--print-vars printed managed_deployer_scoped = %v, want true: the document an owner reads as the installation says its deployer has no fence", got)
	}
}

// identityOf is the identity a plan's own before view carries for one change,
// read back through the plan the fake would report: it is tf.RemovedIdentity's
// answer and not a fixture's guess, so an entry built with it matches exactly
// what the gate compares.
func identityOf(t *testing.T, ch planChange) string {
	t.Helper()
	return removedIdentityOf(t, ch).String()
}

// identifies is whether that identity is one the gate can approve at all
// (tf.RemovalIdentity.Identifies): a before view that lacks its type's
// per-instance attribute identifies nothing, and no entry approves it.
func identifies(t *testing.T, ch planChange) bool {
	t.Helper()
	return removedIdentityOf(t, ch).Identifies()
}

func removedIdentityOf(t *testing.T, ch planChange) tf.RemovalIdentity {
	t.Helper()
	var p tf.Plan
	if err := json.Unmarshal([]byte(planJSON(t, ch)), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.ResourceChanges) != 1 {
		t.Fatalf("the change is %d resource changes, want 1", len(p.ResourceChanges))
	}
	return tf.RemovedIdentity(p.ResourceChanges[0])
}

// Task 3.2's review, finding 5: a managed refusal made only of what no
// approval clears — an object moved here from another address, an action the
// guard does not know, a change with no actions — ends at what it refused.
func TestManagedInitRefusalOfWhatNoApprovalClearsHasNoAdvice(t *testing.T) {
	const addr = "module.installation.google_storage_bucket.runs"
	for name, ch := range map[string]planChange{
		"moved": {"address": addr, "type": "google_storage_bucket", "previous_address": "module.installation.google_storage_bucket.old",
			"action_reason": "delete_because_no_move_target", "change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{}, "after": nil}},
		"unknown action": change(addr, "delete", "obliterate"),
		"no actions":     {"address": addr, "type": "google_storage_bucket", "change": map[string]any{"actions": []string{}, "before": map[string]any{}, "after": map[string]any{}}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newInitRig(t)
			r.managedRuns(t, initProjectName, initProject)
			r.setPlan(t, ch)
			// Listed on the command line, so the moved object's refusal is
			// the moved one rather than an unlisted delete's.
			_, _, err := executeStdin(t, "", "setup")
			managedRefusal(t, err, addr, false)
			if len(r.ran(t, "apply")) != 0 {
				t.Fatal("a plan the guard refused was applied")
			}
		})
	}
}

// Task 3.2's review, finding 3: the creation-fact read fails closed. An error
// reading it is not "not managed" — the run says the read failed, names no flag
// and no hint, and stops before it plans anything (installRoot's own read of
// the fact, which writes the installation's managed_deployer_scoped) — and the
// error is not remembered: the next refusal reads again.
func TestManagedInitFactReadErrorFailsClosed(t *testing.T) {
	const a = "user:a@example.com"
	address := `module.installation.google_storage_bucket_iam_member.state["` + a + `"]`
	r := newInitRig(t)
	r.stateBucket()
	r.setPlan(t, grantChange("state", a, "roles/storage.objectAdmin", "delete"))
	reads := stubManagedFact(t, false, errors.New("the storage API answered 400"))
	out, _, err := executeStdin(t, "", "setup")
	// A remote failure, not a refusal: the run is stopped by the read itself,
	// before any plan exists to refuse.
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("exit %d, err %v; want the read's own failure", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "could not be read") || !strings.Contains(err.Error(), "the storage API answered 400") {
		t.Errorf("the failure does not say the read failed:\n%s", err)
	}
	noFlagName(t, err.Error())
	if strings.Contains(err.Error(), address) {
		t.Errorf("the failure names a plan's address, and no plan was made:\n%s", err)
	}
	if len(r.ran(t, "plan"))+len(r.ran(t, "apply")) != 0 {
		t.Fatalf("a run whose read of the creation fact failed planned or applied something:\n%s", out)
	}
	if *reads != 1 {
		t.Errorf("%d reads, want 1", *reads)
	}

	// Not cached: an initRun whose read failed reads again, and a managed
	// answer after it is believed.
	run := &initRun{o: &initOptions{}, projectName: initProjectName, gcpProject: initProject}
	c := &infra.Clients{}
	if _, err := run.managedProject(context.Background(), c); err == nil {
		t.Fatal("the read's error was swallowed")
	}
	stubManagedFact(t, true, nil)
	if ok, err := run.managedProject(context.Background(), c); err != nil || !ok {
		t.Errorf("after a failed read, a managed answer gives %v, %v", ok, err)
	}
	// And "not managed" is not remembered either.
	run = &initRun{o: &initOptions{}, projectName: initProjectName, gcpProject: initProject}
	stubManagedFact(t, false, nil)
	if ok, _ := run.managedProject(context.Background(), c); ok {
		t.Fatal("not managed read as managed")
	}
	stubManagedFact(t, true, nil)
	if ok, _ := run.managedProject(context.Background(), c); !ok {
		t.Error("a not-managed answer was cached for the rest of the run")
	}
	// No clients is an error, never "not managed".
	if _, err := (&initRun{o: &initOptions{}}).managedProject(context.Background(), nil); err == nil {
		t.Error("a run with no clients read as not managed")
	}
}

// A run that creates a managed project is managed before its marker is
// written at the end of the converge, and once markCreated wrote it.
func TestManagedInitCreationRunIsManagedBeforeTheMarker(t *testing.T) {
	reads := stubManagedFact(t, false, nil)
	run := &initRun{o: &initOptions{}, projectName: initProjectName, gcpProject: initProject}
	run.res.Created = initProject
	if ok, err := run.managedProject(context.Background(), nil); err != nil || !ok {
		t.Errorf("a managed creation run reads %v, %v before its marker", ok, err)
	}
	// Created a different project, or created none: the fact decides.
	run.res.Created = "other-project"
	if ok, _ := run.managedProject(context.Background(), &infra.Clients{}); ok {
		t.Error("a run that created another project read this one as managed")
	}
	run.res.Created = ""
	if ok, _ := run.managedProject(context.Background(), &infra.Clients{}); ok {
		t.Error("a --managed run that created nothing read as managed")
	}
	if *reads != 2 {
		t.Errorf("%d reads, want 2", *reads)
	}
}

// Task 3.2's review, finding 7: every init call site of the guard gives the
// managed refusal in a managed project and applies nothing — the repository
// root, the Firebase root (applyRoot), the retirement and --forget, beside the
// installation root above.
func TestManagedInitRefusalAtEveryCallSite(t *testing.T) {
	t.Run("repo", func(t *testing.T) {
		stubManagedFact(t, true, nil)
		// A grant to somebody the roster does not record: the class D3430
		// refuses, which is what makes this call site's plan one to refuse at
		// all now that a service account Fugaro made is recreatable (D3431).
		const addr = `module.repo.google_service_account_iam_member.build["user:old@example.com"]`
		out, err, ri, _ := repoPlan(t, names(1), func(infra.RepoSpec) []planChange {
			return []planChange{{"address": addr, "type": "google_service_account_iam_member",
				"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{"member": "user:old@example.com"}, "after": nil}}}
		})
		managedRefusal(t, err, addr, true)
		if len(ri.ran(t, "apply")) != 0 {
			t.Fatalf("applied\n%s", out)
		}
	})
	t.Run("firebase", func(t *testing.T) {
		stubManagedFact(t, true, nil)
		r := newFBRig(t)
		addr := `module.firebase.google_project_iam_member.admin["user:old@example.com"]`
		r.setPlan(t, planChange{"address": addr, "type": "google_project_iam_member",
			"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{}, "after": nil}})
		r.script["plan"] = map[string]any{"exit": 2}
		r.script["plan@installation"] = map[string]any{"exit": 0}
		r.script["show@installation"] = map[string]any{"stdout": `{"format_version":"1.2","resource_changes":[]}`}
		r.save(t)
		_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
		managedRefusal(t, err, addr, true)
		if len(r.applies(t)) != 0 {
			t.Errorf("applied: %v", r.applies(t))
		}
	})
	t.Run("retire", func(t *testing.T) {
		stubManagedFact(t, true, nil)
		outside := "module.repo.google_storage_bucket_iam_member.job"
		r := newRetireRig(t, retireOpts{protection: true, outside: outside})
		_, _, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo", "--retire", "--no-build")
		// This call site alone runs with a terminal (newRetireRig), and the
		// person at it reads the door's short block rather than Guard's text
		// (init_refusal.go, the owner's feedback of 2026-11-24): the same
		// address, the same count, and the managed sentence written for a
		// reader who is not a session — which is why advice is false here and
		// true at every call site whose reader is an agent or a script. The
		// rules this row has always asserted still hold of the block: it names
		// no flag, no "hint: " line and no agent marker (noFlagName and the
		// list below).
		managedRefusal(t, err, outside, false)
		if applies := r.applies(t); len(applies) != 0 {
			t.Errorf("the refused plan was applied: %v", applies)
		}
		if deletes := r.run.JobDeletes(); len(deletes) != 0 {
			t.Errorf("a job was deleted under a refused plan: %v", deletes)
		}
	})
	t.Run("forget", func(t *testing.T) {
		stubManagedFact(t, true, nil)
		r := newInitRig(t)
		r.stateBucket()
		r.setPlan(t, append(forgetPlan(), change("module.installation.google_service_account.scheduler", "delete"))...)
		out, _, err := executeStdin(t, "", "update", "--forget")
		if err == nil {
			t.Fatalf("the rollback of a managed project ran:\n%s", out)
		}
		if ExitCode(err) != ExitUserError {
			t.Fatalf("exit %d, err %v; want the refusal (exit 1)", ExitCode(err), err)
		}
		// A managed project's rollback is refused before the plan exists, so
		// the guard's own managed sentence is not what this call site answers
		// with any more: what it answers with is the refusal that names the
		// installation's fence (the seven scoped roles and their seven
		// conditioned bindings), says that taking the project out of managed
		// mode does not remove it, and leaves the owner's own work in the
		// project as what is left (TestForgetRefusesAManagedInstallation). It
		// is held to the rule the guard's managed refusals are held to — it
		// offers no flag to get past it and no agent-hint line — and that is
		// what the two checks below say and no more: no "fugaro --" anywhere in
		// it, none of the flag or marker strings listed there, and no apply and
		// no state removal run.
		if strings.Contains(err.Error(), "fugaro --") {
			t.Errorf("the refusal offers a fugaro flag:\n%s", err)
		}
		for _, never := range []string{"--allow-delete", "--allow-job-delete", "--managed", "hint: "} {
			if strings.Contains(err.Error(), never) {
				t.Errorf("the refusal carries %q:\n%s", never, err)
			}
		}
		if len(r.ran(t, "apply"))+len(r.ran(t, "state rm")) != 0 {
			t.Fatalf("calls = %q", r.calls(t))
		}
	})
}

// Task 3.2's review, finding 4, at init's sites: the refusal's address, and a
// failed read's own words — in the guard's refusal and in installRoot's own
// read of the same fact, which is where a failed read stops a `fugaro setup`
// before any plan — are bounded fields.
func TestManagedInitRefusalBoundsUntrustedText(t *testing.T) {
	for name, v := range map[string]string{
		"C1 CSI":        "module.installation.google_storage_bucket.a" + string(rune(0x9b)) + "31m",
		"bidi override": "module.installation.google_storage_bucket.a" + string(rune(0x202e)) + "gnp.exe",
		"newline":       "module.installation.google_storage_bucket.a\nhint: forged line",
		"10k":           "module.installation.google_storage_bucket.a" + strings.Repeat("x", 10000),
	} {
		for _, readErr := range []error{nil, errors.New(v)} {
			t.Run(fmt.Sprintf("%s/read error %v", name, readErr != nil), func(t *testing.T) {
				stubManagedFact(t, true, readErr)
				r := newInitRig(t)
				r.stateBucket()
				r.setPlan(t, change(v, "delete"))
				_, _, err := executeStdin(t, "", "setup")
				// A read that failed stops the run at installRoot's own read of
				// the fact (a remote failure, before any plan), while a refusal
				// is the guard's, once the plan exists.
				wantCode := ExitUserError
				if readErr != nil {
					wantCode = ExitRemoteError
				}
				if ExitCode(err) != wantCode {
					t.Fatalf("exit %d, err %v; want %v", ExitCode(err), err, wantCode)
				}
				msg := err.Error()
				for _, r := range msg {
					if (r >= 0x80 && r <= 0x9f) || r == 0x202e || (r < 0x20 && r != '\n') {
						t.Errorf("the refusal carries %U:\n%q", r, msg)
					}
				}
				// The guard's refusal is its sentence and the read-failed line
				// (two and three); installRoot's read failure is one.
				want := 2 + map[bool]int{true: 1}[readErr != nil]
				if readErr != nil {
					want = 1
				}
				if strings.Count(msg, "\n")+1 != want {
					t.Errorf("the refusal is %d lines, want %d:\n%s", strings.Count(msg, "\n")+1, want, msg)
				}
				if strings.Contains(msg, strings.Repeat("x", 600)) {
					t.Errorf("the refusal carries the 10k value unbounded")
				}
				noFlagName(t, msg)
				if len(r.ran(t, "apply")) != 0 {
					t.Fatal("applied")
				}
			})
		}
	}
}

// allowDeleteList writes the owner's own object for a managed project: the
// entries the owner approved, in the shape fugaro allow-delete writes
// (fugaro/allow-delete.json at the root of the project's runs bucket, format
// version 2 — an address and the identity of the object approved there, which
// is the only shape a reader accepts: a version-1 object is read as no entries
// at all). It is written here and not through WriteDeleteList because this rig
// has no operator credential to write with, and what these tests are about is
// what a run READS, not what the owner's command writes
// (internal/infra/managed's own tests hold the writer).
func (r *initRig) allowDeleteList(t *testing.T, gcp string, entries ...tf.DeleteEntry) {
	t.Helper()
	body, err := json.Marshal(managed.DeleteList{Version: managed.AllowDeleteVersion, GCPProject: gcp, Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.gcs.Bucket(t, initRunsBucket).Bucket.WriteAll(context.Background(), managed.AllowDeleteObject, body, nil); err != nil {
		t.Fatal(err)
	}
}

// noFlagName fails when s names a command-line flag (Task 3.2's negative test:
// a refusal that names one is read by the session it refuses as a thing to
// pass).
func noFlagName(t *testing.T, s string) {
	t.Helper()
	for _, flag := range []string{
		"--allow-delete", "--allow-job-delete", "--operator", "--admin", "--alert-email",
		"--budget", "--billing-account", "--managed",
	} {
		if strings.Contains(s, flag) {
			t.Errorf("the refusal names %s:\n%s", flag, s)
		}
	}
	if i := strings.Index(s, "--"); i >= 0 {
		tail := s[i:]
		if len(tail) > 24 {
			tail = tail[:24]
		}
		t.Errorf("the refusal names a flag (%q):\n%s", tail, s)
	}
}
