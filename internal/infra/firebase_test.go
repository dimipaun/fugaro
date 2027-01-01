package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"

	"github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// checkGolden compares got with testdata/name, or rewrites it with -update.
func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Errorf("%s differs (rerun with -update to rewrite):\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// TestEUTfvarsGolden is the same pair of fixtures for an installation whose
// region is europe-west1 (plan location-preference LP14, D3086): the two
// documents a NEW EU installation hands Terraform, generated from the same two
// configs as the US pair with the region — and the registry and base images
// that follow from it — in europe-west1 and nothing else changed. They are what
// scripts/gen-golden-plans.sh plans for
// internal/infra/tf/testdata/golden/installation-eu.plan.json and
// firebase-eu.plan.json, so the claim "a new EU installation plans every
// located resource in the EU" is read off a real plan of the document the CLI
// really composes.
func TestEUTfvarsGolden(t *testing.T) {
	inst, err := Installation(parseLC(t, euRegion(m4LocalConfig+m5Additions)), InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	inst.Launchers = []string{"user:launcher@example.com"}
	inst.Operators = []string{"user:operator@example.com", "user:launcher@example.com"}
	fs, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp",
		Admins:         []string{"user:owner@example.com", "group:editors@example.com", "user:owner@example.com"},
		BudgetAdmins:   []string{"user:extra@example.com"},
		HistoryAccount: "fugaro-history@proj-1234.iam.gserviceaccount.com"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := FirebaseVars(fs)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "firebase-eu.tfvars.json", data)

	spec, err := Installation(parseLC(t, euRegion(m4LocalConfig+projectJobRepoLC+m5Additions+projectProfilesLCBlock)), InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := History(parseLC(t, euRegion(m4LocalConfig+m5Additions)))
	if err != nil {
		t.Fatal(err)
	}
	h.DeployJob, h.FirebaseProject, h.RTDBURL = true, "aurora-fp", "https://aurora-fp-default-rtdb.firebaseio.com"
	spec.EnableBudget, spec.History = true, &h
	vars, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "installation-eu.tfvars.json", vars)
}

// euRegion is the same local config in the European Union: every us-east5 in it
// is europe-west1, which is the installation's region, its registry host and
// its base images together — the things a config names that follow from the
// region (D3080). Nothing else differs, so the EU fixture is the US one with
// its region moved, and no second decision is hidden in it.
func euRegion(yaml string) string { return strings.ReplaceAll(yaml, "us-east5", "europe-west1") }

// The tfvars fugaro update --firebase-project writes, byte for byte: a change
// here is a change to what Terraform is given.
func TestFirebaseTfvarsGolden(t *testing.T) {
	inst := installationSpec(t)
	inst.Launchers = []string{"user:launcher@example.com"}
	inst.Operators = []string{"user:operator@example.com", "user:launcher@example.com"}
	// FirestoreDatabaseExists is true in every fixture here: each stands for an
	// installation that has completed a setup, so the database the run index's
	// composite indexes are created under is there (RI2), and the golden plans
	// these fixtures are made from carry those indexes.
	fs, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp",
		Admins:                  []string{"user:owner@example.com", "group:editors@example.com", "user:owner@example.com"},
		BudgetAdmins:            []string{"user:extra@example.com"},
		HistoryAccount:          "fugaro-history@proj-1234.iam.gserviceaccount.com",
		FirestoreDatabaseExists: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err := FirebaseVars(fs)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "firebase.tfvars.json", data)

	// The installation's, with the history account only, and with the job.
	// It carries the local config's profiles, so the fixture and the golden
	// plan its script makes hold project jobs (plan task 3.2 step 5): one
	// job and one job service account per (profile, provider, account), and
	// no repository ever reaches this root.
	//
	// The third is the account axis's (plan task 2): one profile serving a
	// named Claude account beside the default one, so the fixture and its
	// golden plan hold an account job whose token is a secret mount. It is a
	// fixture of its own, and not a case of the second, so that the two plans
	// every existing installation is deploying stay byte for byte what they
	// were: this change adds jobs and replaces none (D9).
	for _, c := range []struct {
		name   string
		deploy bool
		spec   func(*testing.T) InstallationSpec
	}{
		{"installation-budget.tfvars.json", false, projectJobSpec},
		{"installation-budget-job.tfvars.json", true, projectJobSpec},
		{"installation-accounts.tfvars.json", true, projectAccountJobSpec},
	} {
		spec := c.spec(t)
		h, err := History(parseLC(t, m4LocalConfig+m5Additions))
		if err != nil {
			t.Fatal(err)
		}
		if c.deploy {
			h.DeployJob, h.FirebaseProject, h.RTDBURL = true, "aurora-fp", "https://aurora-fp-default-rtdb.firebaseio.com"
		}
		spec.EnableBudget, spec.History = true, &h
		data, err := InstallationVars(spec)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, c.name, data)
	}
}

// The coordinator ON (coordinator plan P5): the owner's opt-in, and the two
// fixtures the golden plans of that state are made from — the installation
// root with the coordinator's account, job and schedule, and the Firebase root
// with the account's one database grant. They are fixtures of their own, and
// not cases of the ones above, because the opt-in is off by default: every
// installation that has not asked plans exactly the fixtures above, byte for
// byte what it planned before the job existed.
func TestCoordinatorTfvarsGolden(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectProfilesLCBlock)
	spec, err := Installation(lc, InstallOptions{BudgetBackend: true, Coordinator: true})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Coordinator == nil {
		t.Fatal("the opt-in planned no coordinator")
	}
	spec.History.DeployJob, spec.History.FirebaseProject, spec.History.RTDBURL = true, "aurora-fp", "https://aurora-fp-default-rtdb.firebaseio.com"
	spec.Coordinator.DeployJob, spec.Coordinator.FirebaseProject, spec.Coordinator.RTDBURL = true, "aurora-fp", "https://aurora-fp-default-rtdb.firebaseio.com"
	data, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "installation-coordinator.tfvars.json", data)

	inst := installationSpec(t)
	inst.Launchers = []string{"user:launcher@example.com"}
	inst.Operators = []string{"user:operator@example.com", "user:launcher@example.com"}
	cs, err := Coordinator(lc)
	if err != nil {
		t.Fatal(err)
	}
	inst.Coordinator = &cs
	fs, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp",
		Admins:                  []string{"user:owner@example.com", "group:editors@example.com", "user:owner@example.com"},
		BudgetAdmins:            []string{"user:extra@example.com"},
		HistoryAccount:          "fugaro-history@proj-1234.iam.gserviceaccount.com",
		CoordinatorAccount:      "fugaro-coordinator@proj-1234.iam.gserviceaccount.com",
		FirestoreDatabaseExists: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err = FirebaseVars(fs)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "firebase-coordinator.tfvars.json", data)
}

// The viewer list ON (roles.md §4, RS4): the installation every owner already
// deploys, with a read-only roster beside its launchers and operators, and the
// two fixtures the golden plans of that state are made from. Like the
// coordinator's, they are fixtures of their own and not cases of the two above,
// because the list is empty on every installation that names no viewer: those
// plan exactly the fixtures above, byte for byte what they planned before the
// viewer's role existed.
//
// The list is what the Terraform gates the viewer's role and grants on
// (modules/installation/iam.tf), so these two documents are the only ones that
// plan them, and TestGoldenViewerPlans reads them back.
func TestViewerTfvarsGolden(t *testing.T) {
	spec := projectJobSpec(t)
	h, err := History(parseLC(t, m4LocalConfig+m5Additions))
	if err != nil {
		t.Fatal(err)
	}
	h.DeployJob, h.FirebaseProject, h.RTDBURL = true, "aurora-fp", "https://aurora-fp-default-rtdb.firebaseio.com"
	spec.EnableBudget, spec.History = true, &h
	spec.Viewers = []string{"user:viewer@example.com", "group:auditors@example.com"}
	data, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "installation-viewers.tfvars.json", data)

	inst := installationSpec(t)
	inst.Launchers = []string{"user:launcher@example.com"}
	inst.Operators = []string{"user:operator@example.com", "user:launcher@example.com"}
	inst.Viewers = []string{"user:viewer@example.com", "group:auditors@example.com"}
	fs, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp",
		Admins:                  []string{"user:owner@example.com", "group:editors@example.com", "user:owner@example.com"},
		BudgetAdmins:            []string{"user:extra@example.com"},
		HistoryAccount:          "fugaro-history@proj-1234.iam.gserviceaccount.com",
		FirestoreDatabaseExists: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err = FirebaseVars(fs)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "firebase-viewers.tfvars.json", data)
}

// TestViewerListRefusesDomain is roles.md §8 R1's check on the viewer list,
// which is the check the Firebase root's members already get: a `domain:`
// member is not a principal anyone can read as a person, so the list that
// grants a read of every run refuses it before Terraform sees it — with the
// module's own variable refusing it too, so no spelling of the value reaches a
// plan.
func TestViewerListRefusesDomain(t *testing.T) {
	inst := installationSpec(t)
	inst.Viewers = []string{"domain:example.com"}
	if _, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp"}); err == nil {
		t.Fatal("the Firebase root accepted a domain: viewer")
	} else if !strings.Contains(err.Error(), "viewers") || !strings.Contains(err.Error(), "domain:example.com") {
		t.Errorf("the refusal does not name the viewer list and the member: %v", err)
	}
}

// TestTheCoordinatorIsOffByDefault is the security review's first finding
// (MAJOR-1): a budget installation that has not opted in gets no coordinator
// account, so no grant, no job and no schedule — and the Firebase root is
// handed no account to grant the database's admin to, even when the caller
// passes one. Only InstallOptions.Coordinator turns it on.
//
// Fails when Installation sets the coordinator for every budget backend, or
// Firebase derives the account without one.
func TestTheCoordinatorIsOffByDefault(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectProfilesLCBlock)
	spec, err := Installation(lc, InstallOptions{BudgetBackend: true})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Coordinator != nil {
		t.Fatalf("a budget installation that did not opt in plans the coordinator: %+v", spec.Coordinator)
	}
	data, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "coordinator") {
		t.Errorf("the installation's tfvars name the coordinator without the opt-in:\n%s", data)
	}
	for _, in := range []FirebaseInputs{
		{FP: "aurora-fp"},
		{FP: "aurora-fp", CoordinatorAccount: "fugaro-coordinator@proj-1234.iam.gserviceaccount.com"},
	} {
		fs, err := Firebase(spec, in)
		if err != nil {
			t.Fatal(err)
		}
		if fs.CoordinatorAccount != "" {
			t.Errorf("the Firebase root grants the database's admin to %q without the opt-in", fs.CoordinatorAccount)
		}
	}
	on, err := Installation(lc, InstallOptions{BudgetBackend: true, Coordinator: true})
	if err != nil {
		t.Fatal(err)
	}
	if on.Coordinator == nil {
		t.Fatal("the opt-in planned no coordinator")
	}
	if fs, err := Firebase(on, FirebaseInputs{FP: "aurora-fp"}); err != nil || fs.CoordinatorAccount != "fugaro-coordinator@proj-1234.iam.gserviceaccount.com" {
		t.Errorf("with the opt-in the Firebase root's account = %q (err %v), want the coordinator's", fs.CoordinatorAccount, err)
	}
	// And the opt-in needs the budget backend: it is the account the
	// Firebase root grants, and an installation without one has no root.
	if off, err := Installation(lc, InstallOptions{Coordinator: true}); err != nil || off.Coordinator != nil {
		t.Errorf("an installation without a budget backend planned the coordinator: %+v (err %v)", off.Coordinator, err)
	}
}

// The coordinator's App ID is asked for where the sweep reads GitHub and
// nowhere else (F24): an installation whose repositories are all Bitbucket
// resolves a spec with no App ID and no error — the sweep mints its read
// tokens at the credentials service instead (BB5) — and the repositories it
// names are the config's own, provider and all. It is the state every
// installation migrated from GitHub to Bitbucket passes through, and it must
// be a spec to plan rather than a config to fix; internal/cli's coordinatorJob
// is the caller that decides which credential a run is looking at.
//
// Fails when Coordinator resolves the App ID through projectJobGitHubAppID,
// whose refusal of "none" is a shared project job's and not a sweep's.
func TestCoordinatorNeedsNoAppWithoutAGitHubRepository(t *testing.T) {
	lc := parseLC(t, m4LocalConfig+m5Additions)
	cs, err := Coordinator(lc)
	if err != nil {
		t.Fatalf("a bitbucket-only installation resolves no coordinator: %v", err)
	}
	if cs.GitHubAppID != "" {
		t.Errorf("GitHubAppID = %q, want none: this config records no App", cs.GitHubAppID)
	}
	if want := (CoordinatorRepo{Provider: gitprov.KindBitbucket, Repo: "acme/sandbox"}); !slices.Equal(cs.Repos, []CoordinatorRepo{want}) {
		t.Errorf("the sweep reconciles %+v, want the config's one bitbucket repository %+v", cs.Repos, want)
	}
	if cs.AccountID != CoordinatorAccountID || cs.Job != CoordinatorJob {
		t.Errorf("coordinator = %+v, want the account and the job named", cs)
	}
}

// The coordinator holds no App key (G20c), so its tfvars name no container for
// one: a field left behind would read as a grant the module no longer makes.
func TestCoordinatorSpecNamesNoAppKey(t *testing.T) {
	b, err := json.Marshal(CoordinatorSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "app_key") {
		t.Errorf("CoordinatorSpec marshals %s, want no App key field", b)
	}
}

// An installation without the budget backend writes the tfvars it always did:
// no enable_budget, no history.
func TestInstallationVarsWithoutBudgetBackend(t *testing.T) {
	data, err := InstallationVars(installationSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "enable_budget") || strings.Contains(string(data), "history") {
		t.Errorf("tfvars = %s", data)
	}
}

func TestHistoryJobIsNotAWorkflowJob(t *testing.T) {
	h, err := History(parseLC(t, m4LocalConfig+m5Additions))
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(h.Job, "fugaro-") {
		t.Errorf("the history job %s would be counted by ls and max_parallel", h.Job)
	}
	if h.AccountID != "fugaro-history" || h.SchedulerRegion != "us-east4" || h.Image != "us-east5-docker.pkg.dev/proj-1234/fugaro-base/history:latest" || h.DeployJob {
		t.Errorf("history = %+v", h)
	}
}

func TestAdminsFromPolicy(t *testing.T) {
	p := &crm.Policy{Bindings: []*crm.Binding{
		{Role: "roles/owner", Members: []string{"user:b@example.com", "user:a@example.com", "group:g@example.com", "domain:example.com", "allUsers", "allAuthenticatedUsers", "serviceAccount:ci@proj-1234.iam.gserviceaccount.com"}},
		{Role: "roles/editor", Members: []string{"user:a@example.com", "user:c@example.com", "serviceAccount:123-compute@developer.gserviceaccount.com", "serviceAccount:123@cloudservices.gserviceaccount.com",
			"serviceAccount:proj-1234@appspot.gserviceaccount.com", "deleted:user:gone@example.com?uid=1", "projectOwner:proj-1234", "user:*@example.com"}},
		{Role: "roles/viewer", Members: []string{"user:viewer@example.com"}},
		{Role: "roles/owner", Members: []string{"user:timed@example.com"}, Condition: &crm.Expr{Title: "temp", Expression: "request.time < timestamp('2030-01-01T00:00:00Z')"}},
	}}
	admins, skipped := AdminsFromPolicy(p)
	if want := []string{"group:g@example.com", "user:a@example.com", "user:b@example.com", "user:c@example.com"}; !slices.Equal(admins, want) {
		t.Errorf("admins = %v, want %v", admins, want)
	}
	for _, m := range admins {
		if strings.Contains(m, "gserviceaccount") || strings.HasPrefix(m, "domain:") || strings.Contains(m, "*") || m == "allUsers" {
			t.Errorf("admin %s", m)
		}
	}
	for _, want := range []string{"domain:example.com", "allUsers", "gserviceaccount.com", "user:timed@example.com (roles/owner, conditional)", "deleted:user"} {
		if !slices.ContainsFunc(skipped, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("%q not said among %v", want, skipped)
		}
	}
	if a, _ := AdminsFromPolicy(&crm.Policy{}); len(a) != 0 {
		t.Errorf("an empty policy: %v", a)
	}
}

func TestDefaultAccountRisks(t *testing.T) {
	p := &crm.Policy{Bindings: []*crm.Binding{
		{Role: "roles/editor", Members: []string{"serviceAccount:123-compute@developer.gserviceaccount.com", "serviceAccount:123@cloudbuild.gserviceaccount.com",
			"serviceAccount:proj-1234@appspot.gserviceaccount.com", "serviceAccount:123@cloudservices.gserviceaccount.com", "serviceAccount:ci@proj-1234.iam.gserviceaccount.com", "user:a@example.com"}},
		{Role: "roles/owner", Members: []string{"serviceAccount:123-compute@developer.gserviceaccount.com"}},
		{Role: "roles/cloudbuild.builds.builder", Members: []string{"serviceAccount:456@cloudbuild.gserviceaccount.com"}},
	}}
	want := []string{"123-compute@developer.gserviceaccount.com (roles/editor)", "123-compute@developer.gserviceaccount.com (roles/owner)",
		"123@cloudbuild.gserviceaccount.com (roles/editor)", "proj-1234@appspot.gserviceaccount.com (roles/editor)"}
	if got := DefaultAccountRisks(p); !slices.Equal(got, want) {
		t.Errorf("risks = %v, want %v", got, want)
	}
	if got := DefaultAccountRisks(&crm.Policy{}); len(got) != 0 {
		t.Errorf("an empty policy: %v", got)
	}
}

func TestCheckFirebaseMembers(t *testing.T) {
	for member, ok := range map[string]bool{
		"user:a@example.com":  true,
		"group:g@example.com": true,
		"serviceAccount:ci@other-project.iam.gserviceaccount.com":                   true,
		"serviceAccount:fugaro-aurora-web-1a2b3c@proj-1234.iam.gserviceaccount.com": false,
		"serviceAccount:fugaro-b-aurora-9f8e7d@proj-1234.iam.gserviceaccount.com":   false,
		"serviceAccount:fugaro-scheduler@proj-1234.iam.gserviceaccount.com":         false,
		"serviceAccount:fugaro-history@proj-1234.iam.gserviceaccount.com":           false,
		"serviceAccount:fugaro-token-signer@aurora-fp.iam.gserviceaccount.com":      false,
		"domain:example.com":     false,
		"user:*@example.com":     false,
		"allUsers":               false,
		"allAuthenticatedUsers":  false,
		"a@example.com":          false,
		"user:":                  false,
		"user:a b@example.com":   false,
		"projectOwner:proj-1234": false,
		"deleted:user:a@e.com":   false,
	} {
		err := CheckFirebaseMembers("proj-1234", "aurora-fp", map[string][]string{"launchers": {member}})
		if (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", member, err, ok)
		}
	}
	var ue *UserError
	if err := CheckFirebaseMembers("proj-1234", "aurora-fp", map[string][]string{"a": {"domain:x"}}); !errors.As(err, &ue) {
		t.Errorf("a refusal is a user error: %v", err)
	}
}

func TestFirebaseSpecRefusals(t *testing.T) {
	inst := installationSpec(t)
	for name, in := range map[string]FirebaseInputs{
		"not an id":         {FP: "Not A Project"},
		"job account admin": {FP: "aurora-fp", BudgetAdmins: []string{"serviceAccount:fugaro-x@proj-1234.iam.gserviceaccount.com"}},
	} {
		if _, err := Firebase(inst, in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	inst.Launchers = []string{"domain:example.com"}
	if _, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp"}); err == nil {
		t.Error("a domain: launcher reached the Firebase project")
	}
}

// The Firebase project may be the installation's own GCP project (user
// ruling 2026-10-04, design D3 revised): the same checks apply, the Firebase
// root leaves the two APIs the installation root enables to it, and the
// two-project layout's tfvars carry no such field.
func TestFirebaseSameProject(t *testing.T) {
	inst := installationSpec(t)
	in := FirebaseInputs{FP: inst.Project, Admins: []string{"user:owner@example.com"}, HistoryAccount: "fugaro-history@proj-1234.iam.gserviceaccount.com", FirestoreDatabaseExists: true}
	spec, err := Firebase(inst, in)
	if err != nil {
		t.Fatalf("the installation's own project refused: %v", err)
	}
	if spec.Project != inst.Project || !slices.Equal(spec.SkipAPIs, SharedAPIs) {
		t.Errorf("spec = %+v", spec)
	}
	data, err := FirebaseVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "firebase-same-project.tfvars.json", data)

	// A Fugaro-managed account is still refused as a budget admin: in one
	// project the job, build, scheduler, history and signer accounts all
	// live in the FP.
	for _, m := range []string{"fugaro-x@proj-1234.iam.gserviceaccount.com", "fugaro-token-signer@proj-1234.iam.gserviceaccount.com"} {
		in.BudgetAdmins = []string{"serviceAccount:" + m}
		if _, err := Firebase(inst, in); err == nil {
			t.Errorf("%s accepted as a budget admin of the same project", m)
		}
	}

	// Two projects: no skip_apis in the tfvars (belong's stay as they were).
	two, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := FirebaseVars(two)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "skip_apis") {
		t.Errorf("two-project tfvars name skip_apis: %s", b)
	}
}

var googleAPIRE = regexp.MustCompile(`"([a-z0-9]+\.googleapis\.com)"`)

// SharedAPIs is exactly the overlap of the APIs the two modules enable, read
// from the embedded Terraform: a new overlap would make both roots own one
// google_project_service in a same-project layout.
func TestSharedAPIsAreTheOverlap(t *testing.T) {
	apis := func(path string) map[string]bool {
		b, err := fs.ReadFile(terraform.FS, path)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range googleAPIRE.FindAllStringSubmatch(string(b), -1) {
			out[m[1]] = true
		}
		return out
	}
	inst, fb := apis("gcp/modules/installation/apis.tf"), apis("gcp/modules/firebase/apis.tf")
	var overlap []string
	for a := range fb {
		if inst[a] {
			overlap = append(overlap, a)
		}
	}
	slices.Sort(overlap)
	if !slices.Equal(overlap, SharedAPIs) {
		t.Errorf("SharedAPIs = %v, but the two modules both enable %v", SharedAPIs, overlap)
	}
}

// The shared accounts reach the Firebase root from the installation's outputs
// alone: until those exist the root names neither.
func TestFirebaseTakesThePersonAccountsFromTheOutputs(t *testing.T) {
	vars := func(in FirebaseInputs) string {
		in.FP = "aurora-fp"
		in.HistoryAccount = "fugaro-history@proj-1234.iam.gserviceaccount.com"
		fs, err := Firebase(installationSpec(t), in)
		if err != nil {
			t.Fatal(err)
		}
		data, err := FirebaseVars(fs)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got := vars(FirebaseInputs{}); strings.Contains(got, "person_") {
		t.Errorf("no outputs, and the root names a shared account:\n%s", got)
	}
	operator, viewer := tf.PersonAccount(tf.PersonOperatorAccountID, "proj-1234"), tf.PersonAccount(tf.PersonViewerAccountID, "proj-1234")
	got := vars(FirebaseInputs{PersonOperatorAccount: operator, PersonViewerAccount: viewer})
	for _, want := range []string{`"person_operator_account": "` + operator + `"`, `"person_viewer_account": "` + viewer + `"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the tfvars lack %s:\n%s", want, got)
		}
	}
}

func TestDecodeFirebaseOutputs(t *testing.T) {
	good := map[string]json.RawMessage{"rtdb_url": json.RawMessage(`"https://x.firebaseio.com"`), "firebase_api_key": json.RawMessage(`"AIzaKey"`),
		"token_signer": json.RawMessage(`"s@x.iam.gserviceaccount.com"`), "firebase_project": json.RawMessage(`"aurora-fp"`)}
	o, err := DecodeFirebaseOutputs(good)
	if err != nil || o.RTDBURL != "https://x.firebaseio.com" || o.FirebaseProject != "aurora-fp" {
		t.Fatalf("%+v, %v", o, err)
	}
	if _, err := DecodeFirebaseOutputs(nil); !errors.Is(err, ErrNoFirebaseOutputs) {
		t.Errorf("empty: %v", err)
	}
	bad := map[string]json.RawMessage{}
	for k, v := range good {
		bad[k] = v
	}
	bad["rtdb_url"] = json.RawMessage(`null`)
	if _, err := DecodeFirebaseOutputs(bad); err == nil {
		t.Error("a null rtdb_url decoded")
	}
	delete(bad, "rtdb_url")
	if _, err := DecodeFirebaseOutputs(bad); err == nil {
		t.Error("a missing rtdb_url decoded")
	}
}

func planDeleting(addr string) *tf.Plan {
	return &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: addr, Change: tf.Change{Actions: []string{"delete"}}}}}
}

func TestDeleteHintsForFirebaseGrants(t *testing.T) {
	hints := DeleteHints(planDeleting(`module.firebase.google_project_iam_member.admin["user:a@example.com"]`), nil)
	if len(hints) != 1 || !strings.Contains(hints[0], "owners and editors") || !strings.Contains(hints[0], "--budget-admin") {
		t.Errorf("hints = %v", hints)
	}
	hints = DeleteHints(planDeleting("module.installation.google_cloud_run_v2_job.history[0]"), nil)
	if len(hints) != 1 || !strings.Contains(hints[0], "--firebase-project") {
		t.Errorf("hints = %v", hints)
	}
}

// --- the database -----------------------------------------------------------

func newDB(t *testing.T, mode string) (*DB, *gcpfake.RTDB) {
	t.Helper()
	f := gcpfake.NewRTDB(t)
	c, err := rtdb.New(f.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	return NewDB(c, "aurora", "proj-1234", mode), f
}

func deploy(t *testing.T, d *DB) []DBAction {
	t.Helper()
	acts, _, err := d.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	return acts
}

func TestDBDeploysAndThenChangesNothing(t *testing.T) {
	d, f := newDB(t, "")
	acts := deploy(t, d)
	var paths []string
	for _, a := range acts {
		paths = append(paths, a.Path)
	}
	// The rules are last of the database's own writes; the actions after them
	// are the generation markers, one per family — this binary's rules, the
	// credentials children, the workspace family and the orchestrator subtree —
	// none of which may be written unless the deploy succeeded
	// (TestRulesMarkerOnlyAfterTheRulesDeploy in internal/cli drives the failing
	// case through init).
	wantPaths := []string{"fugaro/mark", "fugaro/project", "config/mode", "config/limits", "rules",
		projectpolicy.PathRulesMarker(), rules.PathCredsRulesMarker(), rules.PathWorkspaceRulesMarker(),
		rules.PathOrchestratorRulesMarker()}
	if !slices.Equal(paths, wantPaths) {
		t.Fatalf("actions = %v, want %v (the rules last, their marker after them)", paths, wantPaths)
	}
	if f.Value("fugaro/project") != "aurora" || f.Value("config/mode") != "observe" || f.RulePuts() != 1 {
		t.Errorf("database = %v, rules %d", f.Value(""), f.RulePuts())
	}
	if got := f.Value(projectpolicy.PathRulesMarker()); got != json.Number(strconv.Itoa(projectpolicy.RulesVersion)) {
		t.Errorf("%s = %#v, want %d (RulesVersion)", projectpolicy.PathRulesMarker(), got, projectpolicy.RulesVersion)
	}
	if got := f.Value(rules.PathCredsRulesMarker()); got != json.Number(strconv.Itoa(rules.CredsRulesVersion)) {
		t.Errorf("%s = %#v, want %d (CredsRulesVersion): the credentials children's generation", rules.PathCredsRulesMarker(), got, rules.CredsRulesVersion)
	}
	if got := f.Value(rules.PathWorkspaceRulesMarker()); got != json.Number(strconv.Itoa(rules.WorkspaceRulesVersion)) {
		t.Errorf("%s = %#v, want %d (WorkspaceRulesVersion): the workspace family's generation", rules.PathWorkspaceRulesMarker(), got, rules.WorkspaceRulesVersion)
	}
	if got := f.Value(rules.PathOrchestratorRulesMarker()); got != json.Number(strconv.Itoa(rules.OrchestratorRulesVersion)) {
		t.Errorf("%s = %#v, want %d (OrchestratorRulesVersion): the orchestrator subtree's generation", rules.PathOrchestratorRulesMarker(), got, rules.OrchestratorRulesVersion)
	}
	lim, _ := f.Value(budget.PathLimits).(map[string]any)
	if len(lim) != 5 || lim["maxReserveMicros"] == nil {
		t.Errorf("config/limits = %v, want the four markers beside maxReserveMicros", lim)
	}
	want, _ := rules.Generate()
	if !SameJSON(f.Rules(), want) {
		t.Error("the deployed rules are not the generated ones")
	}
	d2 := NewDB(d.c, "aurora", "proj-1234", "")
	if acts, _, err := d2.Plan(context.Background()); err != nil || len(acts) != 0 {
		t.Fatalf("a second plan: %v, %v", acts, err)
	}
}

// TestDBUpdateCarriesTheWidenedOutcomeStatus: an installation whose deployed
// rules are the document of the release before NV0 — the outcome's status
// validator without the run status `unreviewed` (docs/binary-allow-rule's NV0,
// D994) — converges under one `fugaro update --firebase-project`. The rules
// stage redeploys a document infra.SameJSON reports as different, whatever the
// markers say, so the widened validator reaches a database that has not seen it
// with no bump and no second command: RulesVersion moves for a change that
// opens a family to a client, and this one admits a value the runs of this
// release write under a `.write` that does not move, where a bump would drop
// every published policy on an installation whose owner has not redeployed yet.
//
// The previous document is derived from this build's, the way internal/cli's
// previousRulesDocument derives the release before a family was added: the
// release behind this one is not in the tree, so the fixture is this document
// with the one clause removed. The assertion that the deploy puts the clause
// back is what makes this a convergence test rather than a restatement of
// SameJSON.
//
// Hand mutation this fails on: a plan that leaves a database alone when only
// the widened validator differs (the installation keeps filing every unreviewed
// run as an infrastructure error), or a template that loses the clause (the
// fixture then fails to build, naming the release it is derived from).
func TestDBUpdateCarriesTheWidenedOutcomeStatus(t *testing.T) {
	d, f := newDB(t, "")
	deploy(t, d)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	// The one clause NV0 adds, in the template's own spelling.
	const clause = " || newData.val() == 'unreviewed'"
	if !bytes.Contains(gen, []byte(clause)) {
		t.Fatalf("the generated rules do not accept the run status 'unreviewed': this fixture derives the release before the one that widens the outcome's status validator")
	}
	f.SetRules([]byte(strings.Replace(string(gen), clause, "", 1)))

	acts, _, err := d.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, a := range acts {
		paths = append(paths, a.Path)
	}
	if !slices.Equal(paths, []string{"rules"}) {
		t.Fatalf("actions = %v, want the rules deployed over the document the installation still runs", paths)
	}
	if err := d.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !SameJSON(f.Rules(), gen) {
		t.Error("the deployed rules are not the generated ones after the update")
	}
	if !bytes.Contains(f.Rules(), []byte(clause)) {
		t.Error("the update left the outcome's status validator without 'unreviewed': the installation keeps a database that files every unreviewed run as an infrastructure error it is not")
	}
}

func TestDBModeIsChangedOnlyOnRequest(t *testing.T) {
	// Enforce on a database without both global caps is refused, writing nothing.
	d, f := newDB(t, "enforce")
	f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "gcp_project": "proj-1234", "version": 1})
	for _, seed := range []any{nil, map[string]any{"dailyMicros": 150_000_000}, map[string]any{"perRunMicros": 20_000_000}} {
		f.Set("config/caps/global", seed)
		_, _, err := d.Plan(context.Background())
		var ue *UserError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), "fugaro budget set --global") || f.Value("fugaro/project") != nil || f.RulePuts() != 0 {
			t.Fatalf("caps %v: err %v; the refusal must come before any write", seed, err)
		}
	}
	f.Set("config/caps/global", map[string]any{"dailyMicros": 150_000_000, "perRunMicros": 20_000_000})
	acts, _, err := d.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(acts, func(a DBAction) bool { return a.Path == "config/mode" && strings.Contains(a.Text, "enforce") }) {
		t.Errorf("actions = %v", acts)
	}
	if err := d.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A run without a mode keeps enforce; asking for observe changes it, and
	// says old -> new.
	if _, _, err := NewDB(d.c, "aurora", "proj-1234", "").Plan(context.Background()); err != nil {
		t.Errorf("keeps: %v", err)
	}
	if f.Value("config/mode") != "enforce" {
		t.Errorf("mode = %v", f.Value("config/mode"))
	}
	acts, _, err = NewDB(d.c, "aurora", "proj-1234", "observe").Plan(context.Background())
	if err != nil || len(acts) != 1 || !strings.Contains(acts[0].Text, "enforce -> observe") {
		t.Errorf("acts %v, err %v", acts, err)
	}
}

// An existing limits node keeps its other fields; an owner-set max reserve is
// not touched.
func TestDBLimitsKeepOwnerValues(t *testing.T) {
	d, f := newDB(t, "")
	f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "gcp_project": "proj-1234", "version": 1})
	f.Set("config/limits", map[string]any{"other": 7})
	deploy(t, d)
	lim, _ := f.Value("config/limits").(map[string]any)
	if lim["other"] == nil || lim["maxReserveMicros"] == nil {
		t.Errorf("limits = %v", lim)
	}
	f.Set("config/limits", map[string]any{"maxReserveMicros": 1_000_000})
	acts, _, err := NewDB(d.c, "aurora", "proj-1234", "").Plan(context.Background())
	if err != nil || slices.ContainsFunc(acts, func(a DBAction) bool { return a.Path == "config/limits" }) {
		t.Errorf("the owner's max reserve would be rewritten: %v, %v", acts, err)
	}
}

// A deployed marker *above* this binary's RulesVersion is a newer Fugaro's
// rules. fugaro update --firebase-project deploys the rules the binary carries,
// so an older binary would put its own, older document over the newer
// installation's and record generation RulesVersion in the marker over the newer
// number — the downgrade `fugaro doctor` warns about and tells the owner not to
// cause ("do not re-run 'fugaro update --firebase-project' with this binary",
// doctorRulesSkew).
// The deploy path refuses instead: nothing is planned, nothing is written, and
// the rules and the marker are left exactly as the newer installation left
// them.
//
// A marker above this binary's RulesVersion needs a future release's write;
// the boundary is what this test pins before that release exists.
//
// Hand mutation this fails on: dropping the refusal (or widening it to `>=`),
// which plans the rules deploy over the newer document and the marker write
// down to this generation.
func TestDBRefusesToDeployOverNewerRules(t *testing.T) {
	d, f := newDB(t, "")
	deploy(t, d)
	if n := f.RulePuts(); n != 1 {
		t.Fatalf("rules deployed %d times, want 1 (the fixture)", n)
	}
	// A newer Fugaro has been here: its marker, and (in a real installation) its
	// rules document.
	newer := projectpolicy.RulesVersion + 1
	f.Set(projectpolicy.PathRulesMarker(), newer)
	before, _ := json.Marshal(f.Value(""))
	puts := len(f.Requests())

	acts, _, err := d.Plan(context.Background())
	var ue *UserError
	if !errors.As(err, &ue) {
		t.Fatalf("Plan = (%v, %v), want a refusal: an older binary must not deploy its rules over a newer installation's", acts, err)
	}
	for _, want := range []string{projectpolicy.PathRulesMarker(), strconv.Itoa(newer), strconv.Itoa(projectpolicy.RulesVersion)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if len(acts) != 0 {
		t.Errorf("acts = %v, want none: a refused plan proposes nothing to apply", acts)
	}
	after, _ := json.Marshal(f.Value(""))
	if string(before) != string(after) || f.RulePuts() != 1 {
		t.Errorf("the refusal wrote: database %s -> %s, rules put %d times", before, after, f.RulePuts())
	}
	for _, q := range f.Requests()[puts:] {
		if q.Method == "PUT" || q.Method == "PATCH" {
			t.Errorf("the refused plan wrote %s /%s", q.Method, q.Path)
		}
	}
	// The state is still the newer installation's, so the database is not left
	// in a half-read state either: a marker at this generation plans normally.
	f.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	if _, _, err := NewDB(d.c, "aurora", "proj-1234", "").Plan(context.Background()); err != nil {
		t.Errorf("a database at this generation is refused: %v", err)
	}
}

// The credentials marker (credentials-service plan, task C1.3) is written the
// way the rules-generation marker is: after the rules PUT succeeds, and on the
// no-deploy path too, when it is absent. It records the generation of the
// credentials children (/creds denied, the registry entry's `credential` and
// `waiting_until`, the by-tier counters), which a cascade launch, the init
// stage and doctor read before a run may start -- a marker of its own rather
// than a `RulesVersion` bump, which would drop every published policy on an
// installation whose owner has not redeployed yet.
//
// Hand mutation this fails on: writing the marker before the rules (a failed
// deploy then claims rules that are not there), or dropping the write
// altogether (a cascade launch reads nothing and is refused on an installation
// that has deployed).
func TestFirebaseDeployWritesCredsMarker(t *testing.T) {
	d, f := newDB(t, "")
	acts := deploy(t, d)
	rulesAt, credsAt := -1, -1
	for i, a := range acts {
		switch a.Path {
		case "rules":
			rulesAt = i
		case rules.PathCredsRulesMarker():
			credsAt = i
		}
	}
	if rulesAt < 0 || credsAt < 0 {
		t.Fatalf("actions = %v, want the rules deploy and the credentials marker", acts)
	}
	if credsAt < rulesAt {
		t.Errorf("the credentials marker (%d) is planned before the rules deploy (%d): it must not claim rules that are not there", credsAt, rulesAt)
	}
	if !strings.Contains(acts[credsAt].Text, rules.PathCredsRulesMarker()) {
		t.Errorf("the marker's action text does not name it: %q", acts[credsAt].Text)
	}
	if got := f.Value(rules.PathCredsRulesMarker()); got != json.Number(strconv.Itoa(rules.CredsRulesVersion)) {
		t.Errorf("%s = %#v, want %d", rules.PathCredsRulesMarker(), got, rules.CredsRulesVersion)
	}
}

// A database whose deployed rules already equal the generated document needs no
// deploy -- and a credentials marker that is absent is still written, because
// the document that carries the children is the one running. That is the path
// an installation takes when it upgrades the CLI and its rules were already at
// this generation.
//
// Hand mutation this fails on: writing the marker only when a rules deploy was
// planned.
func TestFirebaseNoDeployWritesAbsentCredsMarker(t *testing.T) {
	d, f := newDB(t, "")
	deploy(t, d)
	f.Set(rules.PathCredsRulesMarker(), nil) // the marker an earlier init never wrote
	d2 := NewDB(d.c, "aurora", "proj-1234", "")
	acts, _, err := d2.Plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 1 || acts[0].Path != rules.PathCredsRulesMarker() {
		t.Fatalf("actions = %v, want the credentials marker alone (no rules deploy: the deployed document is the generated one)", acts)
	}
	if err := d2.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.Value(rules.PathCredsRulesMarker()); got != json.Number(strconv.Itoa(rules.CredsRulesVersion)) {
		t.Errorf("%s = %#v, want %d", rules.PathCredsRulesMarker(), got, rules.CredsRulesVersion)
	}
	if n := f.RulePuts(); n != 1 {
		t.Errorf("the rules were deployed %d times, want 1 (the fixture's): the marker write must not redeploy", n)
	}
}

// A credentials marker above this binary's CredsRulesVersion is a newer
// Fugaro's, and the same refusal as the rules marker's applies: this binary's
// document does not carry the children that marker describes, so deploying it
// would leave a `cascade` launch passing a gate on rules that are not there.
// Nothing is planned and nothing is written.
//
// Hand mutation this fails on: dropping the refusal (the plan then writes this
// binary's older document and the marker down to this version), or widening it
// to `>=` (which refuses a database at this generation).
func TestFirebasePlanRefusesNewerCredsMarker(t *testing.T) {
	d, f := newDB(t, "")
	deploy(t, d)
	newer := rules.CredsRulesVersion + 1
	f.Set(rules.PathCredsRulesMarker(), newer)
	before, _ := json.Marshal(f.Value(""))
	puts := len(f.Requests())

	acts, _, err := d.Plan(context.Background())
	var ue *UserError
	if !errors.As(err, &ue) {
		t.Fatalf("Plan = (%v, %v), want a refusal: this binary must not deploy over a newer credentials generation", acts, err)
	}
	for _, want := range []string{rules.PathCredsRulesMarker(), strconv.Itoa(newer), strconv.Itoa(rules.CredsRulesVersion)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if len(acts) != 0 {
		t.Errorf("acts = %v, want none", acts)
	}
	after, _ := json.Marshal(f.Value(""))
	if string(before) != string(after) || f.RulePuts() != 1 {
		t.Errorf("the refusal wrote: database %s -> %s, rules put %d times", before, after, f.RulePuts())
	}
	for _, q := range f.Requests()[puts:] {
		if q.Method == "PUT" || q.Method == "PATCH" {
			t.Errorf("the refused plan wrote %s /%s", q.Method, q.Path)
		}
	}
	// A marker at this generation plans normally, and one below it is a database
	// whose rules predate the children: that is the deploy this binary is for.
	for _, seed := range []int{rules.CredsRulesVersion, rules.CredsRulesVersion - 1} {
		f.Set(rules.PathCredsRulesMarker(), seed)
		if _, _, err := NewDB(d.c, "aurora", "proj-1234", "").Plan(context.Background()); err != nil {
			t.Errorf("a credentials marker at %d is refused: %v", seed, err)
		}
	}
}

// A workspace marker above this binary's WorkspaceRulesVersion is a newer
// Fugaro's, and the refusal is the same one the other two markers give: this
// binary's document does not carry the workspace family that marker describes,
// so deploying it would take the record, the admitted-token hashes, the meter
// and the rollup out from under a database that runs with them. Nothing is
// planned and nothing is written.
func TestFirebasePlanRefusesNewerWorkspaceMarker(t *testing.T) {
	d, f := newDB(t, "")
	deploy(t, d)
	newer := rules.WorkspaceRulesVersion + 1
	f.Set(rules.PathWorkspaceRulesMarker(), newer)
	before, _ := json.Marshal(f.Value(""))
	puts := len(f.Requests())

	acts, _, err := d.Plan(context.Background())
	var ue *UserError
	if !errors.As(err, &ue) {
		t.Fatalf("Plan = (%v, %v), want a refusal: this binary must not deploy over a newer workspace generation", acts, err)
	}
	for _, want := range []string{rules.PathWorkspaceRulesMarker(), strconv.Itoa(newer), strconv.Itoa(rules.WorkspaceRulesVersion)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if len(acts) != 0 {
		t.Errorf("acts = %v, want none", acts)
	}
	after, _ := json.Marshal(f.Value(""))
	if string(before) != string(after) || f.RulePuts() != 1 {
		t.Errorf("the refusal wrote: database %s -> %s, rules put %d times", before, after, f.RulePuts())
	}
	for _, q := range f.Requests()[puts:] {
		if q.Method == "PUT" || q.Method == "PATCH" {
			t.Errorf("the refused plan wrote %s /%s", q.Method, q.Path)
		}
	}
	// A marker at this generation plans normally, and one below it is a database
	// whose rules predate the family: that is the deploy this binary is for.
	for _, seed := range []int{rules.WorkspaceRulesVersion, rules.WorkspaceRulesVersion - 1} {
		f.Set(rules.PathWorkspaceRulesMarker(), seed)
		if _, _, err := NewDB(d.c, "aurora", "proj-1234", "").Plan(context.Background()); err != nil {
			t.Errorf("a workspace marker at %d is refused: %v", seed, err)
		}
	}
}

// The refusals below each prescribe a remedy, and a remedy has to be a command
// that runs: the retired verb is a hidden tombstone that prints one sentence and
// exits 1 (internal/cli/retired.go, W1.2), so a refusal that says "re-run init"
// sends the operator to a command that cannot carry the remedy out. That bare
// spelling is also the one the rename census cannot see: its pattern wants the
// binary in front of the verb or a flag after it, and it enforces both of those
// tree-wide already, so nothing else in the tree fails when one of these
// messages grows the retired verb back. This check is case-insensitive and
// covers the imperative ("Run init with --budget-mode observe") as well as the
// compound ("re-run init").
//
// Hand mutation this fails on: putting "and re-run init with the newer binary"
// back in either marker refusal, "then rerun init" back in the Firestore one, or
// "Run init with --budget-mode observe" back in the no-caps one: the message
// stops naming a door that runs, and the retired-verb check fires.
func TestRefusalsPrescribeACommandThatRuns(t *testing.T) {
	var messages []string
	collect := func(what string, err error) {
		if err == nil {
			t.Fatalf("%s is not refused", what)
		}
		messages = append(messages, err.Error())
	}

	// The rules marker above this binary's generation.
	d, f := newDB(t, "")
	deploy(t, d)
	f.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion+1)
	_, _, err := d.Plan(context.Background())
	collect("a rules marker above this binary's generation", err)

	// The credentials marker above this binary's generation.
	d2, f2 := newDB(t, "")
	deploy(t, d2)
	f2.Set(rules.PathCredsRulesMarker(), rules.CredsRulesVersion+1)
	_, _, err = d2.Plan(context.Background())
	collect("a credentials marker above this binary's generation", err)

	// The workspace marker above this binary's generation.
	d3, f3 := newDB(t, "")
	deploy(t, d3)
	f3.Set(rules.PathWorkspaceRulesMarker(), rules.WorkspaceRulesVersion+1)
	_, _, err = d3.Plan(context.Background())
	collect("a workspace marker above this binary's generation", err)

	// A Firestore release that is not deny-all.
	fr := gcpfake.NewFirebaseRules(t, "aurora")
	fr.SeedRelease("rules_version = '2';\nservice cloud.firestore { match /databases/{d}/documents { match /{x=**} { allow read, write: if true; } } }")
	rc := &RulesClient{Endpoint: fr.URL, Project: "aurora", HTTP: fr.Client()}
	_, err = rc.inspect(context.Background(), FirestoreRules)
	collect("a Firestore release that is not deny-all", err)

	// A door's own plan under --budget-mode enforce, with no global caps to
	// compare a run against.
	collect("--budget-mode enforce without the database's global caps", NoCapsForEnforce())

	if len(messages) != 5 {
		t.Fatalf("collected %d refusal(s), want 5", len(messages))
	}
	for _, msg := range messages {
		if !strings.Contains(msg, "fugaro update --firebase-project") {
			t.Errorf("the refusal does not name 'fugaro update --firebase-project', the door that deploys the rules it refuses: %s", msg)
		}
		// And it names the project that door takes: --firebase-project is a
		// string flag with no default, so a message that stops at the flag
		// prints a command that cannot run — the same failure as the retired
		// verb, one token further along.
		for i := 0; ; {
			j := strings.Index(msg[i:], firebaseFlag)
			if j < 0 {
				break
			}
			rest := strings.TrimLeft(msg[i+j+len(firebaseFlag):], " ")
			if rest == "" || !firebaseFlagValue(rest) {
				t.Errorf("the refusal stops at '--firebase-project', which takes a project id: the operator gets a command that fails on a missing argument: %s", msg)
			}
			i += j + len(firebaseFlag)
		}
		for _, bad := range []string{"re-run init", "rerun init", "run init"} {
			if strings.Contains(strings.ToLower(msg), bad) {
				t.Errorf("the refusal sends the operator to %q, and the retired verb is a hidden tombstone that exits 1: name the door that deploys the rules instead: %s", bad, msg)
			}
		}
	}
}

// firebaseFlag is the door these refusals prescribe, and firebaseFlagValue
// judges what follows it: a project id (a real one, or the placeholder a
// message with no config to read one from prints) and never a quote, a
// backtick or an English word carrying the sentence on.
const firebaseFlag = "fugaro update --firebase-project"

func firebaseFlagValue(rest string) bool {
	word := rest
	if k := strings.IndexAny(word, " \t\n"); k >= 0 {
		word = word[:k]
	}
	word = strings.Trim(word, ".,;:")
	if word == "" || !(word[0] == '<' || word[0] == '-' || word[0] >= '0' && word[0] <= '9' || word[0] >= 'a' && word[0] <= 'z' || word[0] >= 'A' && word[0] <= 'Z') {
		return false
	}
	for _, prose := range []string{"again", "with", "and", "would", "is", "to", "refuses", "refused", "never", "first"} {
		if word == prose {
			return false
		}
	}
	return true
}

func TestDBRefusals(t *testing.T) {
	for name, seed := range map[string]func(f *gcpfake.RTDB){
		"unmarked data":    func(f *gcpfake.RTDB) { f.Set("data", "x") },
		"unmarked project": func(f *gcpfake.RTDB) { f.Set("fugaro/project", "aurora") },
		"another's mark": func(f *gcpfake.RTDB) {
			f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "other", "gcp_project": "proj-1234", "version": 1})
		},
		"someone else's": func(f *gcpfake.RTDB) {
			f.Set("fugaro/mark", map[string]any{"managed_by": "someone", "project": "aurora", "gcp_project": "proj-1234", "version": 1})
		},
		"a mark of a future": func(f *gcpfake.RTDB) {
			f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "gcp_project": "proj-1234", "version": 2})
		},
		"same name, other GCP project": func(f *gcpfake.RTDB) {
			f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "gcp_project": "elsewhere", "version": 1})
		},
		"a mark without a GCP project": func(f *gcpfake.RTDB) {
			f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "version": 1})
		},
		"a string mark": func(f *gcpfake.RTDB) { f.Set("fugaro/mark", "yes") },
		"foreign name": func(f *gcpfake.RTDB) {
			f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "gcp_project": "proj-1234", "version": 1})
			f.Set("fugaro/project", "other")
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, f := newDB(t, "")
			seed(f)
			before, _ := json.Marshal(f.Value(""))
			_, _, err := d.Plan(context.Background())
			var ue *UserError
			if !errors.As(err, &ue) {
				t.Fatalf("err = %v", err)
			}
			after, _ := json.Marshal(f.Value(""))
			if string(before) != string(after) || f.RulePuts() != 0 {
				t.Error("a refusal wrote")
			}
		})
	}
}

// TestDBRefusesADatabaseWhoseRootIsNotAnObject: a root that holds a value is
// not an empty database, and setup may not adopt one and write over it. Check
// asks the root's keys first, and the client refuses a root it cannot decode as
// one node's keys — a database root is an object, so a scalar one is another
// program's — so the refusal happens before anything is written, not after the
// first node goes in.
func TestDBRefusesADatabaseWhoseRootIsNotAnObject(t *testing.T) {
	d, f := newDB(t, "")
	f.Set("", "a database this installation did not write")

	if _, err := d.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "decoding the root's keys") {
		t.Fatalf("Check = %v, and a root holding a value is not a database with no keys", err)
	}
	before, _ := json.Marshal(f.Value(""))
	if _, _, err := d.Plan(context.Background()); err == nil {
		t.Fatal("the plan went ahead over a database whose root is not an object")
	}
	after, _ := json.Marshal(f.Value(""))
	if string(before) != string(after) || f.RulePuts() != 0 {
		t.Error("a refusal wrote")
	}
}

// Apply stops at a node that changed since the plan, and leaves the rest.
func TestDBApplyStopsOnAChangedNode(t *testing.T) {
	d, f := newDB(t, "")
	if _, _, err := d.Plan(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.Set("fugaro/mark", map[string]any{"managed_by": "fugaro", "project": "aurora", "gcp_project": "proj-1234", "version": 1, "extra": true})
	err := d.Apply(context.Background())
	var ue *UserError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "changed while fugaro was running") {
		t.Fatalf("err = %v", err)
	}
	if f.RulePuts() != 0 {
		t.Error("the rules went in over a database that changed")
	}
}

func TestDBPermissionIsExplained(t *testing.T) {
	d, f := newDB(t, "")
	if _, _, err := d.Plan(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.DenyNext(1)
	err := d.Apply(context.Background())
	if err == nil || !strings.Contains(err.Error(), "firebasedatabase.admin") {
		t.Fatalf("err = %v", err)
	}
}

// Outputs read from a state bucket are checked as a set for the one Firebase
// project: a foreign but well-formed triple (another database, another signer,
// another project) is refused whole, field by field and together.
func TestFirebaseOutputsMustBelongToOneProject(t *testing.T) {
	good := FirebaseOutputs{RTDBURL: "https://aurora-fp-default-rtdb.firebaseio.com", FirebaseAPIKey: "AIzaSyA0123456789abcdefghijklmnopqrstu",
		TokenSigner: "fugaro-token-signer@aurora-fp.iam.gserviceaccount.com", FirebaseProject: "aurora-fp"}
	if err := CheckFirebaseOutputsFor(good, "", false); err != nil {
		t.Fatalf("own project, derived: %v", err)
	}
	regional := good
	regional.RTDBURL = "https://aurora-fp-default-rtdb.europe-west1.firebasedatabase.app"
	if err := CheckFirebaseOutputsFor(regional, "aurora-fp", false); err != nil {
		t.Fatalf("regional form: %v", err)
	}
	foreign := map[string]func(o *FirebaseOutputs){
		"database": func(o *FirebaseOutputs) { o.RTDBURL = "https://attacker-db.firebaseio.com" },
		"regional database of another project": func(o *FirebaseOutputs) {
			o.RTDBURL = "https://other-fp-default-rtdb.europe-west1.firebasedatabase.app"
		},
		"database with a path": func(o *FirebaseOutputs) { o.RTDBURL = "https://aurora-fp-default-rtdb.firebaseio.com/x" },
		"signer":               func(o *FirebaseOutputs) { o.TokenSigner = "attacker@other-fp.iam.gserviceaccount.com" },
		"signer of our project, another account": func(o *FirebaseOutputs) {
			o.TokenSigner = "evil@aurora-fp.iam.gserviceaccount.com"
		},
		"project": func(o *FirebaseOutputs) { o.FirebaseProject = "other-fp" },
		"all three": func(o *FirebaseOutputs) {
			o.RTDBURL, o.TokenSigner, o.FirebaseProject = "https://attacker-db.firebaseio.com", "attacker@other-fp.iam.gserviceaccount.com", "other-fp"
		},
	}
	for name, mut := range foreign {
		o := good
		mut(&o)
		// Passed --firebase-project aurora-fp: nothing else is accepted.
		if err := CheckFirebaseOutputsFor(o, "aurora-fp", false); err == nil {
			t.Errorf("%s accepted with --firebase-project aurora-fp", name)
		}
		// Derived from the state: the three still have to agree.
		if name != "project" {
			if err := CheckFirebaseOutputsFor(o, "", false); err == nil {
				t.Errorf("%s accepted when derived", name)
			}
		}
	}
	// A fake's loopback database is allowed only where fakes are.
	loop := good
	loop.RTDBURL = "http://127.0.0.1:9000"
	if CheckFirebaseOutputsFor(loop, "aurora-fp", false) == nil || CheckFirebaseOutputsFor(loop, "aurora-fp", true) != nil {
		t.Error("loopback rule")
	}
}

// W7: the member's own pin is the ONLY source of the workspace's read of this
// project's database. The Firebase root's tfvars carry the account the pin
// names — under the module's variable name, so the value a plan binds can be
// read back to the config it came from — and the module's own count reads ""
// as "no workspace", so a member of none creates neither the role nor the
// binding.
//
// Fails when the wiring defaults the account from anything of this
// installation's (a job account, a history account, an output): a workspace is
// another project's Fugaro installation and its credentials service is its
// own, so only what the member wrote down can be bound.
func TestTheWorkspaceReadIsTheMembersPinAndNothingElse(t *testing.T) {
	inst := installationSpec(t)
	account := "fugaro-credentials@ws-1234.iam.gserviceaccount.com"

	for _, in := range []FirebaseInputs{
		{FP: "aurora-fp"},
		{FP: "aurora-fp", WorkspaceServiceAccount: account},
	} {
		fs, err := Firebase(inst, in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		if fs.WorkspaceServiceAccount != in.WorkspaceServiceAccount {
			t.Errorf("the Firebase spec carries the account %q for a pin of %q", fs.WorkspaceServiceAccount, in.WorkspaceServiceAccount)
		}
		data, err := FirebaseVars(fs)
		if err != nil {
			t.Fatal(err)
		}
		var vars map[string]any
		if err := json.Unmarshal(data, &vars); err != nil {
			t.Fatal(err)
		}
		got, _ := vars[tf.WorkspaceAccessVariable].(string)
		if got != in.WorkspaceServiceAccount {
			t.Errorf("the Firebase root's %s = %q for a pin of %q, want the pin's value: the module binds it and an empty one creates nothing", tf.WorkspaceAccessVariable, got, in.WorkspaceServiceAccount)
		}
		// And no other account of this installation is in the vars under any
		// name: a member's own pin is the only principal that reaches the
		// workspace's read, so a first apply's outputs cannot move it.
		if in.WorkspaceServiceAccount == "" {
			for _, v := range vars {
				if s, ok := v.(string); ok && strings.Contains(s, "credentials@") {
					t.Errorf("a pin that names no workspace carries %q", s)
				}
			}
		}
	}

	// The shape is checked here rather than at the plan, and for the same
	// reason every other account is: IAM refuses a member it cannot find, and
	// a value the module's variable refuses would fail the apply after the
	// member's owner has confirmed it.
	for _, bad := range []string{
		"ws-1234",
		"fugaro-credentials@ws-1234",
		"user:someone@example.com",
		"fugaro-credentials@ws-1234.iam.gserviceaccount.com ",
	} {
		if _, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp", WorkspaceServiceAccount: bad}); err == nil {
			t.Errorf("%q was taken for the workspace's account", bad)
		} else if !strings.Contains(err.Error(), "workspace service account") {
			t.Errorf("the refusal of %q is %v, and it does not name what was wrong", bad, err)
		}
	}
}

// The Firebase root's own IAM, read as text (coordinator plan P9b, the fence).
//
// These do not plan the module: a plan needs the Google provider, which is not
// in this tree, and what they decide is who the module can bind a database role
// to — which no Go-level check of the spec can state, because the grant is a
// resource and the account it names is a variable. The mutation each fails on
// is the one P9b's red step names: a database role granted to a job's account,
// or to the front door's.

// tfResourceBlocks returns this directory's resources, keyed "type.name", with
// their bodies and with comment lines dropped: a role a comment mentions is not
// a role the module grants. A root that declares none — the two roots below are
// module calls — answers an empty map rather than failing, and the callers that
// mean a module say so.
func tfResourceBlocks(t *testing.T, dir string) map[string]string {
	t.Helper()
	src := readDir(t, dir)
	var kept strings.Builder
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		kept.WriteString(line)
		kept.WriteString("\n")
	}
	blocks := map[string]string{}
	for _, m := range regexp.MustCompile(`(?ms)^resource\s+"([a-z0-9_]+)"\s+"([a-z0-9_]+)"\s*\{(.*?)^\}`).FindAllStringSubmatch(kept.String(), -1) {
		blocks[m[1]+"."+m[2]] = m[3]
	}
	return blocks
}

// tfAttr is the expression a block gives an attribute, "" when it sets none.
func tfAttr(body, name string) string {
	m := regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*(.+?)\s*$`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// databaseGrant is one grant of a database role: the member it binds — a member
// expression, or the member list for a binding — and the set it iterates. The
// two are read together because `each.value` is only a principal through its
// own for_each: a member that names a set is one whoever wrote that set, and
// every grant in this module is spelled that way (iam.tf).
//
// The role and, for a custom role this tree declares, its permission list are
// read with them because Realtime Database IAM has no path-level scope
// (D2020 (a)): what a grant reaches is decided by the permission list of the
// role it names and by nothing else, so a walk that knew only the member could
// not tell the front door's read from a write on the same account.
type databaseGrant struct {
	member  string
	forEach string
	// role is the grant's role expression with its quotes, e.g.
	// "roles/firebasedatabase.viewer" or the module's own
	// "projects/${var.coordinator.firebase_project}/roles/fugaroStateRead".
	role string
	// perms is the permission list of the custom role that expression names,
	// empty when the expression names no custom role of this directory (a
	// predefined role, whose permissions are Google's to define).
	perms []string
}

// databaseRoleMembers returns every grant of a role that carries a database
// permission in this directory, keyed "resource" and valued with the grant. A
// role carries one if it is a predefined firebasedatabase role or a custom role
// this module declares whose permissions name firebasedatabase (the
// workspace's read, modules/firebase/workspace_access.tf).
//
// Both shapes an IAM grant takes are read: an `_iam_member` carries one member
// and an `_iam_binding` carries a list of them, and a walk that read only the
// first would pass a module that granted the front door the database through
// the second. An `_iam_policy` is a third shape whose members this walk cannot
// read — they live in a policy document, a data source elsewhere in the tree —
// so its presence in a directory walked here fails by name: a membership that
// cannot be read is not one that can be passed.
func databaseRoleMembers(t *testing.T, dir string) map[string]databaseGrant {
	t.Helper()
	blocks := tfResourceBlocks(t, dir)
	custom := map[string][]string{}
	for key, body := range blocks {
		if strings.HasPrefix(key, "google_project_iam_custom_role.") {
			custom[strings.Trim(tfAttr(body, "role_id"), `"`)] = tfPermissions(body)
		}
		if strings.Contains(key, "_iam_policy.") {
			t.Errorf("%s: %s is an IAM policy document, and the members it binds are in a policy this walk does not read; grant with an _iam_member or an _iam_binding so the fence can see who holds the database", dir, key)
		}
	}
	out := map[string]databaseGrant{}
	for key, body := range blocks {
		var member string
		switch {
		case strings.Contains(key, "_iam_member."):
			member = tfAttr(body, "member")
		case strings.Contains(key, "_iam_binding."):
			member = tfAttr(body, "members")
		default:
			continue
		}
		role := tfAttr(body, "role")
		grant := databaseGrant{member: member, forEach: tfAttr(body, "for_each"), role: role}
		carries := strings.Contains(role, "firebasedatabase")
		for id, perms := range custom {
			if !strings.HasSuffix(strings.Trim(role, `"`), "/roles/"+id) {
				continue
			}
			grant.perms = perms
			if slices.ContainsFunc(perms, func(p string) bool { return strings.HasPrefix(p, "firebasedatabase.") }) {
				carries = true
			}
		}
		if carries {
			out[key] = grant
		}
	}
	return out
}

// tfPermissions is a custom role block's permission list, in the order it is
// written. It reads the list rather than the block so a permission added to a
// role this walk already admits is read as the widening it is.
func tfPermissions(body string) []string {
	m := regexp.MustCompile(`(?s)\bpermissions\s*=\s*\[([^\]]*)\]`).FindStringSubmatch(body)
	if m == nil {
		return nil
	}
	var out []string
	for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, q[1])
	}
	return out
}

// TestNoJobAccountHoldsTheDatabase (D6, D194, D2118): every principal the
// Firebase root binds a database role to is a person the installation's policy
// names, the history job's account, the coordinator's account, or the
// workspace's account at its own read-only role. A run holds a Firebase ID
// token and is not an IAM identity at all, so a job's account here would be a
// grant nothing on this installation needs — and the front door's account is
// not among the four, because it queues a roadmap write rather than making one
// (D2124).
func TestNoJobAccountHoldsTheDatabase(t *testing.T) {
	allowed := map[string]bool{
		`"serviceAccount:${var.history_account}"`:           true,
		`"serviceAccount:${var.coordinator_account}"`:       true,
		`"serviceAccount:${var.workspace_service_account}"`: true,
	}
	// A grant spelled `member = each.value` binds whatever its own for_each
	// iterates, so the set is half the member: only these three locals are the
	// installation's people, and a grant iterating anything else — a
	// var.job_accounts, or a set a later edit adds — is not one of them. The
	// member expression alone cannot tell the two apart, which is why the walk
	// reads the for_each.
	//
	// local.readers is the people with the viewer list (RS4, roles.md §4):
	// the viewer's own grant of roles/firebasedatabase.viewer, which is the
	// read the role is named for and no write. It is a local of its own and
	// not the people widened, so the minter's grant, which is what would let
	// a viewer claim an identity, still iterates local.people alone.
	peopleLocals := map[string]bool{"local.people": true, "local.admins": true, "local.readers": true}
	members := databaseRoleMembers(t, "gcp/modules/firebase")
	if len(members) == 0 {
		t.Fatal("the Firebase module binds no database role: the walk is reading the wrong files")
	}
	for key, grant := range members {
		if allowed[grant.member] {
			continue
		}
		if grant.member == "each.value" && peopleLocals[grant.forEach] {
			continue
		}
		t.Errorf("%s: the Firebase root binds a database role to %s with for_each = %q, and the principals it may bind one to are the people, the history account, the coordinator's account and the workspace's", key, grant.member, grant.forEach)
	}

	// The `each.value` grants are the people, and the people are these five
	// member lists and nothing else: a job's or the front door's account
	// reaching a database role through a local would leave the member
	// expressions above unchanged.
	src := readDir(t, "gcp/modules/firebase")
	for _, want := range []struct{ re, why string }{
		{`(?m)^\s*people\s*=\s*toset\(concat\(var\.launchers,\s*var\.operators\)\)\s*$`,
			"local.people is the launchers and the operators, the two member lists internal/infra's CheckFirebaseMembers refuses a Fugaro account in"},
		{`(?m)^\s*admins\s*=\s*toset\(concat\(var\.admins,\s*var\.budget_admins\)\)\s*$`,
			"local.admins is the admins and the budget admins, for the same reason"},
		{`(?m)^\s*readers\s*=\s*setunion\(local\.people,\s*toset\(var\.viewers\),\s*local\.shared_accounts\)\s*$`,
			"local.readers is the people with the viewer list and the two shared accounts signed-in people act as, and nothing else"},
		{`(?m)^\s*shared_accounts\s*=\s*toset\(\[for a in \[var\.person_operator_account, var\.person_viewer_account\] : "serviceAccount:\$\{a\}" if a != ""\]\)\s*$`,
			"local.shared_accounts is the installation's two person accounts, each held to its name by its variable's validation"},
	} {
		if !regexp.MustCompile(want.re).MatchString(src) {
			t.Errorf("the Firebase module's members are not exactly what the grants assume: %s", want.why)
		}
	}
	if strings.Contains(src, MCPServerAccountID) {
		t.Errorf("the Firebase root's Terraform names %s, the front door's service account: an account it cannot name is one it cannot grant a role to", MCPServerAccountID)
	}
}

// TestFrontDoorHoldsNoDatabaseWrite (D922/H3, D2118, D2124, D2020 (a)): the
// front door's account is reachable from the network and is the identity that
// queues roadmap writes, so the only database role it holds anywhere in this
// tree is the get-only one O16b declares for its read of the orchestrator's
// node: the custom role tf.MCPStateReadRole, whose whole permission list is
// tf.MCPStateReadPermissions, because a Realtime Database grant has no
// path-level scope and the permission list is the only thing that decides what
// the grant reaches. A second database role on this account — the admin role
// the coordinator's account holds, the credentials service's custom role, which
// is the one other role in the installation with a write permission on the
// instance, or any role this tree grows later — fails here, and so does a
// permission added to the read role itself.
func TestFrontDoorHoldsNoDatabaseWrite(t *testing.T) {
	dirs := []string{"gcp/modules/firebase", "gcp/modules/installation", "gcp/roots/firebase", "gcp/roots/installation"}
	readRole := "/roles/" + tf.MCPStateReadRole
	// readGrants counts the grants the exception below admits, so the tree
	// cannot lose the front door's read — or acquire a second copy of it — with
	// this test still green.
	readGrants := 0
	boundSomewhere := false
	for _, dir := range dirs {
		for key, grant := range databaseRoleMembers(t, dir) {
			// The set as well as the member: `member = each.value` over a set
			// that names the front door is the same grant as naming it here.
			if !namesTheFrontDoor(grant.member) && !namesTheFrontDoor(grant.forEach) {
				continue
			}
			if strings.HasSuffix(strings.Trim(grant.role, `"`), readRole) && slices.Equal(grant.perms, tf.MCPStateReadPermissions) {
				readGrants++
				continue
			}
			t.Errorf("%s: %s binds %s with for_each = %q to %s (permissions %v): the front door holds no database role but the get-only %s (D2118, D922/H3, D2020 (a))", dir, key, grant.member, grant.forEach, grant.role, grant.perms, tf.MCPStateReadRole)
		}
		// The control that makes the emptiness above mean something: this walk
		// does see the front door where it is granted something, so a member it
		// cannot read is not what keeps the check green.
		for key, body := range tfResourceBlocks(t, dir) {
			if strings.Contains(key, "_iam_member.") && namesTheFrontDoor(tfAttr(body, "member")) {
				boundSomewhere = true
			}
		}
	}
	if !boundSomewhere {
		t.Error("no grant in this tree names the front door's account: the walk cannot see it, so it proves nothing about what it is bound to")
	}
	if readGrants != 1 {
		t.Errorf("the front door's read of the orchestrator is granted %d times in this tree, and it is exactly one grant of %s: %v on the front door's own account (O16b, D2020 (a))", readGrants, tf.MCPStateReadRole, tf.MCPStateReadPermissions)
	}
}

// namesTheFrontDoor reports whether a member expression is the front door's
// account: the module's own account resource, the variable that shapes it, or
// the account id the Go constant carries.
func namesTheFrontDoor(member string) bool {
	return strings.Contains(member, "mcp_server") || strings.Contains(member, MCPServerAccountID)
}

// A NEW Realtime Database instance goes where the mapping says (D3089), and
// the mapping is the product's table, not a rule of this file's: the
// installation's own region is the answer only for the three regions that are
// one of Google's three Realtime Database locations, and every other region
// gets the nearest of them. The value lands in the tfvars under the module's
// own variable name (TestFirebaseVarsPlan plans the root with it, and
// TestFirebaseMarksMatchModule holds the module to the input), which is what
// makes a first apply create the instance where the mapping would.
//
// An instance that already exists is not this: it keeps the location it was
// created in, which is the module's ignore_changes and discovery's import at
// the instance's own location (TestAnInstanceElsewhereIsAdopted,
// TestAnExistingInstanceKeepsItsOwnRegion).
func TestANewInstanceGoesWhereTheMappingSays(t *testing.T) {
	base := installationSpec(t)
	for _, c := range []struct{ region, want string }{
		{"us-east5", "us-central1"},      // the default US region: the mapping's us-central1
		{"us-west8", "us-central1"},      // any us-* region
		{"europe-west1", "europe-west1"}, // the one EU location, so the region itself
		{"europe-north1", "europe-west1"},
		{"europe-west2", "europe-west1"}, // London is in neither place and still lands here
		{"asia-southeast1", "asia-southeast1"},
		{"asia-northeast1", "asia-southeast1"},
	} {
		t.Run(c.region, func(t *testing.T) {
			inst := base
			inst.Region = c.region
			fs, err := Firebase(inst, FirebaseInputs{FP: "aurora-fp"})
			if err != nil {
				t.Fatal(err)
			}
			if fs.DatabaseRegion != c.want {
				t.Errorf("an installation in %s gets %q; want %q", c.region, fs.DatabaseRegion, c.want)
			}
			raw, err := FirebaseVars(fs)
			if err != nil {
				t.Fatal(err)
			}
			var vars struct {
				DatabaseRegion string `json:"database_region"`
			}
			if err := json.Unmarshal(raw, &vars); err != nil {
				t.Fatal(err)
			}
			if vars.DatabaseRegion != c.want {
				t.Errorf("the tfvars carry database_region %q; want %q", vars.DatabaseRegion, c.want)
			}
		})
	}
}
