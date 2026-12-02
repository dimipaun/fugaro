package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	// fpID is the installation's own GCP project: the budget backend lives in
	// the project setup made Fugaro's (D7) — created, or adopted where it was
	// already there and held nothing of Fugaro's — never in a Firebase project
	// of another id.
	fpID             = initProject
	fpSigner         = "fugaro-token-signer@" + initProject + ".iam.gserviceaccount.com"
	fpAPIKey         = "AIzaSyA0123456789abcdefghijklmnopqrstu"
	historyAccount   = "fugaro-history@proj-1234.iam.gserviceaccount.com"
	historyImagePath = "us-east5-docker.pkg.dev/proj-1234/" + infra.BaseRegistry + "/" + infra.HistoryImagePackage + ":latest"
)

// fbRig is the init rig plus the fakes of update --firebase-project: Cloud Billing, the
// project's Realtime Database, and a Firebase project with billing.
type fbRig struct {
	*initRig
	billing *gcpfake.Billing
	db      *gcpfake.RTDB
	fbdb    *gcpfake.FirebaseDB
	idt     *gcpfake.IdentityToolkit
	fs      *gcpfake.Firestore
	rules   *gcpfake.FirebaseRules
	keys    *gcpfake.APIKeys
	fp      string
}

func newFBRig(t *testing.T) *fbRig { return newFBRigFor(t, fpID) }

// newFBRigFor is the rig with the Firebase project fp: another project than
// the installation's (the two-project layout), or initProject itself.
func newFBRigFor(t *testing.T, fp string) *fbRig {
	t.Helper()
	theRunCarriesItsOwnAnswer(t)
	r := &fbRig{initRig: newInitRig(t), billing: gcpfake.NewBilling(t), db: gcpfake.NewRTDB(t), fbdb: gcpfake.NewFirebaseDB(t), fp: fp}
	r.idt = gcpfake.NewIdentityToolkit(t, nil, "key", fp)
	r.fs, r.rules = gcpfake.NewFirestore(t), gcpfake.NewFirebaseRules(t, fp)
	r.fs.RemoveDatabase() // a fresh Firebase project has none
	r.keys = gcpfake.NewAPIKeys(t)
	r.fbdb.AddInstanceFull(fp, "us-central1", fp+"-default-rtdb", "DEFAULT_DATABASE", "ACTIVE", r.db.URL)
	r.stateBucket()
	if fp != initProject {
		r.crm.AddProject(fp, 987654321098)
	}
	r.billing.SetBilling(fp, true)
	r.crm.SetPolicy(initProject,
		gcpfake.Binding{Role: "roles/owner", Members: []string{"user:owner@example.com", "group:owners@example.com", "domain:example.com"}},
		gcpfake.Binding{Role: "roles/editor", Members: []string{"user:editor@example.com", "serviceAccount:123456789012-compute@developer.gserviceaccount.com",
			"serviceAccount:123456789012@cloudservices.gserviceaccount.com", "deleted:user:gone@example.com?uid=1"}},
		gcpfake.Binding{Role: "roles/viewer", Members: []string{"user:viewer@example.com"}},
	)
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(string(b), "no_auth: true }", "cloud_billing: "+r.billing.URL+"/, firebase_database: "+r.fbdb.URL+"/, api_keys: "+r.keys.URL+"/, identity_toolkit: "+r.idt.URL+"/, firestore: "+r.fs.URL+", firebase_rules: "+r.rules.URL+", no_auth: true }", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"history_service_account": historyAccount, "history_job": nil})}
	r.script["output@firebase"] = map[string]any{"stdout": r.firebaseOutputs(t)}
	// The workspace's own project's root plans too in a run whose config
	// declares a workspace (init_stages.go, W3), and its cover is its OWN and
	// not the installation's (internal/infra/tf's WorkspaceNotCovered): the
	// fixture this rig scripts for every root is the installation's plan,
	// which that cover refuses by name. What is answered here is the converged
	// state — the workspace's own service account and its one grant already
	// exist — because the tests built on this rig are about the record, the
	// rules and the gate, and not about that root. A test that is about the
	// root builds its own rig (workspace_create_test.go's newWSCreateRig).
	r.script["plan@workspace"] = map[string]any{"exit": 0}
	r.save(t)
	return r
}

func (r *fbRig) firebaseOutputs(t *testing.T) string {
	t.Helper()
	out := map[string]any{}
	for k, v := range map[string]string{"rtdb_url": r.db.URL, "firebase_api_key": fpAPIKey, "token_signer": "fugaro-token-signer@" + r.fp + ".iam.gserviceaccount.com", "firebase_project": r.fp} {
		out[k] = map[string]any{"value": v, "type": "string", "sensitive": false}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// historyImage makes the history image's latest tag exist in the base
// registry.
func (r *fbRig) historyImage() {
	r.ar.AddRepository(initProject, "us-east5", infra.BaseRegistry, map[string]string{"fugaro": "managed"})
	r.ar.SetTag(initProject, "us-east5", infra.BaseRegistry, infra.HistoryImagePackage, "latest")
}

// names is the confirmation typed n times.
func names(n int) string { return strings.Repeat(initProjectName+"\n", n) }

type tfCall struct {
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
}

// applies are the roots terraform applied in, in order.
func (r *initRig) applies(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var roots []string
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var c tfCall
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatal(err)
		}
		if len(c.Args) > 0 && c.Args[0] == "apply" {
			roots = append(roots, filepath.Base(c.Dir))
		}
	}
	return roots
}

func (r *fbRig) fbRoot() string {
	return filepath.Join(os.Getenv("XDG_STATE_HOME"), "fugaro", "terraform", initProject, "firebase", "gcp", "roots", "firebase")
}

func (r *fbRig) fbVars(t *testing.T) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.fbRoot(), infra.VarsFile))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (r *fbRig) localConfig(t *testing.T) *localcfg.Config {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return lc
}

func strs(v any) []string {
	var out []string
	for _, e := range v.([]any) {
		out = append(out, e.(string))
	}
	return out
}

// Each of the three applies and the database has its own plan and its own
// banner: a person at the terminal reads four separate confirmations and every
// step goes on, with nothing typed (T7). The Firestore database's location is
// not one of them (LP10, D3090): the step that creates it prints where and
// creates it, and the run reads no line for it. Where nobody can confirm the
// first step, it is left and nothing after it happens.
func TestInitFirebaseThreeAppliesConfirmedSeparately(t *testing.T) {
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "setup", "--firebase-project", fpID, "--budget-mode", "observe")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := r.applies(t), []string{"installation", "firebase", "installation"}; !slices.Equal(got, want) {
		t.Fatalf("applies in %v, want %v", got, want)
	}
	if n := strings.Count(out, "⚠ CONFIRM"); n != 4 {
		t.Errorf("%d confirmations, want 4 (three applies and the database):\n%s", n, out)
	}
	for _, want := range []string{"to the Firebase project proj-1234", "(the history job and its sweep schedule)", "writes the database as listed"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if r.db.RulePuts() != 1 {
		t.Errorf("rules deployed %d times", r.db.RulePuts())
	}

	// A run nobody can confirm stops at its first step: the second apply and
	// the database are never reached.
	r2 := newFBRig(t)
	r2.historyImage()
	noTerminal(t)
	_, _, err = executeStdin(t, "", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "needs a real terminal") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if got := r2.applies(t); len(got) != 0 {
		t.Errorf("applies = %v", got)
	}
	if r2.db.RulePuts() != 0 || r2.db.Value("fugaro") != nil {
		t.Errorf("the database was written without its confirmation: rules %d, fugaro %v", r2.db.RulePuts(), r2.db.Value("fugaro"))
	}
}

// The Firebase project is only read: never created, no billing linked.
func TestInitFirebaseNeverCreatesProject(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	for name, reqs := range map[string][]gcpfake.Request{"crm": r.crm.Requests(), "billing": r.billing.Requests()} {
		for _, q := range reqs {
			read := q.Method == "GET" || strings.HasSuffix(q.Path, ":getIamPolicy")
			if !read || strings.Contains(q.Path, ":create") || strings.Contains(q.Path, "updateBillingInfo") {
				t.Errorf("%s: %s %s", name, q.Method, q.Path)
			}
		}
	}

	// Another project, there or not, stops before any plan: the budget backend
	// goes in the installation's own project and nowhere else.
	r2 := newFBRig(t)
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", "aurora-missing")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "is not the installation's GCP project") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(r2.ran(t, "plan")) != 0 || len(r2.ran(t, "apply")) != 0 {
		t.Errorf("calls = %q", r2.calls(t))
	}
	for _, q := range r2.crm.Requests() {
		if q.Method != "GET" && !strings.HasSuffix(q.Path, ":getIamPolicy") {
			t.Errorf("crm: %s %s", q.Method, q.Path)
		}
	}
}

// A Cloud Billing API that is off is turned on in the installation's own
// project, and the run goes on: update converges with no step of the person's.
func TestInitFirebaseBillingAPIDisabled(t *testing.T) {
	r := newFBRig(t)
	r.su.Disable("cloudbilling.googleapis.com", r.billing.Server)
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err != nil && (strings.Contains(err.Error(), "Cloud Billing") || strings.Contains(err.Error(), "quota project")) {
		t.Fatalf("the billing read was not converged: %v", err)
	}
	if !r.su.Enabled("cloudbilling.googleapis.com") {
		t.Errorf("cloudbilling was not enabled: %v", r.su.Enables())
	}
	for _, q := range r.su.Requests() {
		if strings.Contains(q.Path, "cloudbilling") && strings.HasSuffix(q.Path, ":enable") && !strings.Contains(q.Path, "/projects/"+initProject+"/") {
			t.Errorf("enabled outside the installation's project: %s", q.Path)
		}
	}
}

func TestInitFirebaseNoBilling(t *testing.T) {
	r := newFBRig(t)
	r.billing.SetBilling(fpID, false)
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "no billing") || !strings.Contains(err.Error(), "--link-billing") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(r.ran(t, "apply")) != 0 {
		t.Errorf("calls = %q", r.calls(t))
	}
}

// The Firebase project may be the installation's own GCP project (design D3,
// revised 2026-10-04): the three applies run as ever, the Firebase root's
// tfvars name the one project and leave iam and cloudresourcemanager to the
// installation root, and the database, mark and config are written.
func TestInitFirebaseSameProject(t *testing.T) {
	r := newFBRigFor(t, initProject)
	r.historyImage()
	fakeTerminal(t)
	out, _, err := executeStdin(t, names(3)+"us-east5\n"+names(1), "setup", "--firebase-project", initProject, "--budget-mode", "observe")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := r.applies(t), []string{"installation", "firebase", "installation"}; !slices.Equal(got, want) {
		t.Fatalf("applies in %v, want %v", got, want)
	}
	v := r.fbVars(t)
	if v["project"] != initProject || v["history_account"] != historyAccount {
		t.Errorf("tfvars project %v, history account %v", v["project"], v["history_account"])
	}
	if got := strs(v["skip_apis"]); !slices.Equal(got, infra.SharedAPIs) {
		t.Errorf("skip_apis = %v, want %v", got, infra.SharedAPIs)
	}
	if !strings.Contains(out, "Warning: the Firebase project is the installation's own project") || !strings.Contains(out, "123456789012-compute@developer.gserviceaccount.com (roles/editor)") ||
		!strings.Contains(out, "iam.automaticIamGrantsForDefaultServiceAccounts") {
		t.Errorf("no warning about the default Compute account's roles/editor in\n%s", out)
	}
	lc := r.localConfig(t)
	if lc.Budget == nil || lc.Budget.FirebaseProject != initProject || lc.GCPProject != initProject || lc.Budget.RTDBURL != r.db.URL {
		t.Errorf("budget config = %+v (gcp_project %s)", lc.Budget, lc.GCPProject)
	}
	if r.db.RulePuts() != 1 || r.db.Value("fugaro") == nil {
		t.Errorf("the database was not written: rules %d, fugaro %v", r.db.RulePuts(), r.db.Value("fugaro"))
	}
	for _, want := range []string{"to the Firebase project " + initProject, "(the history job and its sweep schedule)"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// --plan-only with the Firebase project the installation's own makes the same
// checks and applies nothing.
func TestInitFirebaseSameProjectPlanOnly(t *testing.T) {
	r := newFBRigFor(t, initProject)
	out, _, err := executeStdin(t, "", "setup", "--firebase-project", initProject, "--plan-only")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := r.applies(t); len(got) != 0 {
		t.Errorf("applies = %v", got)
	}
}

// TestInitFirebaseRefusesAnotherProject: the two-project layout is gone:
// --firebase-project naming another project than the installation's own is
// refused in both doors before anything is read, planned or applied.
func TestInitFirebaseRefusesAnotherProject(t *testing.T) {
	for _, door := range []string{"setup", "update"} {
		t.Run(door, func(t *testing.T) {
			r := newFBRig(t)
			fakeTerminal(t)
			_, _, err := executeStdin(t, names(3), door, "--firebase-project", "aurora-fp", "--budget-mode", "observe")
			if ExitCode(err) != ExitUserError || !strings.Contains(errString(err), "--firebase-project aurora-fp is not the installation's GCP project "+initProject) {
				t.Fatalf("exit %d, err %v", ExitCode(err), err)
			}
			if len(r.ran(t, "plan")) != 0 || len(r.ran(t, "apply")) != 0 {
				t.Errorf("calls = %q", r.calls(t))
			}
		})
	}
}

// A database holding data and no mark is not ours: refused before the
// Firebase root is applied, and again before anything is written.
func TestInitFirebaseRefusesUnmarkedData(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	r.db.Set("somebody/else", "data")
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "no Fugaro mark") || !strings.Contains(err.Error(), "somebody") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if got := r.applies(t); len(got) != 0 {
		t.Errorf("applies = %v: nothing may be applied (not even the first, and no grant on the Firebase project) over unmarked data", got)
	}
	if r.db.RulePuts() != 0 || r.db.Value("fugaro") != nil || r.db.Value("config") != nil {
		t.Errorf("the database was written: %v", r.db.Value(""))
	}

	// Another Fugaro project's mark.
	r2 := newFBRig(t)
	r2.db.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "other", "gcp_project": "proj-1234", "version": 1})
	_, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), `mark of project "other"`) {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}

	// The same Fugaro name in another GCP project is another installation.
	r4 := newFBRig(t)
	r4.db.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": "other-gcp-project", "version": 1})
	_, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "other-gcp-project") || len(r4.applies(t)) != 0 {
		t.Fatalf("exit %d, err %v, applies %v", ExitCode(err), err, r4.applies(t))
	}

	// A database whose project name is another's, though marked as ours.
	r3 := newFBRig(t)
	r3.db.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	r3.db.Set("fugaro/project", "other")
	_, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "belongs to another Fugaro project") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if r3.db.RulePuts() != 0 {
		t.Error("rules deployed over another project's database")
	}
}

// The Firebase root's admins are the GCP project's owners and editors who
// are users or groups; Google's default service accounts, domain: and
// deleted members are left out, and nothing Fugaro manages is accepted.
func TestInitFirebaseOwnersToTfvars(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-admin", "user:boss@example.com",
		"--operator", "user:l@example.com", "--admin", "user:op@example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	v := r.fbVars(t)
	if got, want := strs(v["admins"]), []string{"group:owners@example.com", "user:editor@example.com", "user:owner@example.com"}; !slices.Equal(got, want) {
		t.Errorf("admins = %v, want %v", got, want)
	}
	if got := strs(v["budget_admins"]); !slices.Equal(got, []string{"user:boss@example.com"}) {
		t.Errorf("budget_admins = %v", got)
	}
	if got := strs(v["launchers"]); !slices.Equal(got, []string{"user:l@example.com", "user:op@example.com"}) {
		t.Errorf("launchers = %v", got)
	}
	if v["project"] != fpID || v["fugaro_project"] != initProjectName || v["history_account"] != historyAccount {
		t.Errorf("vars = %v", v)
	}
	names, _ := v["names"].(map[string]any)
	if names["signer_account_id"] != "fugaro-token-signer" || names["minter_role_id"] != "fugaroTokenMinter" {
		t.Errorf("names = %v", names)
	}
	for _, m := range append(strs(v["admins"]), strs(v["budget_admins"])...) {
		if strings.Contains(m, "gserviceaccount") || strings.HasPrefix(m, "domain:") || strings.HasPrefix(m, "deleted:") {
			t.Errorf("admin %s", m)
		}
	}
	if !strings.Contains(out, "not a budget admin") || !strings.Contains(out, "123456789012-compute@developer.gserviceaccount.com") {
		t.Errorf("the skipped members are not said:\n%s", out)
	}
	if got := r.localConfig(t).Terraform.BudgetAdmins; !slices.Equal(got, []string{"user:boss@example.com"}) {
		t.Errorf("terraform.budget_admins = %v", got)
	}
}

func TestInitFirebaseRefusesBadMembers(t *testing.T) {
	for name, args := range map[string][]string{
		"job account":     {"--budget-admin", "serviceAccount:fugaro-aurora-web-1a2b3c@proj-1234.iam.gserviceaccount.com"},
		"build account":   {"--budget-admin", "serviceAccount:fugaro-b-aurora-9f8e7d@proj-1234.iam.gserviceaccount.com"},
		"scheduler":       {"--operator", "serviceAccount:fugaro-scheduler@proj-1234.iam.gserviceaccount.com"},
		"history":         {"--admin", "serviceAccount:fugaro-history@proj-1234.iam.gserviceaccount.com"},
		"signer":          {"--budget-admin", "serviceAccount:fugaro-token-signer@proj-1234.iam.gserviceaccount.com"},
		"domain operator": {"--operator", "domain:example.com"},
		"wildcard admin":  {"--admin", "user:*@example.com"},
		"bare address":    {"--budget-admin", "boss@example.com"},
		"all users":       {"--budget-admin", "allUsers"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFBRig(t)
			_, _, err := executeStdin(t, "us-east5\n", append([]string{"setup", "--firebase-project", fpID}, args...)...)
			if ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d, err %v", ExitCode(err), err)
			}
			if len(r.ran(t, "apply")) != 0 {
				t.Errorf("applied before refusing: %q", r.calls(t))
			}
		})
	}
}

// The rules are deployed after the second apply, behind their own
// confirmation, and are the generated ones.
func TestRulesDeployedAfterSecondApply(t *testing.T) {
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	want, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	var live, gen any
	if err := json.Unmarshal(r.db.Rules(), &live); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(want, &gen)
	a, _ := json.Marshal(live)
	b, _ := json.Marshal(gen)
	if r.db.RulePuts() != 1 || !bytes.Equal(a, b) {
		t.Errorf("rules puts %d; deployed rules differ from the generated ones", r.db.RulePuts())
	}
	var puts []string
	for _, q := range r.db.Requests() {
		if q.Method == "PUT" {
			puts = append(puts, strings.TrimSuffix(q.Path, ".json"))
		}
	}
	// The rules go in last of the database's own writes, over a database that
	// is already marked and configured: the mark is written before them. The
	// four writes after them are the generation markers, which exist to say
	// the deploy above succeeded and must not be there otherwise
	// (TestRulesMarkerOnlyAfterTheRulesDeploy): the document's generation and,
	// beside it, the credentials children's own (credentials-service plan, task
	// C1.3), the workspace family's (workspaces plan, task W3) and the
	// orchestrator subtree's (stateless orchestrator plan, O2), which the same
	// deploy carries because they ride on the same document.
	if len(puts) < 5 || puts[0] != "/fugaro/mark" || puts[len(puts)-5] != "/.settings/rules" ||
		puts[len(puts)-4] != "/"+projectpolicy.PathRulesMarker() ||
		puts[len(puts)-3] != "/"+rules.PathCredsRulesMarker() ||
		puts[len(puts)-2] != "/"+rules.PathWorkspaceRulesMarker() ||
		puts[len(puts)-1] != "/"+rules.PathOrchestratorRulesMarker() {
		t.Errorf("PUT order = %v", puts)
	}
}

// TestRulesMarkerOnlyAfterTheRulesDeploy: config/limits/policyRules records
// which generation of the rules is deployed, and the runner (phase 1 task 1.3)
// reads it so it never decodes a policy the deployed rules do not protect. A
// marker written without a successful deploy — or before one — would halt
// every budget-on run of a database whose rules were never deployed, so the
// marker is written only after the deploy, and a deploy that fails leaves no
// marker at all.
//
// The credentials children's marker (`config/limits/credsRules`, plan task
// C1.3), the workspace family's (`config/limits/workspaceRules`, workspaces
// plan task W3) and the orchestrator subtree's (`config/limits/orchestratorRules`,
// stateless orchestrator plan, O2) are written by the same deploy and for the
// same reason, so they are pinned here too: absent after a refused deploy, at
// this binary's generation after one that succeeded, and beside — never on top
// of — the largest lease. A Realtime Database carries ONE rules document, so
// the four generations ride on it together and each counts its own changes. The
// daemon's gate reads the orchestrator one before it writes any state, so a
// marker left behind by a deploy that did not happen is a daemon writing into a
// subtree the deployed rules do not carry.
func TestRulesMarkerOnlyAfterTheRulesDeploy(t *testing.T) {
	marker := func(r *fbRig) any { return r.db.Value(projectpolicy.PathRulesMarker()) }
	credsMarker := func(r *fbRig) any { return r.db.Value(rules.PathCredsRulesMarker()) }
	wsMarker := func(r *fbRig) any { return r.db.Value(rules.PathWorkspaceRulesMarker()) }
	orchMarker := func(r *fbRig) any { return r.db.Value(rules.PathOrchestratorRulesMarker()) }

	fakeTerminal(t)

	// A refused rules deploy: init fails and leaves no marker.
	refused := newFBRig(t)
	refused.historyImage()
	refused.db.DenyRules(1)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err == nil {
		t.Fatal("init reported success although the rules deploy was refused")
	}
	if got := marker(refused); got != nil {
		t.Errorf("%s = %#v after a refused rules deploy, want it absent: the runner would read a policy these rules do not protect", projectpolicy.PathRulesMarker(), got)
	}
	// The credentials children's marker is the same claim about a different
	// generation (credentials-service plan, task C1.3): a cascade launch reads it
	// to know the deployed document carries `/creds` and the entry's new
	// children, so it must not survive a deploy that did not happen.
	if got := credsMarker(refused); got != nil {
		t.Errorf("%s = %#v after a refused rules deploy, want it absent: a cascade launch would pass the marker gate on rules that do not carry the children", rules.PathCredsRulesMarker(), got)
	}
	// The workspace family's marker is the same claim about the family's own
	// generation (workspaces plan, task W3): it says the database runs under the
	// record, the token hashes, the meter and the rollup, so it must not survive
	// a deploy that did not happen either.
	if got := wsMarker(refused); got != nil {
		t.Errorf("%s = %#v after a refused rules deploy, want it absent: the database would be read as running under a workspace family these rules do not carry", rules.PathWorkspaceRulesMarker(), got)
	}
	// The orchestrator subtree's marker is the same claim about its generation
	// (stateless orchestrator plan, O2): the daemon reads it before it writes any
	// state, so a marker left behind by a deploy that did not happen is a daemon
	// writing into a subtree the deployed rules do not carry.
	if got := orchMarker(refused); got != nil {
		t.Errorf("%s = %#v after a refused rules deploy, want it absent: the daemon's gate would pass on rules that carry no orchestrator subtree", rules.PathOrchestratorRulesMarker(), got)
	}
	if n := refused.db.RulePuts(); n != 0 {
		t.Errorf("rules deployed %d times, want 0", n)
	}

	// A deploy that succeeds records this generation.
	r := newFBRig(t)
	r.historyImage()
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	if r.db.RulePuts() != 1 {
		t.Errorf("rules deployed %d times, want 1", r.db.RulePuts())
	}
	num, ok := marker(r).(json.Number)
	if !ok || num.String() != strconv.Itoa(projectpolicy.RulesVersion) {
		t.Errorf("%s = %#v, want %d (RulesVersion): the runner compares them", projectpolicy.PathRulesMarker(), marker(r), projectpolicy.RulesVersion)
	}
	credsNum, ok := credsMarker(r).(json.Number)
	if !ok || credsNum.String() != strconv.Itoa(rules.CredsRulesVersion) {
		t.Errorf("%s = %#v, want %d (CredsRulesVersion)", rules.PathCredsRulesMarker(), credsMarker(r), rules.CredsRulesVersion)
	}
	wsNum, ok := wsMarker(r).(json.Number)
	if !ok || wsNum.String() != strconv.Itoa(rules.WorkspaceRulesVersion) {
		t.Errorf("%s = %#v, want %d (WorkspaceRulesVersion)", rules.PathWorkspaceRulesMarker(), wsMarker(r), rules.WorkspaceRulesVersion)
	}
	orchNum, ok := orchMarker(r).(json.Number)
	if !ok || orchNum.String() != strconv.Itoa(rules.OrchestratorRulesVersion) {
		t.Errorf("%s = %#v, want %d (OrchestratorRulesVersion)", rules.PathOrchestratorRulesMarker(), orchMarker(r), rules.OrchestratorRulesVersion)
	}
	// All four sit beside the largest lease, not on top of it.
	lim, _ := r.db.Value("config/limits").(map[string]any)
	if len(lim) != 5 || lim["maxReserveMicros"] == nil {
		t.Errorf("config/limits = %v, want the four markers beside maxReserveMicros", lim)
	}
}

// TestInitRefusesADatabaseFromANewerFugaro: the marker records which
// generation of the security rules is deployed, and a marker above this
// binary's RulesVersion says the rules came from a newer Fugaro. fugaro
// update --firebase-project deploys the rules *this* binary carries, so it
// must refuse rather than overwrite the newer installation's rules with older
// ones and record its own generation over the newer number — the state doctor
// warns about and tells the owner not to cause ("do not re-run 'fugaro update
// --firebase-project' with this binary", policy-rules-skew).
//
// Hand mutation this fails on: dropping the refusal from infra.DB.Plan, which
// rewrites the marker down to this binary's generation (and, on a real
// downgrade, redeploys the older rules document).
func TestInitRefusesADatabaseFromANewerFugaro(t *testing.T) {
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	if n := r.db.RulePuts(); n != 1 {
		t.Fatalf("rules deployed %d times, want 1 (the fixture)", n)
	}
	newer := projectpolicy.RulesVersion + 1
	r.db.Set(projectpolicy.PathRulesMarker(), newer)
	puts := len(r.db.Requests())
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a user error: an older binary must not deploy over a newer installation's rules", err)
	}
	for _, want := range []string{projectpolicy.PathRulesMarker(), "generation"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if got := r.db.Value(projectpolicy.PathRulesMarker()); got != json.Number(strconv.Itoa(newer)) {
		t.Errorf("%s = %#v, want %d: the refusal rewrote the newer installation's marker", projectpolicy.PathRulesMarker(), got, newer)
	}
	if n := r.db.RulePuts(); n != 1 {
		t.Errorf("rules deployed %d times, want 1: the older document was put over the newer one", n)
	}
	for _, q := range r.db.Requests()[puts:] {
		if q.Method == "PUT" || q.Method == "PATCH" {
			t.Errorf("the refused init wrote %s /%s", q.Method, q.Path)
		}
	}
}

// TestInitLeavesAnUpToDateMarkerAlone: a database whose rules are already the
// generated ones is not re-deployed, and a marker that already records this
// generation is not rewritten: init writes nothing at all.
func TestInitLeavesAnUpToDateMarkerAlone(t *testing.T) {
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	puts := len(r.db.Requests())
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	if n := r.db.RulePuts(); n != 1 {
		t.Errorf("the rules were deployed %d times, want 1: they are already the generated ones", n)
	}
	for _, q := range r.db.Requests()[puts:] {
		if q.Method == "PUT" || q.Method == "PATCH" {
			t.Errorf("the second init wrote %s /%s", q.Method, q.Path)
		}
	}
}

// The mark, the project's name (a plain string), the mode and the largest
// lease are written.
func TestMarkAndProjectWritten(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	mark, _ := r.db.Value("fugaro/mark").(map[string]any)
	if mark["managed_by"] != "fugaro" || mark["project"] != initProjectName || mark["gcp_project"] != initProject || len(mark) != 4 {
		t.Errorf("mark = %v", mark)
	}
	if got, ok := r.db.Value("fugaro/project").(string); !ok || got != initProjectName {
		t.Errorf("project = %#v", r.db.Value("fugaro/project"))
	}
	lim, _ := r.db.Value("config/limits").(map[string]any)
	if lim["maxReserveMicros"].(json.Number).String() != "5000000" {
		t.Errorf("limits = %v: without a max reserve the rules deny every lease", lim)
	}
	for _, c := range r.db.Credentials() {
		if c != "" {
			t.Errorf("credential %q sent to the fake, which takes none (no_auth)", c)
		}
	}
}

func TestBudgetModeSeedsRTDB(t *testing.T) {
	mode := func(r *fbRig) any { return r.db.Value("config/mode") }
	// modeSet records WHO chose the mode: the flag the operator passed, or
	// nobody, and the difference is what `fugaro update` reads before it
	// raises a seeded observe to enforce (D1548, task T16).
	modeSet := func(r *fbRig) any { return r.db.Value("config/modeSet") }

	fakeTerminal(t)

	// Without the flag an absent mode is seeded observe, and the jobs'
	// mode (the local config) is left alone.
	r := newFBRig(t)
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err != nil {
		t.Fatal(err)
	}
	// The local config is left alone: it writes no mode, and an installation
	// that writes none resolves observe (AB2, D3010, localcfg.BudgetMode).
	// Until D3009 this row read that empty mode as the off it was taken for,
	// and the flag's absence left the jobs' backend off — which is the state
	// the sentence asserted below used to describe.
	lc := r.localConfig(t)
	local := ""
	if lc.Budget != nil {
		local = lc.Budget.Mode
	}
	if mode(r) != "observe" || local != "" {
		t.Errorf("mode %v, local budget.mode %q: setup without the flag writes no mode", mode(r), local)
	}
	if s := modeSet(r); s != nil {
		t.Errorf("%s = %v: the seed of an absent mode is nobody's choice, and a node here would make `fugaro update` leave it observing for ever", budget.PathModeSet, s)
	}
	// And nothing says the jobs do not use the backend yet: that sentence named
	// a local mode that is off, and no installation is in that state any more —
	// an absent mode is observe, and the word itself is not a mode
	// (init_firebase.go's own condition is AB7's and I1's to drop).
	if strings.Contains(out, "budget.mode is off") {
		t.Errorf("setup named a budget mode this release does not have:\n%s", out)
	}
	// ... and a mode set since is kept by a run without the flag.
	r.db.Set("config/mode", "enforce")
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	if mode(r) != "enforce" {
		t.Errorf("mode = %v: a run without --budget-mode changed it", mode(r))
	}

	// observe on a fresh project sets both.
	r = newFBRig(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe"); err != nil {
		t.Fatal(err)
	}
	if mode(r) != "observe" || r.localConfig(t).BudgetMode() != localcfg.BudgetObserve {
		t.Errorf("mode %v, local %s", mode(r), r.localConfig(t).BudgetMode())
	}
	if s := modeSet(r); s != budget.ChosenByOwner {
		t.Errorf("%s = %v, want %q: a mode the operator asked for is the operator's own, and no later update may raise it",
			budget.PathModeSet, s, budget.ChosenByOwner)
	}

	// enforce needs the per-run cap the jobs enforce; refused before any apply.
	r = newFBRig(t)
	_, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "enforce")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "per_run_usd") || len(r.ran(t, "apply")) != 0 {
		t.Fatalf("exit %d, err %v, calls %q", ExitCode(err), err, r.calls(t))
	}
	// With it, enforce is still REFUSED while the database has no global
	// caps (an absent cap is a refusal in the rules: every run would halt),
	// before anything is applied or written, and says what to do instead.
	r.appendConfig(t, "budget: { per_run_usd: 5 }\n")
	_, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "enforce")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro budget set --global") || !strings.Contains(err.Error(), "--budget-mode observe") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(r.applies(t)) != 0 || r.db.Value("config/mode") != nil || r.db.RulePuts() != 0 {
		t.Errorf("enforce without caps changed something: applies %v, mode %v", r.applies(t), r.db.Value("config/mode"))
	}
	// Half the caps is no caps (on a database that is ours: marked).
	r.db.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	r.db.Set("config/caps/global", map[string]any{"dailyMicros": 150_000_000})
	if _, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "enforce"); ExitCode(err) != ExitUserError {
		t.Fatalf("daily cap alone: exit %d, err %v", ExitCode(err), err)
	}
	// Both caps: enforce is allowed and written.
	r.db.Set("config/caps/global", map[string]any{"dailyMicros": 150_000_000, "perRunMicros": 20_000_000})
	out, _, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "enforce")
	if err != nil {
		t.Fatal(err)
	}
	if mode(r) != "enforce" || r.localConfig(t).BudgetMode() != localcfg.BudgetEnforce {
		t.Errorf("mode %v, local %s", mode(r), r.localConfig(t).BudgetMode())
	}
	if s := modeSet(r); s != budget.ChosenByOwner {
		t.Errorf("%s = %v, want %q: --budget-mode enforce is the operator's own choice too",
			budget.PathModeSet, s, budget.ChosenByOwner)
	}
	if strings.Contains(out, "every run halts") {
		t.Errorf("a warning about missing caps with caps set:\n%s", out)
	}
	// The case that used to stand here — --budget-mode off turning the jobs'
	// backend off in the config while the database was still deployed — is the
	// flag's refusal now, and TestBudgetModeOffFlagIsRefused is its case (AB3).
}

// A first run with no database yet refuses enforce before any apply.
func TestBudgetModeEnforceRefusedOnFirstRun(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	r.appendConfig(t, "budget: { per_run_usd: 5 }\n")
	// Point the probe at a fake that lists no database.
	empty := gcpfake.NewFirebaseDB(t)
	b, _ := os.ReadFile(r.cfg)
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(b), "firebase_database: "+r.fbdb.URL, "firebase_database: "+empty.URL, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "enforce")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--budget-mode observe") || len(r.applies(t)) != 0 {
		t.Fatalf("exit %d, err %v, applies %v", ExitCode(err), err, r.applies(t))
	}
	// Observe is fine, and the post-apply path would check the new database.
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe"); err != nil {
		t.Fatal(err)
	}
}

// A second run changes nothing: no apply, no database write, no config
// rewrite, and no confirmation.
func TestInitFirebaseIdempotent(t *testing.T) {
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	before := logNames(t, "setup")
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe"); err != nil {
		t.Fatal(err)
	}
	cfgBefore, _ := os.ReadFile(r.cfg)
	valueBefore, _ := json.Marshal(r.db.Value(""))
	puts := r.db.RulePuts()
	reqs := len(r.db.Requests())
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	applies := len(r.applies(t))

	out, _, err := executeStdin(t, "", "setup", "--firebase-project", fpID, "--budget-mode", "observe")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := len(r.applies(t)); got != applies {
		t.Errorf("a second run applied %d more", got-applies)
	}
	cfgAfter, _ := os.ReadFile(r.cfg)
	valueAfter, _ := json.Marshal(r.db.Value(""))
	if !bytes.Equal(cfgBefore, cfgAfter) || !bytes.Equal(valueBefore, valueAfter) || r.db.RulePuts() != puts {
		t.Errorf("a second run changed something:\n%s\n%s", cfgBefore, cfgAfter)
	}
	for _, q := range r.db.Requests()[reqs:] {
		if q.Method != "GET" {
			t.Errorf("the database got %s %s", q.Method, q.Path)
		}
	}
	if strings.Contains(out, "⚠ CONFIRM") {
		t.Errorf("a confirmation on an unchanged installation:\n%s", out)
	}
	// The run's own word about the config is the account of the step that writes
	// it, so the screen carries it only where the run kept no log (G5): read
	// beside it either way, and only the logs these two runs added (logsAdded).
	if account := out + logsAdded(t, before, "setup"); !strings.Contains(account, "is up to date") {
		t.Errorf("no word that the config is up to date:\n%s", account)
	}
}

// TestTheFirebaseRootWritesNoMinterSwitch is LM18 at the root the people's
// minter rows lived in: that module declares neither the rows nor the switch
// that gated them any more (deploy/terraform/terraform_test.go), and this root
// must hand Terraform no `people_minter` — an undeclared argument Terraform
// warns about on every plan of every installation.
//
// The document is written with the switch alone, which is what an installation
// that took LM14's update holds: the run rebuilds this root's tfvars from its
// own spec, so the key goes with the release that stopped declaring it, and the
// `history_account` the rebuilt document does carry is what says the run wrote
// it rather than left the test's.
func TestTheFirebaseRootWritesNoMinterSwitch(t *testing.T) {
	// Before the rig: it puts its own bin directory on PATH and moves HOME and
	// the XDG directories aside, and the fake terraform is built with the go
	// this run was started with (newConvergeRigYAML builds it first for the
	// same reason).
	fakeTerraform(t)
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe"); err != nil {
		t.Fatal(err)
	}
	dir, err := infra.FirebaseWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(infra.WorkdirVarsPath(dir, "firebase"), []byte(`{"people_minter": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)

	out, _, err := executeStdin(t, "", "setup", "--firebase-project", fpID, "--budget-mode", "observe")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := workdirVars(t, "firebase")
	if !strings.Contains(string(after), `"history_account"`) {
		t.Fatalf("the run left the document this test wrote, so nothing here reads the rebuild:\n%s", after)
	}
	if strings.Contains(string(after), "people_minter") {
		t.Errorf("the Firebase root's tfvars still carry people_minter: this release's module declares no such variable, so Terraform warns about it on every plan:\n%s", after)
	}
}

// TestTheRunIndexIndexesWaitForTheDatabase is RI2's own gate at this level:
// the Firebase root is applied with the answer its composite indexes need, and
// it is an answer about the database as it will be when that apply runs.
//
// The root is applied BEFORE this stage ensures the Firestore database (D3027,
// init_firebase.go), so the answer read here is the one from the plan made
// before the apply. Without the gate, the eleven creates in
// deploy/terraform/gcp/modules/firebase/firestore_indexes.tf would be planned
// against a database that is not there yet: the create is refused, the apply
// fails, the run never reaches the step that creates the database, and every
// later `fugaro update` fails the same way. What the answer DOES to the plan is
// the other half of this fact and lives where the plan is real:
// TestFirebaseModulePlansNoIndexWithoutTheDatabase (tag `terraform`,
// internal/infra/firebase_indexes_test.go).
func TestTheRunIndexIndexesWaitForTheDatabase(t *testing.T) {
	// A fresh installation: the run applies the Firebase root and then creates
	// the database itself, so the root is applied with false — no index in a
	// plan that would be refused (the history's arm below is this one's other
	// name and is asserted by the run ending, not by a Terraform error).
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	if out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe"); err != nil {
		t.Fatalf("a fresh setup did not converge: %v\n%s", err, out)
	}
	if v := r.fbVars(t)["firestore_database_exists"]; v != false {
		t.Errorf("a fresh installation's Firebase root is applied with firestore_database_exists = %v, want false: the database does not exist yet, and an index under it is refused (RI2)", v)
	}
	if loc, _ := r.fs.Database(); loc == "" {
		t.Fatalf("the run did not create the Firestore database at all, so what it applied the root with says nothing about a database that is not there")
	}

	// The next run meets the database the first one made, and says so. It is
	// the update door with the flag: this rig's state bucket holds no Firebase
	// state, so the stage's own check cannot read whether the run index's
	// composite indexes are already there, and F34's skip stands (RI2, the
	// firebaseSkip the check asks) — a plain `update` would leave the root
	// unplanned here.
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	if out, err := updateRun(t, r.initRig, "update", "--firebase-project", fpID); err != nil {
		t.Fatalf("the second run did not converge: %v\n%s", err, out)
	}
	if v := r.fbVars(t)["firestore_database_exists"]; v != true {
		t.Errorf("the run after the database was created is applied with firestore_database_exists = %v, want true: this is the update that gains the run index's composite indexes (RI2)", v)
	}
}

// A managed project in a coding agent's session applies the root and still
// creates the database: no step confirms a location any more (D3090), so the
// run that once left it for a person converges the whole of it.
func TestAManagedAgentSessionCreatesTheFirestoreLocation(t *testing.T) {
	r := alwaysRig(t)
	mayCreate(t, r)
	noDatabaseYet(t, r)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	t.Setenv("CLAUDECODE", "1")
	updating(t, r.initRig)

	out, err := updateRun(t, r.initRig, "update")
	noStepLeftBehind(t, err)
	if loc, _ := r.fs.Database(); loc == "" {
		t.Errorf("the Firestore database was not created:\n%s", out)
	}
	if strings.Contains(out, "⚠ CONFIRM (project ") {
		t.Errorf("the run asks for the location's confirmation, which no step does now:\n%s", out)
	}
}

// The gate's third state is the one the read cannot answer in: the plan made
// before the apply fails on a read AFTER the database's own (a mark, a rules
// list, a collection list), which is an error the run tolerates and carries on
// from (init_firebase.go). The answer it would take from that plan is false,
// and false is the last thing the tfvars may say for an installation that
// already has the eleven indexes: the module's for_each would be empty and the
// apply would plan their destruction. The state is what says the installation
// has them (runIndexIndexesManaged).
//
// The second arm is the control, and the pair is why this test proves anything:
// with the same failing read and a state that manages no index, the answer is
// false — which is only true of a read that did not answer at all, since the
// rig's project HAS a Firestore database and a read that answered would say so.
func TestAnUnreadableFirestoreReadKeepsTheIndexesTheStateHas(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed []string
		want    bool
	}{
		{"the state manages one", []string{`module.firebase.google_firestore_index.run["slug_updated_at"]`}, true},
		{"the state manages none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := alwaysRig(t)
			mayCreate(t, r)
			r.fs.SetDatabase("us-east5") // the project has one; the READ is what fails
			r.fbPlan(t, nil, nil, tc.managed)
			r.fs.DisabledReads(1)
			fakeTerminal(t)

			out, err := updateRun(t, r.initRig, "update")
			if err != nil {
				t.Fatalf("the run did not converge on an unreadable Firestore read: %v\n%s", err, out)
			}
			if v := r.fbVars(t)["firestore_database_exists"]; v != tc.want {
				t.Errorf("the Firebase root is applied with firestore_database_exists = %v, want %v (RI2): the plan's own read failed, so the state is what answers", v, tc.want)
			}
			if !strings.Contains(out, "ensured the Firestore database") {
				t.Errorf("the run did not reach the Firestore step's own end, so what the root was applied with is not this run's:\n%s", out)
			}
		})
	}
}

// The local config records the Firebase outputs, and jobs get them only when
// asked; the history job waits for its image.
func TestInitFirebaseWritesConfigAndHistoryJob(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe"); err != nil {
		t.Fatal(err)
	}
	b := r.localConfig(t).Budget
	if b.FirebaseProject != fpID || b.RTDBURL != r.db.URL || b.FirebaseAPIKey != fpAPIKey || b.TokenSigner != fpSigner || b.Mode != "observe" {
		t.Errorf("budget = %+v", b)
	}
	v := r.tfvars(t)
	h, _ := v["history"].(map[string]any)
	if v["enable_budget"] != true || h["account_id"] != "fugaro-history" || h["job"] != "fugarohist" || h["image"] != historyImagePath || h["deploy_job"] != false {
		t.Errorf("without its image: enable_budget %v, history %v", v["enable_budget"], h)
	}
	if strings.HasPrefix(h["job"].(string), "fugaro-") {
		t.Errorf("the history job %v would be counted as a workflow job", h["job"])
	}

	r = newFBRig(t)
	r.historyImage()
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	h, _ = r.tfvars(t)["history"].(map[string]any)
	if h["deploy_job"] != true || h["firebase_project"] != fpID || h["rtdb_url"] != r.db.URL {
		t.Errorf("with its image: history %v", h)
	}
}

// A plain fugaro setup keeps the history account and job while the config
// records the Firebase project (else it would plan their deletion).
func TestInitKeepsBudgetBackend(t *testing.T) {
	r := newFBRig(t)
	r.historyImage()
	fakeTerminal(t)
	r.appendConfig(t, "budget:\n  mode: observe\n  firebase_project: "+fpID+"\n  rtdb_url: "+r.db.URL+"\n")
	if _, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatal(err)
	}
	v := r.tfvars(t)
	h, _ := v["history"].(map[string]any)
	if v["enable_budget"] != true || h["deploy_job"] != true || h["rtdb_url"] != r.db.URL {
		t.Errorf("enable_budget %v, history %v", v["enable_budget"], h)
	}
	// Without a Firebase project, no budget backend in the installation.
	r = newFBRig(t)
	if _, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.tfvars(t)["enable_budget"]; ok || r.tfvars(t)["history"] != nil {
		t.Errorf("tfvars = %v", r.tfvars(t))
	}
}

// A removed admin grant is listed first and refused, with the reason it may
// have happened — and refused again on the next run: a grant to somebody the
// roster does not record is irreplaceable, so no argument admits it (D3430,
// D3431).
func TestGuardListsRemovedAdminGrant(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	addr := `module.firebase.google_project_iam_member.admin["user:old@example.com"]`
	r.setPlan(t, planChange{"address": addr, "type": "google_project_iam_member",
		"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{}, "after": nil}})
	r.script["plan"] = map[string]any{"exit": 2}
	// The installation's plan is empty; only the Firebase root changes.
	r.script["plan@installation"] = map[string]any{"exit": 0}
	r.script["show@installation"] = map[string]any{"stdout": `{"format_version":"1.2","resource_changes":[]}`}
	r.save(t)
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), addr) {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, out)
	}
	// The screen names the grant in Fugaro's words and never in Terraform's:
	// the module address is the log's, where a person reads it (the owner's
	// feedback of 2026-11-09).
	if !strings.Contains(out, "Plan: 1 to delete.\n\n⚠ Review these first:\n  ⚠ the admin grant to user:old@example.com is removed\n") {
		t.Errorf("the removed grant is not listed under Review, in Fugaro's words:\n%s", out)
	}
	if _, log := onlyLog(t, "setup"); !strings.Contains(log, addr) {
		t.Errorf("the log does not carry the refused address:\n%s", log)
	}
	// The rig's installation is a managed project's (newInitRig's marks), and
	// a managed refusal is the owner's own sentence: the hints that explain
	// the removal are the unmanaged text's, and the arm below reads them.
	if !strings.Contains(err.Error(), initManagedDeleteAdvice) {
		t.Errorf("the refusal is not the guard's managed text: %v", err)
	}
	if len(r.applies(t)) != 0 {
		t.Errorf("applied: %v", r.applies(t))
	}

	// And there is no second answer to it: the same rig, the same plan, refused
	// again with nothing applied — the class is the whole of the rule.
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); ExitCode(err) != ExitUserError {
		t.Fatalf("the same plan was not refused again: exit %d, err %v", ExitCode(err), err)
	}
	if got := r.applies(t); len(got) != 0 {
		t.Errorf("applies = %v, want none: no argument admits an irreplaceable removal", got)
	}

	// The hints on why a grant is removed, in the words a project nothing
	// flags is refused with. A run that converges an installation is a managed
	// project's own, so they are read off the preview of one that is not —
	// --plan-only is the run TN1's stop does not take.
	p := newFBRig(t)
	p.unmarkedInstallation(t)
	fakeTerminal(t)
	p.setPlan(t, planChange{"address": addr, "type": "google_project_iam_member",
		"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{}, "after": nil}})
	// Every root reports the change: the installation root is planned first,
	// as the firebase backend's own first step, and a preview that found no
	// changes there would end the run at that root and never plan the one the
	// grant is in.
	p.script["plan"] = map[string]any{"exit": 2}
	p.save(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--plan-only"); ExitCode(err) != ExitUserError ||
		!strings.Contains(err.Error(), "owners and editors") || !strings.Contains(err.Error(), "--budget-admin") {
		t.Fatalf("no hint on why a grant is removed: exit %d, err %v", ExitCode(err), err)
	}
}

func TestInitFirebaseFlagsRefused(t *testing.T) {
	r := newFBRig(t)
	for name, args := range map[string][]string{
		"budget-mode alone":  {"setup", "--budget-mode", "observe"},
		"budget-admin alone": {"setup", "--budget-admin", "user:a@example.com"},
		"bad mode":           {"setup", "--firebase-project", fpID, "--budget-mode", "strict"},
		"bad id":             {"setup", "--firebase-project", "Not A Project"},
		"with forget":        {"update", "--firebase-project", fpID, "--forget"},
		"with config-only":   {"setup", "--firebase-project", fpID, "--config-only"},
		"with repo":          {"setup", "--repo", "--firebase-project", fpID},
	} {
		_, _, err := executeStdin(t, "", args...)
		if ExitCode(err) != ExitUserError {
			t.Errorf("%s: exit %d, err %v", name, ExitCode(err), err)
		}
	}
	// Another Firebase project than the one the config records.
	r.appendConfig(t, "budget: { firebase_project: other-fp }\n")
	_, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "other-fp") {
		t.Errorf("exit %d, err %v", ExitCode(err), err)
	}
	if len(r.ran(t, "plan")) != 0 || len(r.ran(t, "apply")) != 0 {
		t.Errorf("terraform planned or applied: %q", r.calls(t))
	}
}

func TestInitFirebasePrintVarsNoCalls(t *testing.T) {
	r := newFBRig(t)
	out, errOut, err := executeStdin(t, "", "setup", "--firebase-project", fpID, "--print-vars", "--budget-admin", "user:boss@example.com")
	if err != nil {
		t.Fatal(err)
	}
	var both struct {
		Installation map[string]any `json:"installation"`
		Firebase     map[string]any `json:"firebase"`
	}
	if err := json.Unmarshal([]byte(out), &both); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if both.Installation["enable_budget"] != true || both.Firebase["project"] != fpID || !slices.Equal(strs(both.Firebase["budget_admins"]), []string{"user:boss@example.com"}) {
		t.Errorf("vars = %s", out)
	}
	if !strings.Contains(errOut, "ungated") {
		t.Errorf("no ungated note:\n%s", errOut)
	}
	if len(r.calls(t)) != 0 || len(r.crm.Requests()) != 0 || len(r.billing.Requests()) != 0 || len(r.db.Requests()) != 0 {
		t.Errorf("--print-vars made calls: terraform %q", r.calls(t))
	}
}

// setInstallRegion rewrites the rig's config to an installation in region:
// --print-vars reads the region from the config alone, and the mapping's
// answer for it is what the printed document and the note beside it carry.
func setInstallRegion(t *testing.T, r *fbRig, region string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^region: .*$`)
	if !re.Match(b) {
		t.Fatalf("the rig's config names no region:\n%s", b)
	}
	if err := os.WriteFile(r.cfg, re.ReplaceAll(b, []byte("region: "+region)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestPrintVarsSaysAnExistingInstanceKeepsItsOwn (LP2, D3089, D3091):
// --print-vars runs no discovery by design, so it can know neither whether the
// installation already has a Realtime Database instance nor where that one is.
// What it prints is the mapping's answer for the installation's region, and
// the line beside it says what a printed document cannot decide: an instance
// that already exists keeps the location it was created in, whatever the
// document says. A converge is the one that reads the instance and, when the
// two differ, says in the discovery's note where it really is — which is the
// sentence this line stands in for.
func TestPrintVarsSaysAnExistingInstanceKeepsItsOwn(t *testing.T) {
	r := newFBRig(t)
	for _, tc := range []struct {
		region, want string
		because      bool
	}{
		// A location the region is not, so the line carries the reason too.
		{"europe-west2", "europe-west1", true},
		// The region itself is one of the three locations: nothing to explain.
		{"europe-west1", "europe-west1", false},
		// The fixture's own region, which is also the answer every
		// installation got before this work.
		{"us-east5", "us-central1", true},
	} {
		t.Run(tc.region, func(t *testing.T) {
			setInstallRegion(t, r, tc.region)
			out, errOut, err := executeStdin(t, "", "setup", "--firebase-project", fpID, "--print-vars")
			if err != nil {
				t.Fatal(err)
			}
			var both struct {
				Firebase map[string]any `json:"firebase"`
			}
			if err := json.Unmarshal([]byte(out), &both); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := both.Firebase["database_region"]; got != tc.want {
				t.Errorf("the document says the database goes in %v; want %q, the mapping's answer for %s", got, tc.want, tc.region)
			}
			if !strings.Contains(errOut, "note: the budget's Realtime Database instance goes in "+tc.want) {
				t.Errorf("the note does not name %s:\n%s", tc.want, errOut)
			}
			if !strings.Contains(errOut, "an instance that already exists keeps the location it was created in") {
				t.Errorf("the note does not say an existing instance keeps its own location:\n%s", errOut)
			}
			if got := strings.Contains(errOut, "because"); got != tc.because {
				t.Errorf("the note explains itself = %v, want %v:\n%s", got, tc.because, errOut)
			}
			if strings.Contains(out, "note:") {
				t.Errorf("print-vars stdout must stay the tfvars alone:\n%s", out)
			}
			if len(r.calls(t)) != 0 || len(r.db.Requests()) != 0 || len(r.fbdb.Requests()) != 0 {
				t.Errorf("--print-vars made calls: terraform %q", r.calls(t))
			}
		})
	}
}

// update --repo writes the backend's address and web key into the workflow jobs
// whenever the installation has them, whatever its budget mode (D11, plan
// task 1.4 step 1). The mode is the project's policy now, and a run reads that
// policy with these two (the token exchange needs the key, not only the URL);
// a job deployed with the mode off and nothing to read the policy with would
// run on the environment ceiling with the policy unenforced. What the mode
// decides is the value of FUGARO_BUDGET_MODE, which every job names (AB5):
// observe for a config that writes the word off or nothing at all, enforce for
// one that writes enforce. The grace rides along whenever the config sets one.
func TestInitRepoPassesRTDBEnv(t *testing.T) {
	// A name mapped to "" only has to be there; a name mapped to a value is
	// read as the pair the tfvars carry.
	for _, c := range []struct {
		mode string
		want map[string]string
	}{
		{"observe", map[string]string{"FUGARO_RTDB_URL": "", "FUGARO_FIREBASE_API_KEY": "", "FUGARO_BUDGET_GRACE": "2m0s", "FUGARO_BUDGET_MODE": "observe"}},
		{"off", map[string]string{"FUGARO_RTDB_URL": "", "FUGARO_FIREBASE_API_KEY": "", "FUGARO_BUDGET_GRACE": "2m0s", "FUGARO_BUDGET_MODE": "observe"}},
	} {
		mode, want := c.mode, c.want
		isolateProjects(t, t.TempDir())
		path := writeProject(t, "aurora", "proj-1234")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		block := "budget:\n  mode: " + mode + "\n  firebase_project: aurora-fp\n  rtdb_url: https://aurora-fp-default-rtdb.firebaseio.com\n  firebase_api_key: " + fpAPIKey +
			"\n  token_signer: " + fpSigner + "\n  unreachable_grace: 2m\nbase_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n"
		if err := os.WriteFile(path, append(data, block...), 0o600); err != nil {
			t.Fatal(err)
		}
		root := gitCheckout(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: aurora\ngit: { provider: github }\nagent: { auth: api-key }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")
		testutil.Git(t, root, "remote", "add", "origin", "https://github.com/acme/webapp.git")
		t.Chdir(t.TempDir())
		out, _, err := execute(t, "setup", "--repo", "--print-vars", "--project", "aurora", "--github-app-id", "42", root)
		if err != nil {
			t.Fatal(err)
		}
		for key, val := range want {
			pair := `"` + key + `": "` + val + `"`
			if val == "" {
				pair = `"` + key + `":`
			}
			if !strings.Contains(out, pair) {
				t.Errorf("mode %s: the job's env does not carry %s", mode, pair)
			}
		}
		for _, secretish := range []string{fpSigner, "aurora-fp\"", "token_signer"} {
			if strings.Contains(out, secretish) {
				t.Errorf("mode %s: the jobs' env carries %q", mode, secretish)
			}
		}
	}
}

// With no history image the operator is told the exact commands that build
// and push it: nothing else does.
func TestInitFirebasePrintsHistoryImageCommands(t *testing.T) {
	r := newFBRig(t)
	_ = r
	fakeTerminal(t)
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"sh images/build-base.sh history " + historyImagePath, "docker push " + historyImagePath, "gcloud auth configure-docker us-east5-docker.pkg.dev"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestIdentityPlatformInitializedWhenMissing(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	r.idt.UninitializeIdentityPlatform()
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := r.idt.InitializeAuthCalls(); n != 1 {
		t.Errorf("initializeAuth calls = %d, want 1", n)
	}
	if !strings.Contains(out, "ensure Identity Platform is initialized (no sign-in providers)") {
		t.Errorf("the confirmation does not list the step:\n%s", out)
	}
	if r.db.Value("fugaro/mark") == nil {
		t.Error("the database was not written")
	}
}

// The Identity Platform step is part of the database step, behind its one
// confirmation, and the confirmation is a person at the terminal, with
// nothing typed (T7): the confirmation lists the step and it runs. Where
// nobody can confirm it, initializeAuth is never called.
func TestIdentityPlatformStepNotRunWithoutConfirmation(t *testing.T) {
	r := newFBRig(t)
	r.idt.UninitializeIdentityPlatform()
	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "setup", "--firebase-project", fpID)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "ensure Identity Platform is initialized (no sign-in providers)") {
		t.Errorf("the confirmation does not list the step:\n%s", out)
	}
	if n := r.idt.InitializeAuthCalls(); n != 1 {
		t.Errorf("initializeAuth calls = %d at a person's terminal, want 1", n)
	}

	// Nobody can confirm it: the step is left and nothing is written.
	r2 := newFBRig(t)
	r2.idt.UninitializeIdentityPlatform()
	noTerminal(t)
	_, _, err = executeStdin(t, "", "setup", "--firebase-project", fpID)
	if err == nil || !strings.Contains(err.Error(), "needs a real terminal") {
		t.Fatalf("err = %v", err)
	}
	if n := r2.idt.InitializeAuthCalls(); n != 0 {
		t.Errorf("initializeAuth calls = %d before the confirmation", n)
	}
}

func TestIdentityPlatformAlreadyInitializedNoPost(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	if _, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatal(err)
	}
	if n := r.idt.InitializeAuthCalls(); n != 0 {
		t.Errorf("initializeAuth calls = %d on an initialized project", n)
	}
}

func TestIdentityPlatformAlreadyEnabledRaceIsOK(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	r.idt.UninitializeIdentityPlatform()
	r.idt.RaceInitialize()
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := r.idt.InitializeAuthCalls(); n != 1 {
		t.Errorf("initializeAuth calls = %d, want 1", n)
	}
}

// idpPath is an Identity Platform IdP entry's `name` as the Admin API returns
// it: the RESOURCE PATH, projects/<project>/<field>/<id>, and not the bare
// provider id. Every fixture below uses it, because a fixture naming `google.com`
// alone would be a shape the API never sends — infra.PublicSignUp passes this
// field through unchanged — and a matcher written against the bare form would
// pass here and refuse the pin's own provider in the cloud
// (workspaceSignInPath; scripts/live-checks/check361.sh strips the last path
// segment for the same reason). The project is the caller's, because the entry
// names the project it belongs to and a test that reads a project other than
// the installation's has to say which.
func idpPath(fp, field, id string) string { return "projects/" + fp + "/" + field + "/" + id }

// idpEntry is one enabled IdP of that shape, as `SetIdentityPlatformConfig`
// takes it.
func idpEntry(fp, field, id string) map[string]any {
	return map[string]any{"name": idpPath(fp, field, id), "enabled": true}
}

func TestIdentityPlatformRefusesPublicSignUp(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"email":     {"signIn": map[string]any{"email": map[string]any{"enabled": true}}},
		"anonymous": {"signIn": map[string]any{"anonymous": map[string]any{"enabled": true}}},
		"phone":     {"signIn": map[string]any{"phoneNumber": map[string]any{"enabled": true}}},
		"idp":       {"defaultSupportedIdpConfigs": []any{idpEntry(fpID, "defaultSupportedIdpConfigs", "google.com")}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFBRig(t)
			r.idt.SetIdentityPlatformConfig(cfg)
			fakeTerminal(t)
			_, stderr, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
			if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error()+stderr, "public sign-up") {
				t.Fatalf("err = %v, stderr = %s", err, stderr)
			}
			if r.idt.InitializeAuthCalls() != 0 || r.db.Value("fugaro/mark") != nil {
				t.Error("a refused configuration was followed by writes")
			}
		})
	}
}

// TestIdentityPlatformAllowsTheWorkspacesOwnSignIn: the workspace's own project
// is the one Firebase project whose public sign-in paths the owner enables —
// spec.md §3 pins exactly which ones — so the refusal that holds every other
// installation to custom tokens only does not hold it. The predicate is the
// config's own owner half and nothing else, and this test is why it exists:
// `fugaro update` converges the workspace's own project (workspace_create.go,
// W3), so a refusal there would fail the one command the HARD RULE says brings
// an installation to the new version.
//
// A member's project is the other side of the same predicate: it carries a
// pin, not the owner's half, and its Firebase project is a member's own, where
// nothing but a Fugaro token may sign in. A config carrying BOTH halves is that
// side too: the member's half is the narrower claim, and reading it as a
// workspace's own would leave a member's Firebase with the providers on and
// every public sign-up path admitted.
func TestIdentityPlatformAllowsTheWorkspacesOwnSignIn(t *testing.T) {
	for _, c := range []struct {
		name    string
		extra   string
		refused bool
	}{
		{"a workspace's own project", wsOwnerTable + wsOwnerCap, false},
		{"a workspace of its own with a cap and no member", wsOwnerCap, false},
		{"a member's project", wsPin, true},
		{"a member's project that also declares the owner's half", wsPin + wsOwnerCap, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newFBRig(t)
			b, err := os.ReadFile(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(r.cfg, append(b, c.extra...), 0o600); err != nil {
				t.Fatal(err)
			}
			lc, err := localcfg.Load(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			r.idt.SetIdentityPlatformConfig(map[string]any{
				"signIn":                     map[string]any{"email": map[string]any{"enabled": true}},
				"defaultSupportedIdpConfigs": []any{idpEntry(fpID, "defaultSupportedIdpConfigs", "google.com")},
			})
			cmd := NewRootCmd()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetIn(strings.NewReader(""))
			run := newInitRun(cmd, &initOptions{door: setupDoor.name})
			_, err = run.identityPlatform(context.Background(), lc, fpID)
			if c.refused {
				if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "public sign-up") {
					t.Fatalf("a member's project carrying providers = %v, want the refusal", err)
				}
				if !strings.Contains(err.Error(), "google.com") || !strings.Contains(err.Error(), "email") {
					t.Errorf("the refusal does not name the paths it found: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("the workspace's own providers were refused: %v", err)
			}
			// The step's own answer for an accepted configuration: it is read and
			// left alone, and this run writes nothing over it.
			if r.idt.InitializeAuthCalls() != 0 {
				t.Errorf("the workspace's own Identity Platform was initialized: %d call(s)", r.idt.InitializeAuthCalls())
			}
		})
	}
}

// TestIdentityPlatformRefusesASplitInstallationsPublicSignUp: the carve-out is
// the project's and not the config's. A config can declare a workspace's own
// half while the Firebase project read is another project's — a split
// installation, `budget.firebase_project` naming a project that is not
// `gcp_project` — and the pin's providers must not be admitted there: the
// project whose sign-in the pin describes is the workspace's own, and this read
// is of a project that is not it, so its public sign-up is refused exactly as
// any other installation's is, with the project that has it named.
//
// The state is refused twice before this step in a real run (the Firebase step
// refuses a config whose budget.firebase_project is not the project it reads,
// and workspaceSplitFirebase refuses the split a stage later, with the flag that
// names the other project refused before any cloud call). This pins the step's
// own answer anyway: what it accepts is decided where the read is made, and not
// by a check made somewhere else.
func TestIdentityPlatformRefusesASplitInstallationsPublicSignUp(t *testing.T) {
	const other = "aurora-fp"
	r := newFBRigFor(t, other)
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	split := string(b) + wsOwnerTable + wsOwnerCap +
		"budget: { rtdb_url: " + r.db.URL + ", firebase_project: " + other + " }\n"
	if err := os.WriteFile(r.cfg, []byte(split), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if lc.GCPProject == other || lc.Budget == nil || lc.Budget.FirebaseProject != other {
		t.Fatalf("the rig is not a split installation: gcp_project %s, budget %+v", lc.GCPProject, lc.Budget)
	}
	r.idt.SetIdentityPlatformConfig(map[string]any{
		"signIn":                     map[string]any{"email": map[string]any{"enabled": true}},
		"defaultSupportedIdpConfigs": []any{idpEntry(other, "defaultSupportedIdpConfigs", "google.com")},
	})
	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	run := newInitRun(cmd, &initOptions{door: setupDoor.name})
	_, err = run.identityPlatform(context.Background(), lc, other)
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "public sign-up") {
		t.Fatalf("a split installation's providers = %v, want the refusal", err)
	}
	if !strings.Contains(err.Error(), other) || strings.Contains(err.Error(), "workspace's own Firebase project") {
		t.Errorf("the refusal is not the one every other installation's project gets: %v", err)
	}
	if !strings.Contains(err.Error(), "google.com") || !strings.Contains(err.Error(), "email") {
		t.Errorf("the refusal does not name the paths it found: %v", err)
	}
}

// TestIdentityPlatformRefusesAWorkspacesOffPinProvider: the workspace's own
// project is admitted for the paths spec §3's pin carries and for nothing else.
// The exemption is not "a workspace may carry any provider": an anonymous
// sign-in proves no address, a phone number is an address this project accepts
// that nobody decided on, and a provider beside google.com is a second way in —
// and this project is also an installation whose own sign-in reads a token's
// claim and not the provider that signed the user in, so an off-pin provider is
// admitted silently everywhere else. Each off-pin path is refused BY NAME, and
// the pinned ones beside it are not what the refusal is about.
func TestIdentityPlatformRefusesAWorkspacesOffPinProvider(t *testing.T) {
	for name, c := range map[string]struct {
		cfg map[string]any
		off string
	}{
		"anonymous": {
			cfg: map[string]any{"signIn": map[string]any{"anonymous": map[string]any{"enabled": true}}},
			off: "signIn.anonymous.enabled",
		},
		"phone": {
			cfg: map[string]any{"signIn": map[string]any{"phoneNumber": map[string]any{"enabled": true}}},
			off: "signIn.phoneNumber.enabled",
		},
		"a second IdP beside the pinned one": {
			cfg: map[string]any{"defaultSupportedIdpConfigs": []any{
				idpEntry(fpID, "defaultSupportedIdpConfigs", "google.com"),
				idpEntry(fpID, "defaultSupportedIdpConfigs", "microsoft.com"),
			}},
			off: "defaultSupportedIdpConfigs " + idpPath(fpID, "defaultSupportedIdpConfigs", "microsoft.com") + " enabled",
		},
		"an OAuth IdP": {
			cfg: map[string]any{"oauthIdpConfigs": []any{idpEntry(fpID, "oauthIdpConfigs", "github.com")}},
			off: "oauthIdpConfigs " + idpPath(fpID, "oauthIdpConfigs", "github.com") + " enabled",
		},
		"the pinned set with email and an off-pin provider": {
			cfg: map[string]any{
				"signIn": map[string]any{"email": map[string]any{"enabled": true}},
				"defaultSupportedIdpConfigs": []any{
					idpEntry(fpID, "defaultSupportedIdpConfigs", "google.com"),
					idpEntry(fpID, "defaultSupportedIdpConfigs", "apple.com"),
				},
			},
			off: "defaultSupportedIdpConfigs " + idpPath(fpID, "defaultSupportedIdpConfigs", "apple.com") + " enabled",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFBRig(t)
			b, err := os.ReadFile(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(r.cfg, append(b, wsOwnerTable+wsOwnerCap...), 0o600); err != nil {
				t.Fatal(err)
			}
			lc, err := localcfg.Load(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			r.idt.SetIdentityPlatformConfig(c.cfg)
			cmd := NewRootCmd()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetIn(strings.NewReader(""))
			run := newInitRun(cmd, &initOptions{door: setupDoor.name})
			if _, err := run.identityPlatform(context.Background(), lc, fpID); ExitCode(err) != ExitUserError || err == nil {
				t.Fatalf("a workspace's own project carrying %s = %v, want a refusal", c.off, err)
			} else {
				for _, want := range []string{c.off, "docs/workspaces/spec.md §3", "pin"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
			}
			if n := r.idt.InitializeAuthCalls(); n != 0 {
				t.Errorf("a refused workspace configuration was followed by %d initializeAuth call(s)", n)
			}
		})
	}
}

// dropEndpoint removes one endpoint key from the local config.
func (r *fbRig) dropEndpoint(t *testing.T, key string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		if strings.Contains(l, "endpoints:") {
			parts := strings.Split(l, ", ")
			var keep []string
			for _, p := range parts {
				if !strings.Contains(p, key+": ") {
					keep = append(keep, p)
				}
			}
			lines[i] = strings.Join(keep, ", ")
		}
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestFirebaseProjectDefaultsToTheGCPProject: one project id serves Google
// Cloud and Firebase unless the advanced flag says otherwise (spec.md, "One
// project, one id"; reconciliation C2, F4, D7). The default is the *id* the
// run works in, and it is the run's own --gcp-project: the pairing rule reads
// it, the Firebase engine resolves it, and the flag's own presence is still
// what puts the backend in the run at all (init_stages.go's newFirebaseStage),
// so a run that passes nothing applies no budget backend — the default names
// which project a Firebase step would use, it does not ask for one.
func TestFirebaseProjectDefaultsToTheGCPProject(t *testing.T) {
	o := &initOptions{cloud: cloudOptions{gcpProject: initProject}}
	if got := o.firebaseProject(); got != initProject {
		t.Errorf("firebaseProject() with no flag = %q, want the run's GCP project %q", got, initProject)
	}
	o.firebase = fpID
	if got := o.firebaseProject(); got != fpID {
		t.Errorf("firebaseProject() with --firebase-project %s = %q", fpID, got)
	}
	// The one-id case is one run spelled two ways: a creation whose Firebase
	// project is the project it creates is the default path (F4's "the
	// pairing rule becomes the default path rather than a special case"),
	// whether the id is left to the default or named.
	for _, tc := range []struct {
		name, flag string
	}{{"left to the default", ""}, {"named as the created project", newProj}} {
		t.Run(tc.name, func(t *testing.T) {
			o := &initOptions{door: setupDoor.name, createProject: true, cloud: cloudOptions{gcpProject: newProj}, firebase: tc.flag}
			if err := o.check(); err != nil {
				t.Errorf("--create-project --gcp-project %s with the Firebase project %s: %v", newProj, tc.name, err)
			}
			if got := o.firebaseProject(); got != newProj {
				t.Errorf("firebaseProject() = %q, want the created project %q", got, newProj)
			}
		})
	}
}

// bareFirebase is the retired flag as a whole word: `--firebase` and not the
// prefix of `--firebase-project`, which a name check that matched the prefix
// would pass on.
var bareFirebase = regexp.MustCompile(`--` + retiredFirebaseFlag + `([^-a-z0-9]|$)`)

// TestOldFirebaseFlagIsGone: --firebase is renamed, not aliased (D2's
// reasoning applies to a flag too, D7). Both doors take --firebase-project,
// neither one offers or accepts --firebase, and a scripted run that still
// passes it is refused with the new spelling named rather than with pflag's
// bare "unknown flag" -- a flag that moved has to say where it moved to.
func TestOldFirebaseFlagIsGone(t *testing.T) {
	for door, build := range doorCommands {
		cmd := build()
		if f := cmd.Flags().Lookup(retiredFirebaseFlag); f != nil {
			t.Errorf("fugaro %s still declares --%s: it is renamed, not aliased", door, retiredFirebaseFlag)
		}
		if f := cmd.Flags().Lookup("firebase-project"); f == nil {
			t.Errorf("fugaro %s has no --firebase-project", door)
		}
		// The offer, in the two places a door makes one: the flag list it
		// prints, and its Long. A *refusal* may name the retired flag (that is
		// the sentence a scripted run gets, below), which is why this reads the
		// two surfaces that offer things.
		for _, text := range []string{cmd.Flags().FlagUsages(), cmd.Long} {
			if m := bareFirebase.FindAllString(text, -1); len(m) > 0 {
				t.Errorf("fugaro %s's help offers --%s %d time(s); the flag is --firebase-project", door, retiredFirebaseFlag, len(m))
			}
		}
	}
	firstRunEnv(t)
	out, errOut, err := executeStdin(t, "", "setup", "--"+retiredFirebaseFlag, fpID)
	if err == nil {
		t.Fatal("fugaro setup --" + retiredFirebaseFlag + " exited 0")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	got := out + errOut + ErrorText(err)
	if !strings.Contains(got, "--firebase-project") {
		t.Errorf("the refusal does not name the flag that replaced it: %q", got)
	}
	// Only that one spelling is answered, and the comparison is pflag's whole
	// message. A typo that merely begins with it is a different question with
	// a different answer: `--firebase-db` does not exist either, and telling
	// its author that --firebase moved would name a rename that has nothing to
	// do with what they typed.
	for _, spelling := range []string{"--firebase-db", "--firebase-proj", "--firebase-project-x"} {
		t.Run(spelling, func(t *testing.T) {
			firstRunEnv(t)
			out, errOut, err := executeStdin(t, "", "setup", spelling, fpID)
			if err == nil {
				t.Fatalf("fugaro setup %s exited 0", spelling)
			}
			if got := ExitCode(err); got != ExitUserError {
				t.Errorf("exit %d, want %d", got, ExitUserError)
			}
			msg := out + errOut + ErrorText(err)
			if !strings.Contains(msg, "unknown flag: "+spelling) {
				t.Errorf("the error is not pflag's own for %s: %q", spelling, msg)
			}
			if strings.Contains(msg, "is --firebase-project now") {
				t.Errorf("%s was answered with the retired flag's sentence:\n%s", spelling, msg)
			}
		})
	}
	// The retired spelling is an unknown flag, and unknown flags are pflag's:
	// the refusal is raised while the flags are parsed, before there is a run
	// whose --json object could carry it, so neither it nor cobra's own error
	// for a flag that never existed prints one. The two have one shape, which
	// is the point — the exit code (ExitUserError) is the half a script acts
	// on, and the sentence the half a person reads.
	for _, args := range [][]string{
		{"setup", "--json", "--" + retiredFirebaseFlag, fpID},
		{"setup", "--json", "--no-such-flag"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			firstRunEnv(t)
			out, _, err := executeStdin(t, "", args...)
			if err == nil {
				t.Fatal("exit 0")
			}
			if got := ExitCode(err); got != ExitUserError {
				t.Errorf("exit %d, want %d", got, ExitUserError)
			}
			if strings.Contains(out, "{") {
				t.Errorf("%v printed a document on stdout, and a flag-parse refusal has no run to print one from: %q", args, out)
			}
		})
	}
}

// TestTheFirebaseProjectDefaultNamesTheIdAndNotTheStage: D7's default has two
// halves, and this pins them apart, because reading either as the other is a
// wrong run. The *id* the run works in defaults to the run's own --gcp-project
// (one id for both), so the pairing rule, the validation and every message
// have one answer for "which project". The *backend* is no longer the flag's
// presence alone: since AB7 a run that names no project takes the no-flag arm
// of the same stage (adopt the database this machine records, or create one,
// or say in one line why not — R2), which is NOT the flag's path, and
// `--firebase-project=` is pflag's empty value, which reads as no flag at all:
// the two spellings converge the same arm, and neither reaches the Firebase
// root's engine for a credential that may not make the project's IAM changes
// (this rig's, which holds none). What keeps an unset script variable from
// buying a Firestore database in a permanent location is that arm's own
// probes and the confirmation the firebase stage itself takes — the location
// is no confirmation of its own (LP10, D3090), and it is the stage's own that
// is left where nobody is at the terminal — not the flag's absence.
func TestTheFirebaseProjectDefaultNamesTheIdAndNotTheStage(t *testing.T) {
	// The value is the id, whatever it names: the installation's own project
	// spelled out, or a separate one (the advanced case).
	for _, fp := range []string{initProject, fpID} {
		o := &initOptions{cloud: cloudOptions{gcpProject: initProject}, firebase: fp}
		if got := o.firebaseProject(); got != fp {
			t.Errorf("--firebase-project %s: the id is %q", fp, got)
		}
	}
	// The same id, and no backend: the two spellings of "no project named"
	// converge nothing of the Firebase stage's.
	for name, extra := range map[string][]string{
		"no flag at all": {},
		"an empty value": {"--firebase-project="},
	} {
		t.Run(name, func(t *testing.T) {
			r := newInitRig(t)
			fakeTerminal(t)
			out, _, err := executeStdin(t, "", append([]string{"setup"}, extra...)...)
			if err != nil {
				t.Fatalf("%v:\n%s", err, out)
			}
			if l := stepLineOf(reportLines(out), initflow.Firebase); !strings.HasPrefix(l, markUnchanged+" "+initflow.DisplayName(initflow.Firebase)+" no budget database was created") {
				t.Errorf("with %s the Firebase stage is %q, want the no-flag arm's one line: the default names which project a backend would use, it does not ask for one\n%s", name, l, out)
			}
			for _, c := range r.calls(t) {
				if strings.Contains(strings.Join(c, " "), "firebase") {
					t.Errorf("with %s the run called the Firebase engine: %q", name, c)
				}
			}
		})
	}
}

// stageDetail is the detail line the result carries for one stage. It is the
// stage's own account of itself — what a skipped state says about why, and what
// a done one says about what it found — which is the half of a stage result the
// state alone does not carry.
func (c convergeJSON) stageDetail(t *testing.T, name string) string {
	t.Helper()
	for _, s := range c.Stages {
		if s.Name == name {
			return s.Detail
		}
	}
	t.Errorf("the result has no %s stage: %+v", name, c.Stages)
	return ""
}

// updateBudgetRig is updateRig with the shared budget backend an installation
// that ran `fugaro update --firebase-project` has: budget.firebase_project is
// set in the local config (nothing else writes it), and the project's Realtime
// Database is the fake, marked as this installation's. It is the state the rules
// stage acts on, and the fixture every test below starts from.
func updateBudgetRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	return updateBudgetRigFor(t, initProject)
}

// updateBudgetRigFor is updateBudgetRig with the Firebase project the config
// names chosen. The installation's own (updateBudgetRig) is the ordinary case;
// a project that is not it is the legacy installation that adopted a Firebase
// project of its own through `--firebase-project`, whose database carries this
// installation's mark because that door wrote it.
func updateBudgetRigFor(t *testing.T, fp string) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r := updateRig(t)
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	db.Set(budget.PathProject, initProjectName)
	// The mode and the largest lease are the database's own, seeded when the
	// backend was set up: the rules stage is about the rules document and its
	// two markers, and the plan it shows must carry nothing else.
	db.Set(budget.PathMode, budget.ModeEnforce)
	db.Set(budget.PathLimits, map[string]any{"maxReserveMicros": 5_000_000})
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 5, max_run_tokens: 100000, rtdb_url: "+db.URL+", firebase_project: \""+fp+"\" }\n")
	r.save(t)
	return r, db
}

// rulesMarkerOn is the deployed generation marker as the fake holds it, "" when
// the node is absent.
func rulesMarkerOn(t *testing.T, db *gcpfake.RTDB) string {
	t.Helper()
	v := db.Value(projectpolicy.PathRulesMarker())
	if v == nil {
		return ""
	}
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return fmt.Sprint(v)
}

// TestUpdateConvergesV3NodeWithoutRulesMarkerInOneRun: the owner's rule of
// 2026-10-30 — `fugaro update` is the whole upgrade, and it works perfectly — at
// the state this stage exists for: the installation's published policy node is a
// version behind this Fugaro, and the deployed rules carry no policy marker at
// all (a deploy that never ran, or one an older CLI's redeploy rolled back).
// One `fugaro update --yes` has to converge it, the rules generation deployed
// and then the node migrated, because a state that needs a second run of the
// same command — or a 'fugaro update --firebase-project' beside it — is the
// operator step the rule forbids.
//
// Red before the rules stage existed: the policy stage's writer gate
// (requirePolicyRules) refuses to migrate a node under rules that predate the
// policy model, which is exactly this state, and no stage before it deployed the
// rules that gate is about.
func TestUpdateConvergesV3NodeWithoutRulesMarkerInOneRun(t *testing.T) {
	_, db := updateBudgetRig(t)
	db.Set(projectpolicy.PathShared(), v3Node(nil))
	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("one fugaro update --yes did not converge a version-3 node under rules that carry no policy marker: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, db); got != projectpolicy.Version {
		t.Errorf("the published policy is version %d, want %d:\n%s", got, projectpolicy.Version, out)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the rules deployed are not this Fugaro's generation, so the migrated node sits under rules no run reads it with:\n%s", out)
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the rules generation marker is %q, want %q:\n%s", got, want, out)
	}
	if !strings.Contains(out, initflow.Rules) {
		t.Errorf("the account does not name the rules stage:\n%s", out)
	}
}

// TestUpdateRulesStageRunsBeforePolicy: the ORDER, which is the whole point of
// the stage. The policy stage's write holds the publisher's gate on the deployed
// rules marker (requirePolicyRules), so a rules stage after it would deploy the
// rules too late for the migration that same run had already refused — the state
// UC3c-1 exists for. The canonical order and the order initStages registers are
// both checked, because the loop sorts by the first and a reader of the second
// sees who runs when.
func TestUpdateRulesStageRunsBeforePolicy(t *testing.T) {
	pos := func(names []string, name string) int {
		for i, n := range names {
			if n == name {
				return i
			}
		}
		return -1
	}
	canonical := initflow.Names()
	rules, policy := pos(canonical, initflow.Rules), pos(canonical, initflow.Policy)
	switch {
	case rules < 0:
		t.Fatalf("%s is not a canonical stage: %v", initflow.Rules, canonical)
	case policy < 0:
		t.Fatalf("%s is not a canonical stage: %v", initflow.Policy, canonical)
	case rules > policy:
		t.Errorf("the canonical order runs %s at %d and %s at %d: the rules generation is what the policy node is read under, so it is deployed first", initflow.Rules, rules, initflow.Policy, policy)
	}
	if !slices.Contains(initflow.Needs(initflow.Policy), initflow.Rules) {
		t.Errorf("the policy stage does not need %s: %v", initflow.Rules, initflow.Needs(initflow.Policy))
	}
	registered := namesOf(initStages(prodEngine(initOptions{door: updateDoor.name})))
	if r, p := pos(registered, initflow.Rules), pos(registered, initflow.Policy); r < 0 || p < 0 || r > p {
		t.Errorf("update registers the rules stage at %d and the policy stage at %d in %v: the rules stage is registered before the policy stage", r, p, registered)
	}
}

// TestUpdateDeploysStaleRulesWithoutFirebaseProjectFlag: the state the stage
// exists for, one generation short of this binary's (a marker below
// RulesVersion but above the policy generation, so the deployed document is not
// what this release carries while the policy nodes are already readable). One
// plain `fugaro update` deploys this binary's generation and records it, with
// no --firebase-project: that flag is the door that ADOPTS a Firebase project,
// and an installation that has one does not need to adopt it again.
func TestUpdateDeploysStaleRulesWithoutFirebaseProjectFlag(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update did not deploy stale rules: %v\n%s%s", err, out, errOut)
	}
	account := reportLines(out)
	if l := stepLineOf(account, initflow.Firebase); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Firebase)) {
		t.Errorf("the firebase stage is %q: no --firebase-project was given, so the rules stage is what deploys the rules", l)
	}
	if l := stepLineOf(account, initflow.Rules); !strings.HasPrefix(l, markDone+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want a tick:\n%s", l, out)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the deployed rules are not this Fugaro's generation:\n%s", out)
	}
	if db.RulePuts() == 0 {
		t.Error("the run reports the rules deployed and wrote no document")
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the rules generation marker is %q, want %q:\n%s", got, want, out)
	}
}

// TestUpdateDeploysWhenRulesMarkerAbsent: no marker node at all, which is the
// state of an installation whose rules were deployed before the marker existed
// (and of one whose redeploy an older CLI rolled back). Neither the marker nor
// the document says the rules are this Fugaro's, so the stage deploys — and this
// is the arm that would fail if "absent" were read as "nothing to do", the
// reading requirePolicyRules cannot make for itself (any marker >= 1 passes its
// gate) and which the doctor's own check leaves to the policy-published line.
func TestUpdateDeploysWhenRulesMarkerAbsent(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	db.SetRules([]byte(`{"rules":{}}`))
	if got := rulesMarkerOn(t, db); got != "" {
		t.Fatalf("the fixture has a marker: %q", got)
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update did not deploy rules under an absent marker: %v\n%s%s", err, out, errOut)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the deployed rules are not this Fugaro's generation:\n%s", out)
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the rules generation marker is %q, want %q:\n%s", got, want, out)
	}
}

// TestUpdateNeverDowngradesNewerRules: a marker above this binary's generation
// means a newer Fugaro deployed these rules, and this release's template must
// never be written over them — not the document and not the number. The stage
// reports the state, in the doctor's own sentence, and the run goes on: an owner
// whose installation is ahead of their CLI has other work in the same update
// (the images, the pin, the plugin), and refusing all of it would leave them no
// way through but an upgrade they may not be able to take yet.
func TestUpdateNeverDowngradesNewerRules(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	newer := projectpolicy.RulesVersion + 1
	theirs := []byte(`{"rules":{".read":"auth != null"}}`)
	db.Set(projectpolicy.PathRulesMarker(), newer)
	db.SetRules(theirs)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a newer deployed generation stopped the whole update: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want skipped: nothing may be deployed over a newer generation:\n%s", l, out)
	}
	if db.RulePuts() != 0 {
		t.Error("the run deployed this binary's rules over a newer generation")
	}
	if !bytes.Equal(db.Rules(), theirs) {
		t.Errorf("the deployed document changed:\n%s", db.Rules())
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(newer); got != want {
		t.Errorf("the rules generation marker is %q, want %q: the marker must not be rewritten down", got, want)
	}
	if text := out + errOut + newestLog(t, "update"); !strings.Contains(text, "a newer Fugaro deployed them") {
		t.Errorf("the run does not report why it deployed nothing: %s", text)
	}
}

// TestUpdateLeavesCurrentRulesAlone: the marker at this generation with the
// deployed document equal to the one this Fugaro generates is the state every
// installation converges to, and a second `fugaro update` must do nothing at all
// to it — no plan, no confirmation, no write. A stage that redeployed here would
// make every update a security-rules write, which is exactly what the doctor's
// line exists to keep quiet about.
func TestUpdateLeavesCurrentRulesAlone(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	db.SetRules(gen)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	// The rules the run found are already its own generation, so the stage
	// ends unchanged rather than ticked (D3474) and deploys nothing.
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markUnchanged+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want the unchanged mark:\n%s", l, out)
	}
	if db.RulePuts() != 0 {
		t.Error("the run rewrote rules that are already this generation")
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the rules generation marker is %q, want %q", got, want)
	}
	if text := out + errOut; strings.Contains(text, "deploys the security rules listed") {
		t.Errorf("the run asked to deploy rules that are already current:\n%s", text)
	}
	if detail := out + errOut + newestLog(t, "update"); !strings.Contains(detail, "this Fugaro's own") {
		t.Errorf("the account of the settled state does not say the rules are this Fugaro's own:\n%s", detail)
	}
}

// TestUpdateWithoutSharedBudgetDoesNotTouchFirebase: an installation with no
// shared budget backend (budget.firebase_project is written by `fugaro update
// --firebase-project` and by nothing else) has no deployed generation to read,
// and the stage does nothing: no rule deploy, no marker, and no refusal — a
// project that never adopted a Firebase backend converges as it always did.
func TestUpdateWithoutSharedBudgetDoesNotTouchFirebase(t *testing.T) {
	r := updateRig(t)
	fakeTerminal(t)
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	db.Set(budget.PathProject, initProjectName)
	db.Set(budget.PathMode, budget.ModeEnforce)
	db.Set(budget.PathLimits, map[string]any{"maxReserveMicros": 5_000_000})
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 5, rtdb_url: "+db.URL+" }\n")
	r.save(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want skipped:\n%s", l, out)
	}
	if detail := out + errOut + newestLog(t, "update"); !strings.Contains(detail, "budget.firebase_project") {
		t.Errorf("the skip does not say what is missing:\n%s", detail)
	}
	if db.RulePuts() != 0 || rulesMarkerOn(t, db) != "" {
		t.Errorf("the run wrote to a database no shared budget names: %d rule deploy(s), marker %q", db.RulePuts(), rulesMarkerOn(t, db))
	}
}

// TestUpdateRulesUnconfirmedRefusesPolicyWrite: a managed project's gate
// answers the rules deploy for a session nobody is at (#4170), so the deploy
// goes ahead and writes the marker the migration's own gate (requirePolicyRules)
// reads; the published node's rewrite is not a document the gate judges, so the
// run stops there for want of a terminal and the node stays as it was. A person
// at a terminal confirms that step by being there (T7, docs/no-prompt-policy).
//
// The first run converges the installation, so the second one's first step with
// something to do is the rules deploy: on a fixture that has never run, the
// installation stage's own confirmation comes first, and the answer to it would
// be the one this test is about. The machine's plugin is recorded at this
// release for the same reason: the plugin stage installs it wherever the command
// is typed, checkout or not (D955, U8), so a machine with no plugin recorded has
// its own install as the second run's first thing to do, and the confirmation
// this test is about is the rules step's.
func TestUpdateRulesUnconfirmedRefusesPolicyWrite(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()) // the machine's record is this test's, not the developer's
	_, db := updateBudgetRig(t)
	fakeTerminal(t) // the converging run is a person's; the second run below takes the terminal away
	if out, _, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the converging run: %v\n%s", err, out)
	}
	checkoutFile(t, filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"fugaro@fugaro":[{"scope":"user","version":"0.2.0"}]}}`)
	puts := db.RulePuts()
	if puts == 0 {
		t.Fatal("the converging run deployed no rules: the second run would be declining a deploy that is not there")
	}
	// The state the two stages are ordered for, one run later: rules one
	// generation behind, and a published node one version behind.
	db.Set(projectpolicy.PathShared(), v3Node(nil))
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	stale := []byte(`{"rules":{".read":false}}`)
	db.SetRules(stale)

	noTerminal(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a rules deploy nobody could confirm exited 0:\n%s%s", out, errOut)
	}
	if text := out + errOut + ErrorText(err); !strings.Contains(text, "needs a real terminal") {
		t.Errorf("the refusal is not the step's own unconfirmed confirmation: %s", text)
	}
	// A managed project's gate answers the ordinary steps for a session nobody is
	// at (#4170), so the rules deploy goes ahead and the run stops at the next
	// step the gate does not judge: the published node's rewrite.
	if !strings.Contains(out, "to resume at "+initflow.DisplayName(initflow.Policy)+".") {
		t.Errorf("the run did not stop at the policy stage's own confirmation:\n%s", out)
	}
	if db.RulePuts() != puts+1 {
		t.Errorf("the rules were deployed %d time(s) in all, want the %d of the converging run and the one the gate covered", db.RulePuts(), puts+1)
	}
	if bytes.Equal(db.Rules(), stale) {
		t.Error("the gate-covered rules deploy left the stale document in place")
	}
	if got, stale := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.PolicyRulesVersion); got == stale {
		t.Errorf("the rules generation marker is still the stale %q: the deploy the gate covered recorded nothing", got)
	}
	if got := nodeVersionOn(t, db); got != 3 {
		t.Errorf("the published policy moved to version %d with nobody to confirm its rewrite", got)
	}
}

// TestUpdateRulesStageReportsADatabaseThatIsNotOurs: the deploy goes through the
// database step's own gate (infra.DB.Check), so the stage writes nothing into a
// database that holds data and is not this installation's — and it reports that
// rather than stopping the run. The two halves are the point: the write must not
// happen, and `fugaro update`'s other stages (the images, the pin, the plugin)
// have nothing to do with the budget database, so a state only the budget
// backend is in must not leave the owner unable to update anything (the owner's
// rule of 2026-10-30). The sentence is the database step's own.
func TestUpdateRulesStageReportsADatabaseThatIsNotOurs(t *testing.T) {
	r := updateRig(t)
	fakeTerminal(t)
	db := gcpfake.NewRTDB(t)
	// Someone else's data, and no mark of ours: marked databases only.
	db.Set("their/data", true)
	r.appendConfig(t, "budget: { mode: observe, per_run_usd: 5, rtdb_url: "+db.URL+", firebase_project: \""+initProject+"\" }\n")
	r.save(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a database that is not ours stopped the whole update: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want skipped:\n%s", l, out)
	}
	if detail := out + errOut + newestLog(t, "update"); !strings.Contains(detail, "no Fugaro mark") {
		t.Errorf("the skip does not say why nothing was deployed:\n%s", detail)
	}
	if db.RulePuts() != 0 || db.Value(projectpolicy.PathRulesMarker()) != nil {
		t.Errorf("the run wrote into a database that is not ours: %d rule deploy(s)", db.RulePuts())
	}
	if db.Value(budget.PathMark) != nil {
		t.Error("the run marked someone else's database as this installation's")
	}
}

// rulesStageRig is the rules stage alone, on a rig's engine and local config.
// Two of the states below cannot be reached through a whole `fugaro update`
// hermetically — a database URL the stage must refuse before it opens it is not
// one a test can point at a fake — and the stage's own refusals are where the
// loop never sees them (its AgentError arm is inside the stage).
func rulesStageRig(t *testing.T, r *initRig) (*rulesStage, *initEngine) {
	t.Helper()
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	return newRulesStage(e), e
}

// TestUpdateRulesStageRefusesForeignDatabase: budget.rtdb_url and
// budget.firebase_project are one fact — the Firebase project's own database —
// and infra.DB.Check does not make that check: a database that is EMPTY passes
// it whatever project the URL names, so a config whose two halves disagree had
// `fugaro update --yes` write Fugaro's mark and this binary's rules into a
// database that is not the project's (the security review's finding). The
// predicate is checkDatabaseHost, the one the history sweeper already refuses a
// mismatched pair with, and the stage checks it before it opens anything: a URL
// that is not the project's is a URL this stage has no business contacting.
//
// The URL is deliberately not loopback — checkDatabaseHost exempts loopback
// hosts, which is what lets every other test in this file point at a fake — so
// the refusal is reached without a client ever being built.
func TestUpdateRulesStageRefusesForeignDatabase(t *testing.T) {
	r := updateRig(t)
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 5, firebase_project: \"other-project\", rtdb_url: \"https://aurora-default-rtdb.us-east5.firebasedatabase.app\" }\n")
	s, e := rulesStageRig(t, r)

	st, err := s.Check(context.Background())
	if err != nil {
		t.Fatalf("the stage read a database the config does not own: %v", err)
	}
	if st.State != initflow.Skipped {
		t.Errorf("the rules stage is %q, want skipped:\n%s", st.State, st.Detail)
	}
	for _, want := range []string{"budget.rtdb_url", "budget.firebase_project", "other-project", "aurora-default-rtdb", "not the database"} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("the skip does not name the mismatch: %q lacks %q", st.Detail, want)
		}
	}
	if _, err := s.Apply(context.Background(), initflow.Env{Yes: true}); err != nil {
		t.Fatalf("the refused stage did not stay quiet: %v", err)
	}
	if out := e.r.w.(*syncBuf).String(); strings.Contains(out, "deploys the security rules listed") {
		t.Errorf("the refused stage offered to deploy into another project's database:\n%s", out)
	}
}

// separateFirebaseRig is an installation whose budget.firebase_project names a
// Firebase project other than its own GCP project, with the database the config
// points at EMPTY: the state a consistent typo leaves behind (the URL's host
// label and the recorded project agree, so the URL matches the project that is
// named and nothing about the pair looks wrong), and the state a config written
// before `--firebase-project` recorded the pair cannot be told from.
func separateFirebaseRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r := updateRig(t)
	db := gcpfake.NewRTDB(t)
	r.appendConfig(t, "budget: { mode: observe, per_run_usd: 5, rtdb_url: "+db.URL+", firebase_project: \"other-project\" }\n")
	r.save(t)
	return r, db
}

// TestUpdateRulesSkipsUnadoptedSeparateFirebaseProject: a Firebase project that
// is not the installation's own is adopted through `fugaro update
// --firebase-project`, and the only thing that says an installation did adopt
// one is the mark that door wrote into its database — the config's
// budget.firebase_project alone is a name someone typed. infra.DB.Check is not
// that proof: an EMPTY database passes it whatever project its URL belongs to,
// so a config naming another project (a typo that agrees with itself, on a
// database nobody ever adopted) had this stage write Fugaro's mark and this
// binary's rules into a database that is not the installation's — the security
// review's finding F3.
//
// The skip is a skip and not a refusal: the installation's other stages (the
// images, the pin, the plugin) have nothing to do with the budget database, so
// the owner still gets their update, and the sentence names the way out.
//
// The way out is the config's pair dropped and the installation's OWN project
// adopted, not the project the config names: --firebase-project takes only the
// installation's own GCP project (checkFirebaseProject), so the command a
// reader is sent to has to be one this binary runs — a skip that named
// `--firebase-project other-project` would send them to a refusal.
func TestUpdateRulesSkipsUnadoptedSeparateFirebaseProject(t *testing.T) {
	_, db := separateFirebaseRig(t)
	fakeTerminal(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a Firebase project the installation never adopted stopped the whole update: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want skipped:\n%s", l, out)
	}
	detail := out + errOut + newestLog(t, "update")
	for _, want := range []string{"other-project", initProject, "fugaro update --firebase-project " + initProject, "budget.firebase_project"} {
		if !strings.Contains(detail, want) {
			t.Errorf("the skip does not name %q: %q", want, detail)
		}
	}
	if strings.Contains(detail, "fugaro update --firebase-project other-project") {
		t.Errorf("the skip sends the reader to --firebase-project other-project, which checkFirebaseProject refuses: %q", detail)
	}
	if db.RulePuts() != 0 || db.Value(projectpolicy.PathRulesMarker()) != nil {
		t.Errorf("the run deployed rules into a database in a Firebase project the installation never adopted: %d rule deploy(s)", db.RulePuts())
	}
	if db.Value(budget.PathMark) != nil {
		t.Error("the run marked a database in a Firebase project the installation never adopted as its own")
	}
	if db.Value(budget.PathProject) != nil || db.Value(budget.PathMode) != nil {
		t.Errorf("the run seeded a database in a Firebase project the installation never adopted: %v %v", db.Value(budget.PathProject), db.Value(budget.PathMode))
	}
}

// TestUpdateRulesNeverAdoptedSeparateProjectDoesNotMark: the other half of the
// same state — the database exists and is Fugaro's, but of ANOTHER installation
// (its mark names a different Fugaro project in a different GCP project). The
// stage must not deploy this installation's rules over another's, and it must
// report which database it found rather than the fact that a project is named.
func TestUpdateRulesNeverAdoptedSeparateProjectDoesNotMark(t *testing.T) {
	_, db := separateFirebaseRig(t)
	fakeTerminal(t)
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "workspace-a", "gcp_project": "proj-9999", "version": 1})

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("another installation's database stopped the whole update: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want skipped:\n%s", l, out)
	}
	detail := out + errOut + newestLog(t, "update")
	for _, want := range []string{"workspace-a", "proj-9999"} {
		if !strings.Contains(detail, want) {
			t.Errorf("the skip does not name the installation whose database this is (%q): %q", want, detail)
		}
	}
	if db.RulePuts() != 0 || db.Value(projectpolicy.PathRulesMarker()) != nil {
		t.Errorf("the run deployed rules into another installation's database: %d rule deploy(s)", db.RulePuts())
	}
	if got := rulesMarkerOn(t, db); got != "" {
		t.Errorf("the marker of another installation's database moved to %q", got)
	}
}

// TestUpdateRulesVerifyIsQuietOnADatabaseItDidNotDeployInto: Verify reads the
// deployed document and the marker back, and a database this stage skipped over
// (unadopted) has nothing to read back — Apply wrote nothing there, which is
// what the skip said. Without that arm Verify would report "the security rules
// generation N is not deployed" over a run that did exactly what the skip told
// it to, and `fugaro update` would fail on the very state the skip exists to
// make survivable.
//
// The second half is the control that makes the first mean something: the same
// stage on a database this installation DID adopt (its mark is this
// installation's) must still fail, so the arm is the state's and not blanket
// silence.
func TestUpdateRulesVerifyIsQuietOnADatabaseItDidNotDeployInto(t *testing.T) {
	r, _ := separateFirebaseRig(t)
	s, _ := rulesStageRig(t, r)
	if err := s.Verify(context.Background()); err != nil {
		t.Errorf("Verify blamed the run for the database it skipped: %v", err)
	}

	r2, _ := updateBudgetRigFor(t, "other-project")
	s2, _ := rulesStageRig(t, r2)
	err := s2.Verify(context.Background())
	if err == nil {
		t.Fatal("Verify passed a database this installation adopted and whose rules generation is not deployed")
	}
	if !strings.Contains(err.Error(), "not deployed") {
		t.Errorf("the control's error is not the read-back's: %v", err)
	}
}

// TestUpdatePolicyMigrationSkipsUnadoptedSeparateFirebaseProject: the policy
// migration is the SECOND stage `fugaro update` writes into the budget database
// with, and the rules stage being skipped over a database the installation
// never adopted does not stop it. The whole of the policy stage's work — the
// read of the published node, the ETag the write is conditional on, and the
// write itself — lands in that same database, so the probe is the reviewer's:
// a config naming another project, the database of ANOTHER installation
// (workspace-a in proj-9999), the deployed rules marker current (so the
// migration's own rules gate would pass), and a version-3 node with an
// allow-list. Plain `fugaro update --yes` used to migrate THAT installation's
// node to version 4 in place, merging this config's members into it.
//
// The stage holds the same gate the rules stage does (budgetDBUnadopted: the
// config's separate project, then infra.DB.Check's mark), and the outcome is
// the same shape: a skip, not a refusal, so the installation's other stages
// still converge, and the sentence names the way out.
func TestUpdatePolicyMigrationSkipsUnadoptedSeparateFirebaseProject(t *testing.T) {
	_, db := updateBudgetRigFor(t, "other-project")
	fakeTerminal(t)
	// Another installation's database: its mark names a Fugaro project and a
	// GCP project that are not this installation's.
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "workspace-a", "gcp_project": "proj-9999", "version": 1})
	// The rules marker is current, so the migration's own gate (requirePolicyRules)
	// is satisfied and the ownership gate is the only thing that can stop it.
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.Set(projectpolicy.PathShared(), v3Node(nil))

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("another installation's database stopped the whole update: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Policy); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Policy)) {
		t.Errorf("the policy stage is %q, want skipped:\n%s", l, out)
	}
	detail := out + errOut + newestLog(t, "update")
	for _, want := range []string{"workspace-a", "proj-9999"} {
		if !strings.Contains(detail, want) {
			t.Errorf("the skip does not name the installation whose database this is (%q): %q", want, detail)
		}
	}
	if got := nodeVersionOn(t, db); got != 3 {
		t.Errorf("the run migrated another installation's policy node to version %d", got)
	}
	if node, ok := db.Value(projectpolicy.PathShared()).(map[string]any); !ok {
		t.Errorf("the node at %s is gone: %v", projectpolicy.PathShared(), db.Value(projectpolicy.PathShared()))
	} else if repos, _ := node["allow_repos"].([]any); len(repos) != 2 {
		t.Errorf("the migration rewrote another installation's node: %v", node)
	}
	if got := db.Value(budget.PathMark); got == nil || got.(map[string]any)["project"] != "workspace-a" {
		t.Errorf("the run replaced another installation's mark: %v", got)
	}
}

// TestUpdatePolicyMigrationNamesTheWayOutBeforeItReadsTheNode: the same gate on
// the state a self-agreeing typo leaves (separateFirebaseRig: the config names
// other-project and the database the URL points at is EMPTY, so nothing about
// the pair looks wrong). The database has no node to migrate, so the two
// answers this stage could give are the absent node's ("no policy is published
// at ...") and the ownership gate's — and the gate's is the one this asserts:
// the sentence has to name the project the config records and the command that
// works, which is the installation's OWN project and not the one the config
// names (--firebase-project takes only that, checkFirebaseProject), because a
// skip that named `--firebase-project other-project` would send the reader to a
// refusal.
func TestUpdatePolicyMigrationNamesTheWayOutBeforeItReadsTheNode(t *testing.T) {
	_, db := separateFirebaseRig(t)
	fakeTerminal(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a config naming another project stopped the whole update: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Policy); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Policy)) {
		t.Errorf("the policy stage is %q, want skipped:\n%s", l, out)
	}
	detail := out + errOut + newestLog(t, "update")
	// The command the skip names is `selfCommand() + " update"`, which in a
	// test binary is the test binary's own path (selfCommand is how the binary
	// was run, os.Args[0]); what the assertion is about is the flag and the
	// value, which is the part a reader acts on.
	for _, want := range []string{"other-project", "budget.firebase_project", "update --firebase-project " + initProject} {
		if !strings.Contains(detail, want) {
			t.Errorf("the skip does not name %q: %q", want, detail)
		}
	}
	if strings.Contains(detail, "fugaro update --firebase-project other-project") {
		t.Errorf("the skip sends the reader to --firebase-project other-project, which checkFirebaseProject refuses: %q", detail)
	}
	if strings.Contains(detail, "no policy is published") {
		t.Errorf("the stage answered about the node it should not have read: %q", detail)
	}
	if db.Value(budget.PathMark) != nil || db.Value(projectpolicy.PathShared()) != nil {
		t.Errorf("the run wrote into a database in a Firebase project the installation never adopted: mark %v node %v", db.Value(budget.PathMark), db.Value(projectpolicy.PathShared()))
	}
}

// unadoptedShape is one config whose budget.rtdb_url the ownership predicate
// must refuse, and the two together are the reviewer's probe: a config that
// records a database URL and NO Firebase project at all, and one that records
// the installation's own GCP project while the URL names a database beside it
// (other-default-rtdb, which is not <project>-default-rtdb, so the pair is not
// one Firebase project's own). Both were run as plain `fugaro update --yes`
// against a database carrying ANOTHER installation's mark, a rules marker at
// the generation the policy write is gated on, and a version-3 node: the rules
// stage skipped both (its pair check, rulesUnavailable, sees them) and the
// policy migration behind it migrated that node to version 4, because its gate
// asked only for a config naming a *separate* Firebase project.
type unadoptedShape struct {
	name string
	// fp is what the config records as budget.firebase_project ("" is the
	// shape a config written before the pair existed has).
	fp string
	// foreign is the shape whose URL names a database that is not the Firebase
	// project's own: checkDatabaseHost refuses it, so nothing here may contact
	// it, and the fake is reached by carrying the requests instead (carryToFake).
	foreign bool
	// wants are the words the skip has to carry: the fact that makes the
	// database not this installation's, and the command that does work.
	wants []string
}

var unadoptedShapes = []unadoptedShape{
	{name: "no firebase_project recorded", fp: "",
		wants: []string{"budget.firebase_project", "update --firebase-project " + initProject}},
	{name: "a database that is not the project's own", fp: initProject, foreign: true,
		wants: []string{"budget.rtdb_url", "other-default-rtdb", "budget.firebase_project", "update --firebase-project " + initProject}},
}

// carryToFake sends every database request to the fake whatever address the
// config names. The shape under test has to name a database the Firebase
// project does not serve — that is what makes it foreign — and such a URL is one
// no run may contact, so the address is rewritten here rather than the config
// being pointed at the fake: the run must refuse the database on the pair alone,
// without the fake ever answering, and this only keeps the fake reachable for
// the assertions about what was written.
type carryToFake struct {
	base *url.URL
	rt   http.RoundTripper
}

func (c carryToFake) RoundTrip(req *http.Request) (*http.Response, error) {
	q := *req.URL
	q.Scheme, q.Host = c.base.Scheme, c.base.Host
	out := req.Clone(req.Context())
	out.URL = &q
	out.Host = c.base.Host
	return c.rt.RoundTrip(out)
}

// unadoptedRig is one of those shapes end to end: an installation that
// converges, a checkout of the project (the door resolveCloudRepo reads it
// through), and a budget database seeded as ANOTHER
// installation's — the mark of workspace-a in proj-9999, the rules marker at the
// generation the policy write is gated on, and the version-3 node with the
// allow-list the migration would rewrite. Every fact a run needs to reach that
// write is there, so what stops it can only be the ownership predicate.
func unadoptedRig(t *testing.T, s unadoptedShape) (*initRig, *gcpfake.RTDB, string) {
	t.Helper()
	r := updateRig(t)
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "workspace-a", "gcp_project": "proj-9999", "version": 1})
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.Set(projectpolicy.PathShared(), v3Node(nil))
	rtdbURL := db.URL
	if s.foreign {
		rtdbURL = "https://other-default-rtdb.us-east5.firebasedatabase.app"
		base, err := url.Parse(db.URL)
		if err != nil {
			t.Fatal(err)
		}
		budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
		t.Cleanup(func() { budgetTransport = nil })
	}
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 5, rtdb_url: \""+rtdbURL+"\", firebase_project: \""+s.fp+"\" }\n")
	r.save(t)
	root := gitCheckout(t, filepath.Join(r.dir, "app"), checkoutYAML("bitbucket", "api-key", initProjectName, ""))
	testutil.Git(t, root, "remote", "add", "origin", "https://bitbucket.org/acme/sandbox.git")
	return r, db, root
}

// unadoptedAssertions is what both doors assert about a database the predicate
// refused: the node it would have rewritten is exactly as it was (version 3
// included), and neither the mark nor the rules marker moved.
func unadoptedAssertions(t *testing.T, db *gcpfake.RTDB) {
	t.Helper()
	if got := nodeVersionOn(t, db); got != 3 {
		t.Errorf("the published node was migrated to version %d: the database is not this installation's", got)
	}
	if node, ok := db.Value(projectpolicy.PathShared()).(map[string]any); !ok {
		t.Errorf("the node at %s is gone: %v", projectpolicy.PathShared(), db.Value(projectpolicy.PathShared()))
	} else if repos, _ := node["allow_repos"].([]any); len(repos) != 2 {
		t.Errorf("another installation's node was rewritten: %v", node)
	}
	if got := db.Value(budget.PathMark); got == nil || got.(map[string]any)["project"] != "workspace-a" {
		t.Errorf("another installation's mark moved: %v", got)
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.PolicyRulesVersion); got != want {
		t.Errorf("the rules marker is %q, want the %s the fixture seeded", got, want)
	}
}

// TestUpdatePolicyStageSkipsTheDatabaseTheRulesStageSkipped: the drift the
// review found, at both of its shapes. The rules stage answers the config's own
// facts before it opens anything (rulesUnavailable), while the policy migration
// asked only whether the config named a Firebase project OTHER than the
// installation's own — so a database the rules stage had just refused was
// migrated in place by the stage behind it, and a plain `fugaro update` rewrote
// another installation's node. One predicate answers both stages now, and the
// probe is the same one: every fact the write needs, and the write not made.
func TestUpdatePolicyStageSkipsTheDatabaseTheRulesStageSkipped(t *testing.T) {
	for _, s := range unadoptedShapes {
		t.Run(s.name, func(t *testing.T) {
			_, db, _ := unadoptedRig(t, s)
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("a database the pair does not prove is ours stopped the whole update: %v\n%s%s", err, out, errOut)
			}
			account := reportLines(out)
			if l := stepLineOf(account, initflow.Rules); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Rules)) {
				t.Errorf("the rules stage is %q, want skipped:\n%s", l, out)
			}
			if l := stepLineOf(account, initflow.Policy); !strings.HasPrefix(l, markSkipped+" "+initflow.DisplayName(initflow.Policy)) {
				t.Errorf("the policy stage is %q, want skipped: the rules stage skipped this database, and the migration behind it wrote there anyway\n%s", l, out)
			}
			detail := out + errOut + newestLog(t, "update")
			for _, want := range s.wants {
				if !strings.Contains(detail, want) {
					t.Errorf("the skip does not name %q: %q", want, detail)
				}
			}
			unadoptedAssertions(t, db)
		})
	}
}

// TestUpdateRulesConvergesAdoptedLegacyInstallation: the state the skip's
// sentence sends the owner to, one command later. An installation whose
// Firebase project differs from its GCP project was adopted through `fugaro
// update --firebase-project`, which wrote this installation's mark into that
// database; from then on plain `fugaro update` deploys the rules generation
// there like anywhere else, in one run, with no second command — the owner's
// rule of 2026-10-30 (the adoption is not a step that repeats).
func TestUpdateRulesConvergesAdoptedLegacyInstallation(t *testing.T) {
	_, db := updateBudgetRigFor(t, "other-project")
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("plain fugaro update did not converge an installation that adopted its Firebase project: %v\n%s%s", err, out, errOut)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the rules deployed are not this Fugaro's generation:\n%s", out)
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the rules generation marker is %q, want %q:\n%s", got, want, out)
	}
	if !strings.Contains(out, initflow.Rules) {
		t.Errorf("the account does not name the rules stage:\n%s", out)
	}
}

// TestUpdateRulesStageRefusedInAgentSession: a coding agent's session may not
// deploy security rules. What it pins is that the stage's apply refuses the
// marker, not which layer of it does the refusing: there are two — askOrdinary's
// own AgentError arm (init_review.go) and ask's, which every path on from
// askOrdinary reaches — and this level cannot tell them apart, because
// runCovers (the reason askOrdinary checks the marker first) answers false
// under one itself, so askOrdinary without its arm arrives at ask with nothing
// observable in between. Removing either arm alone leaves this test green: it
// guards the pair (`fugaro update` from an agent's session taking the rules
// over the ones every run of the project serves).
func TestUpdateRulesStageRefusedInAgentSession(t *testing.T) {
	r, db := updateBudgetRig(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))
	s, _ := rulesStageRig(t, r)
	t.Setenv("CLAUDECODE", "1")

	_, err := s.Apply(context.Background(), initflow.Env{Yes: true})
	var ae *initflow.AgentError
	if !errors.As(err, &ae) {
		t.Fatalf("a coding agent's session was allowed to deploy the rules: %v", err)
	}
	if !strings.Contains(err.Error(), "coding agent") {
		t.Errorf("the refusal does not say why: %v", err)
	}
	if db.RulePuts() != 0 {
		t.Error("the rules were deployed from a coding agent's session")
	}
	if got := rulesMarkerOn(t, db); got != strconv.Itoa(projectpolicy.PolicyRulesVersion) {
		t.Errorf("the marker moved to %q in a coding agent's session", got)
	}
}

// TestUpdateRulesRedeploysADocumentUnderACurrentMarker: the marker records this
// generation and the *document* at .settings/rules is not the one this binary
// generates — a console hand-edit of the rules file, which is the state doctor's
// policy-rules-skew warning is written for. The deploy goes back over it, and the
// marker write is denied for the length of the run: infra.DB.Plan records the
// generation only when the marker is not already this one, so a plan that
// rewrote it here would be a write per update of every installation, and this
// run would fail on the write instead of ending with the document repaired (the
// mutation this arm is for: drop the `!markerFound || markerGen !=
// projectpolicy.RulesVersion` guard and this test fails, no other one does).
func TestUpdateRulesRedeploysADocumentUnderACurrentMarker(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))
	db.Deny(projectpolicy.PathRulesMarker())

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the deploy of a hand-edited document rewrote the marker it is already at: %v\n%s%s", err, out, errOut)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the deployed document is not this Fugaro's generation:\n%s", out)
	}
	if db.RulePuts() == 0 {
		t.Error("the run reports a hand-edited document and deployed nothing")
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the marker is %q, want %q", got, want)
	}
}

// TestPreviousRulesGenerationConvergesOnUpdate: the installation this change
// finds in the field, and the one `fugaro update` has to take to this release
// with no second command (the HARD RULE). It is what the release before this
// one leaves behind: this binary's own rules document *without* T8's build lease
// family (previousRulesDocument), under the same generation marker — because
// naming the family and refusing it opens nothing to a client, which is the
// state projectpolicy's RulesVersion documents as one that does not bump
// ("a generation that only adds a deny, or a node no client may reach, would
// not need the bump either"). What converges here is the document, then:
// rulesSkewOf reads it whenever the marker records this generation, doctor's
// policy-rules-skew warning is the line the operator sees, and the rules stage
// of one plain `fugaro update` is the deploy — no --firebase-project, and no
// marker to migrate.
//
// The plan (docs/no-prompt-policy/implementation-plan.md's T8) asks the rules
// change to "carry a generation bump and an update migration"; the generation
// marker's own rule is why it does not, and this test is the convergence that
// stands in the migration's place. What the plan would have caught is a rules
// change an installation cannot reach with one command, and that is what the
// assertions below are: the state is diagnosed before the run, one run reaches
// this binary's document, and the diagnosis is gone afterwards.
func TestPreviousRulesGenerationConvergesOnUpdate(t *testing.T) {
	r, db := updateBudgetRig(t)
	fakeTerminal(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.SetRules(previousRulesDocument(t))
	currentRelease(t)
	registerInstallation(t, r)

	before := doctorChecks(t, r.dir)
	if c, ok := doctorCheckByID(before.Checks, "policy-rules-skew"); !ok || c.OK {
		t.Fatalf("the fixture is not the previous release's: policy-rules-skew is %+v", c)
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update did not reach the build lease family, so this installation needs a second command: %v\n%s%s", err, out, errOut)
	}
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markDone+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q, want a tick:\n%s", l, out)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the deployed document is not this release's:\n%s", out)
	}
	if !strings.Contains(string(db.Rules()), `"`+rules.PathBuildLeases+`"`) {
		t.Errorf("the deployed document carries no /%s family:\n%s", rules.PathBuildLeases, out)
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the marker is %q, want %q: the deploy moves the document and not the generation", got, want)
	}

	after := doctorChecks(t, r.dir)
	if c, ok := doctorCheckByID(after.Checks, "policy-rules-skew"); ok && !c.OK {
		t.Errorf("after one fugaro update, doctor still says the rules are not this release's: %s (fix: %s)", c.Problem, c.Fix)
	}
}

// registerInstallation makes the rig's installation one doctor can select: the
// rig keeps the project config where the commands read it (FUGARO_CONFIG, which
// is also how `fugaro update` below finds it), and doctor lists the projects
// directory instead, so the one file is copied there and the environment left
// to the selection by name.
func registerInstallation(t *testing.T, r *initRig) {
	t.Helper()
	cfg, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, initProjectName+".yaml"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
}

// previousRulesDocument is the document the release before this one deployed:
// this binary's own, with the build lease family removed. It is derived rather
// than pinned because the difference IS the change T8 makes to the rules, so a
// fixture that drifted from it would be testing a previous release nobody ran.
func previousRulesDocument(t *testing.T) []byte {
	t.Helper()
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(gen, &doc); err != nil {
		t.Fatal(err)
	}
	node, ok := doc["rules"].(map[string]any)
	if !ok {
		t.Fatalf("the generated rules carry no \"rules\" object")
	}
	if _, ok := node[rules.PathBuildLeases]; !ok {
		t.Fatalf("the generated rules carry no /%s family, so this fixture is not the release before T8", rules.PathBuildLeases)
	}
	delete(node, rules.PathBuildLeases)
	prev, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return prev
}

// TestUpdateRulesVerifySaysTheGenerationIsNotDeployed: Verify's sentence may not
// claim a deploy. The loop verifies a stage whatever its Apply returned, and
// Apply writes nothing when the state moves under it between its read and its
// plan (its own `st != initflow.Todo` and the empty plan), so a run that wrote
// nothing would be told it deployed rules the read-back cannot find — the run the
// operator then goes looking for the failure of.
func TestUpdateRulesVerifySaysTheGenerationIsNotDeployed(t *testing.T) {
	r, db := updateBudgetRig(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))
	s, _ := rulesStageRig(t, r)

	err := s.Verify(context.Background())
	if err == nil {
		t.Fatal("Verify passed over a document that is not this generation's, under a marker that claims it is")
	}
	got := ErrorText(err)
	if strings.Contains(got, "was deployed") {
		t.Errorf("the read-back failure claims a deploy the run may not have made: %v", err)
	}
	if !strings.Contains(got, "is not deployed") || !strings.Contains(got, strconv.Itoa(projectpolicy.RulesVersion)) {
		t.Errorf("the read-back failure does not name the generation it did not find: %v", err)
	}
}

// TestUpdateRulesRecoversFromAFailureAfterTheDeploy: Apply stops at the first
// failure, so a marker write refused after the document landed leaves this
// generation's rules under the old marker — the state a run that died between
// the two writes leaves behind, and the one the marker exists to make
// recoverable. The next `fugaro update` must repair it: the document is current
// but the marker is not this generation's, so the stage deploys again (an
// unchanged document, a written marker) rather than reading the pair as
// deployed.
func TestUpdateRulesRecoversFromAFailureAfterTheDeploy(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))
	db.Deny(projectpolicy.PathRulesMarker())

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the run reported success with the marker write refused:\n%s%s", out, errOut)
	}
	if !strings.Contains(ErrorText(err), projectpolicy.PathRulesMarker()) {
		t.Errorf("the halt does not name the write that failed: %v", err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Fatal("the document did not land before the failure: this is not the state the test names")
	}
	if got := rulesMarkerOn(t, db); got != strconv.Itoa(projectpolicy.PolicyRulesVersion) {
		t.Fatalf("the marker is %q: the fixture is not the state the test names", got)
	}

	db.Deny("")
	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the second update did not repair the marker: %v\n%s%s", err, out, errOut)
	}
	if got, want := rulesMarkerOn(t, db), strconv.Itoa(projectpolicy.RulesVersion); got != want {
		t.Errorf("the repaired marker is %q, want %q:\n%s", got, want, out)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Error("the repair left a document that is not this Fugaro's generation")
	}
}

// TestUpdateTwiceLeavesTheRulesAndMarkerAlone: after the run that deployed this
// generation, the next `fugaro update` must find the pair current and write
// nothing at all — no rule deploy, no marker, no confirmation. A stage that
// redeployed its own generation every run would make every update a security
// write of a database it has no business touching.
func TestUpdateTwiceLeavesTheRulesAndMarkerAlone(t *testing.T) {
	_, db := updateBudgetRig(t)
	fakeTerminal(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	puts, marker := db.RulePuts(), rulesMarkerOn(t, db)
	if puts == 0 || marker != strconv.Itoa(projectpolicy.RulesVersion) {
		t.Fatalf("the first run deployed nothing: %d rule deploy(s), marker %q", puts, marker)
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	// The second run deploys nothing, so its rules stage ends unchanged rather
	// than ticked (D3474) — and it still says so in a line of its own.
	if l := stepLineOf(reportLines(out), initflow.Rules); !strings.HasPrefix(l, markUnchanged+" "+initflow.DisplayName(initflow.Rules)) {
		t.Errorf("the rules stage is %q on the second update, want the unchanged mark:\n%s", l, out)
	}
	if db.RulePuts() != puts {
		t.Errorf("the second update deployed the rules again: %d deploy(s), was %d", db.RulePuts(), puts)
	}
	if got := rulesMarkerOn(t, db); got != marker {
		t.Errorf("the marker moved from %q to %q", marker, got)
	}
	if text := out + errOut; strings.Contains(text, "deploys the security rules listed") {
		t.Errorf("the second update offered to deploy the rules it just deployed:\n%s", text)
	}
}

// TestRulesStageDetailCarriesTheMobileLockOut: the state between generation 1
// and this one is the deploy that adds the device binding, and a phone account
// with no device node reads and writes nothing under the rules it lands. That is
// a lock-out the operator has to know about BEFORE confirming, so the stage
// carries doctor's own sentence for the state — not a shorter line of its own —
// and the review screen prints it beside the plan the run's one confirmation
// covers (mutation: replace the detail with the one-line sentence the stage used
// to carry, and the run deploys it silently).
func TestRulesStageDetailCarriesTheMobileLockOut(t *testing.T) {
	r, db := updateBudgetRig(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	db.SetRules([]byte(`{"rules":{".read":false}}`))
	s, e := rulesStageRig(t, r)

	st, err := s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the rules stage is %q, want todo:\n%s", st.State, st.Detail)
	}
	for _, want := range []string{"device node", "reads and writes nothing at all", projectpolicy.PathRulesMarker()} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("the plan detail lacks %q: %q", want, st.Detail)
		}
	}

	e.previewed = []initflow.StageResult{{Name: initflow.Rules, State: st.State, Detail: st.Detail}}
	var b syncBuf
	e.r.w = &b
	e.reviewScreen(context.Background(), "test")
	screen := b.String()
	if !strings.Contains(screen, "  rules:") {
		t.Errorf("the review screen has no line for the rules deploy:\n%s", screen)
	}
	if !strings.Contains(screen, "device node") || !strings.Contains(screen, "reads and writes nothing at all") {
		t.Errorf("the review screen does not show what the deploy locks out:\n%s", screen)
	}
}

// TestRulesStageNotCoveredNoteWithoutTheFlag: firebaseVerified answers
// (false, "") for the one case it cannot word — no --firebase-project at all —
// and firebaseReason pasted that into "the Firebase project is ", so the run
// that deploys into the project's own database without the flag told the
// operator a sentence that stopped after "is". The note is what says the step
// is not covered by the run confirmation, so half a sentence is the one thing
// it cannot be.
func TestRulesStageNotCoveredNoteWithoutTheFlag(t *testing.T) {
	r := &initRun{cmd: NewRootCmd(), o: &initOptions{}, w: &syncBuf{}, projectName: initProjectName, gcpProject: initProject,
		review: &runReview{state: reviewTaken, firebase: func(context.Context) (bool, string) { return false, "" }}}
	got := r.firebaseReason()
	// The note is embedded before the loop's "; it is shown and then applied", so
	// it has to end on a word of its own: the old text ended on "is".
	if strings.HasSuffix(got, " is") || strings.HasSuffix(got, " ") || strings.HasSuffix(got, ", ") {
		t.Fatalf("the note stops mid-sentence: %q", got)
	}
	for _, want := range []string{"--firebase-project", "this installation's"} {
		if !strings.Contains(got, want) {
			t.Errorf("the note does not say what is missing and what it is missing from: %q", got)
		}
	}
	// The verified case is still covered: the note is only for a project this
	// run cannot point at.
	r.review.firebase = func(context.Context) (bool, string) { return true, "verified as Fugaro's" }
	if got := r.firebaseReason(); got != "" {
		t.Errorf("a verified Firebase project is not covered by the run: %q", got)
	}
}

// The installation's own `fugaro update`/`setup` binds the workspace's read of
// this project's database to the account the LOCAL config's pin names (W7,
// docs/workspaces/spec.md §5), and to nothing else: the member writes down
// which account may read its ledger, and the Firebase root's tfvars carry it
// so the module's binding is the member's own statement rather than an
// inference about another project's installation. A config that pins no
// workspace passes no account, and the module then creates neither the role
// nor the binding — the state of every installation that belongs to none.
func TestSetupBindsTheWorkspaceReadToThePinnedAccount(t *testing.T) {
	r := newFBRig(t)
	fakeTerminal(t)
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	// wsPin is the member's own half as update_workspace_test.go writes it
	// (W1): the membership key and the pin beside it, this machine's config
	// naming the workspace and the account it trusts to read its ledger.
	if err := os.WriteFile(r.cfg, append(b, "\n"+wsPin...), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := r.fbVars(t)["workspace_service_account"], "marker-workspace@project-ws.iam.gserviceaccount.com"; got != want {
		t.Errorf("the Firebase root's workspace_service_account = %v, want the pin's %q: the account the member wrote down is the one the module binds", got, want)
	}
	// And the pin survives the apply: the installation's own config is not
	// rewritten to drop what names the workspace.
	if got := r.localConfig(t).WorkspacePin.ServiceAccount; got != "marker-workspace@project-ws.iam.gserviceaccount.com" {
		t.Errorf("after setup the pin's account = %q, want it kept", got)
	}

	// A member of no workspace passes "" — and the module's count then creates
	// nothing, so the key is present and empty rather than absent.
	plain := newFBRig(t)
	if out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := plain.fbVars(t)["workspace_service_account"]; got != "" {
		t.Errorf("an installation in no workspace passes %v for workspace_service_account, want \"\"", got)
	}
}

// And the printed variables carry it too: --print-vars is what a person reads
// to see what their installation holds, so a member whose config names a
// workspace must see the account the Firebase root binds. The pin is in the
// local config, so printing it costs no cloud call — the same carry the
// credentials service's own entry gets, for the same reason.
func TestTheFirebasePrintVarsCarryTheWorkspacePin(t *testing.T) {
	r := newFBRig(t)
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, append(b, "\n"+wsPin...), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := executeStdin(t, "", "update", "--firebase-project", fpID, "--print-vars")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var both struct {
		Firebase map[string]any `json:"firebase"`
	}
	if err := json.Unmarshal([]byte(out), &both); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := both.Firebase["workspace_service_account"], "marker-workspace@project-ws.iam.gserviceaccount.com"; got != want {
		t.Errorf("--print-vars printed workspace_service_account = %v, want the pin's %q: a document that dropped it disagrees with the apply", got, want)
	}
	if len(r.calls(t)) != 0 {
		t.Errorf("--print-vars made calls: terraform %q", r.calls(t))
	}
}

// TestFreshSetupPlansNoRowForAMissingAccount is LM13's U9 read at the two ends
// it has (launcher-does-not-mint plan task LM13; D3121, F7). The Firebase
// root's issuer_minter row is the one grant of the tree whose member is a
// literal of ANOTHER root's apply — the credentials account the installation
// root creates — and IAM refuses a member it cannot find, so a plan that named
// the account on an installation that has none would fail its apply with the
// installation root already behind it.
//
// Arm one is the fresh setup, and it is the whole of U9: the credentials
// service is deployed LATER in a run whose config carries no Firebase backend
// (the credentials stage is what writes the block, and this stage is what
// gives the run its database), so the installation root's first apply creates
// no such account and publishes none — and the Firebase tfvars this stage
// writes must name no issuer at all. An installation that names an account it
// has not created is a first `fugaro setup` that ends with a failed apply.
//
// Arm two is the same stage on a run whose installation root DID publish the
// account (a converged installation, whose block and account the apply that
// turned the service on created): the tfvars must name exactly that account —
// read back from the outputs and never composed here, since a name this
// package could spell is an account nothing has created.
//
// Mutation (run, restore): compose the account from the installation's project
// (infra.CredentialsAccountID + "@" + lc.GCPProject) and arm one's assertion
// fails with a tfvars that names an account no apply has created; drop the
// hand-off and arm two's fails with the row unplanned on every installation
// that has the service.
func TestFreshSetupPlansNoRowForAMissingAccount(t *testing.T) {
	fakeTerminal(t)

	// Arm one: a fresh setup. The rig's installation outputs carry no
	// credentials service, which is the state the first apply leaves.
	fresh := newFBRig(t)
	out, errOut, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe")
	if err != nil {
		t.Fatalf("a fresh setup failed: %v\n%s", err, out+errOut)
	}
	if v, ok := fresh.fbVars(t)["issuer_account"]; ok {
		t.Errorf("a fresh setup's Firebase tfvars carry issuer_account = %v, want no key at all: that apply's installation root creates no credentials service, so the member the row would name is an account nothing has created and the Firebase apply fails on it (U9)", v)
	}

	// Arm two: a run whose installation root publishes the account the service
	// runs as (the module's own output member, outputs.tf). The account is
	// spelled here because the fixture has to name something, and because the
	// shared credentialsServiceOutput models the installation that predates the
	// member (infra.CredentialsService.Account's own comment: empty there, and
	// inert, since nothing grants anything to an account the outputs do not
	// name) — this test is about the end where the member is there.
	const account = "fugaro-credentials@proj-1234.iam.gserviceaccount.com"
	deployed := newFBRig(t)
	svc := credentialsServiceOutput()
	svc["account"] = account
	deployed.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service":     svc,
		"history_service_account": historyAccount,
		"history_job":             nil,
	})}
	deployed.save(t)
	out, errOut, err = executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-mode", "observe")
	if err != nil {
		t.Fatalf("setup of an installation that has the service failed: %v\n%s", err, out+errOut)
	}
	want := any(account)
	if got := deployed.fbVars(t)["issuer_account"]; got != want {
		t.Errorf("issuer_account = %v, want %v: the account comes from the installation root's own output, and a run that passed anything else — a name composed here, or none at all — plans the issuer's row on a member no apply created (LM13, D3121)", got, want)
	}
}
