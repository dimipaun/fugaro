package cli

//fugaro:labels init

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rigor"
)

const (
	newProj    = "fugaro-new-1234"
	billingAcc = "0123AB-4567CD-89EF01"
)

// resumedBudget is the amount the rerun below answers the budget question with
// (R8: a resumed creation is a creating run, and the question is asked on it
// like on any other), and resumedBudgetAmount is that answer as the run reads
// it — the one number the run's own line about an account-less budget prints.
const (
	resumedBudget       = "250"
	resumedBudgetAmount = 250
)

// The two patterns TestTheBillingListIsNarrow reads the tree with: the one
// call site that lists a caller's billing accounts, and the value entry that
// bounds it. They are written on the call and not on the callee's own name so
// that an aliased import is caught too.
var (
	billingListCallRE = regexp.MustCompile(`\.ListWithFallback\(`)
	// billingValueReadRE is the answer's own read (valueentry.go): since T7 the
	// billing answer is a value and not a confirmation, so the predicate that
	// keeps the list out of a session nobody can answer is the read's own
	// refusal, made in askBilling before the accounts are asked for.
	billingValueReadRE = regexp.MustCompile(`\breadValue\(`)
)

// projectRig is the init rig with the Firebase Management and Cloud
// Billing fakes, and a local config for a GCP project that does not exist
// yet.
type projectRig struct {
	*initRig
	fb   *gcpfake.FirebaseMgmt
	bill *gcpfake.Billing
}

func newProjectRig(t *testing.T) *projectRig {
	t.Helper()
	r := newInitRig(t)
	// A coding agent's session (this one, maybe) refuses typed confirmations.
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	adcQuota(t, "adc-quota-1")
	r.crm.PendingPolls = 1
	fb, bill := gcpfake.NewFirebaseMgmt(t), gcpfake.NewBilling(t)
	fb.UseCRM(r.crm)
	bill.UseCRM(r.crm)
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.ReplaceAll(string(b), initProject, newProj)
	cfg = strings.Replace(cfg, "no_auth: true }", "cloud_billing: "+bill.URL+"/, firebase_management: "+fb.URL+"/, no_auth: true }", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	old := infra.Wait
	infra.Wait.Interval = time.Millisecond
	t.Cleanup(func() { infra.Wait = old })
	oldSuffix := infra.Suffix
	infra.Suffix = func() string { return "ab12" }
	t.Cleanup(func() { infra.Suffix = oldSuffix })
	return &projectRig{initRig: r, fb: fb, bill: bill}
}

// adcQuota points the Application Default Credentials at a file in the test's
// own directory naming quota ("" names none), and clears the variable that
// would override it.
func adcQuota(t *testing.T, quota string) {
	t.Helper()
	t.Setenv("GOOGLE_CLOUD_QUOTA_PROJECT", "")
	body := `{"type":"authorized_user"}`
	if quota != "" {
		body = `{"type":"authorized_user","quota_project_id":"` + quota + `"}`
	}
	f := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", f)
}

// existing makes the project exist with Firebase, and billing as given: a
// project an earlier run of fugaro setup created, so it carries the creation
// label (infra.CreatedLabelKey) a rerun resumes it by.
func (r *projectRig) existing(billing bool) {
	r.foreign(billing)
	r.crm.SetLabels(newProj, map[string]string{infra.CreatedLabelKey: infra.CreatedLabelValue})
}

// foreign makes the project exist, readable, with Firebase and billing as
// given, and without an origin label: a project no run of fugaro setup has
// made Fugaro's yet. It holds nothing else of Fugaro's either, so a run adopts
// it (the owner's ruling of 2026-11-22); a caller that wants it refused gives
// it something of Fugaro's first (installed).
func (r *projectRig) foreign(billing bool) {
	r.crm.AddProject(newProj, 424242)
	r.gcs.AddProject(newProj, 424242)
	r.fb.AddFirebase(newProj)
	r.bill.SetBilling(newProj, billing)
}

// installed gives the project a runs bucket of its own: the installation every
// run of fugaro setup creates, so the project holds something of Fugaro's and
// is refused rather than adopted.
func (r *projectRig) installed() {
	r.gcs.AddBucket("fugaro-runs-"+newProj, 424242, map[string]string{"fugaro": "managed"})
}

// run is the converge with the flags and the stdin; terminal says whether
// stdin is a terminal.
func (r *projectRig) run(t *testing.T, terminal bool, stdin string, args ...string) (string, string, error) {
	t.Helper()
	if terminal {
		fakeTerminal(t)
	}
	return executeStdin(t, stdin, append([]string{"setup", "--gcp-project", newProj}, args...)...)
}

func (r *projectRig) nothingDone(t *testing.T, why string) {
	t.Helper()
	if n := len(r.crm.Creates()); n != 0 {
		t.Errorf("%s: %d project(s) created", why, n)
	}
	if n := len(r.fb.Adds()); n != 0 {
		t.Errorf("%s: Firebase added %d time(s)", why, n)
	}
	if n := len(r.bill.Links()); n != 0 {
		t.Errorf("%s: billing linked %d time(s)", why, n)
	}
}

func (r *projectRig) posts(t *testing.T) int {
	t.Helper()
	n := 0
	for _, s := range []*gcpfake.Server{r.crm.Server, r.fb.Server, r.bill.Server} {
		for _, q := range s.Requests() {
			if q.Method != "GET" {
				n++
			}
		}
	}
	return n
}

type projectJSON struct {
	Created string `json:"created_project"`
	Stages  []struct{ Name, State, Detail string }
	Left    []map[string]any `json:"left_for_you"`
}

func parseProjectJSON(t *testing.T, out string) projectJSON {
	t.Helper()
	var j projectJSON
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	return j
}

func (j projectJSON) state(name string) string {
	for _, s := range j.Stages {
		if s.Name == name {
			return s.State
		}
	}
	return ""
}

// The flag alone creates nothing, and --plan-only creates nothing; the
// creation is Typed in both doors, so a person at the terminal is the
// confirmation and nothing is typed under it (T7): exactly one project is
// created, Firebase is added to it, and billing stays the user's.
func TestCreateProjectNeedsFlagAndConfirm(t *testing.T) {
	r := newProjectRig(t)

	// No flag: the project stage is not even registered.
	// (The installation's own checks then find no such project.)
	_, _, err := r.run(t, true, "", "--plan-only")
	if err == nil || !strings.Contains(err.Error(), "reading project") {
		t.Errorf("err = %v", err)
	}
	r.nothingDone(t, "no --create-project")

	// The flag, with --plan-only: shows the plan and does nothing.
	out, _, err := r.run(t, true, "", "--create-project", "--plan-only")
	if err != nil && ExitCode(err) != ExitUserError {
		t.Fatal(err)
	}
	if !strings.Contains(out, "create project "+newProj) {
		t.Errorf("the plan does not say what it will create:\n%s", out)
	}
	r.nothingDone(t, "--plan-only")

	// The flag at a person's terminal: the creation goes on with nothing typed.
	_, _, _ = r.run(t, true, "", "--create-project", "--display-name", "Fugaro New")
	cs := r.crm.Creates()
	if len(cs) != 1 || cs[0].ID != newProj || cs[0].DisplayName != "Fugaro New" || cs[0].Parent != "" {
		t.Fatalf("creates = %+v: want exactly one, with no parent", cs)
	}
	if adds := r.fb.Adds(); len(adds) != 1 || adds[0] != newProj {
		t.Errorf("Firebase adds = %v", adds)
	}
	if len(r.bill.Links()) != 0 {
		t.Error("billing was linked without --link-billing")
	}
}

// Nothing but a person at a real terminal confirms the creation: --json, a pipe
// and a coding agent's session never do, whatever else is on stdin (T11,
// docs/no-prompt-policy — the flags that claimed to are gone).
func TestOnlyATerminalCreatesTheProject(t *testing.T) {
	cases := []struct {
		name     string
		terminal bool
		args     []string
		env      string
	}{
		{"--json at a terminal", true, []string{"--json"}, ""},
		{"a coding agent's session", true, nil, "CLAUDECODE"},
		{"piped stdin", false, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newProjectRig(t)
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			out, _, err := r.run(t, tc.terminal, newProj+"\n"+newProj+"\n", append([]string{"--create-project", "--link-billing", billingAcc}, tc.args...)...)
			r.nothingDone(t, tc.name)
			if err == nil {
				t.Errorf("exit 0 without creating the project:\n%s", out)
			}
			if p := r.posts(t); p != 0 {
				t.Errorf("%d write call(s) were sent", p)
			}
		})
	}

	// A person at the terminal is the confirmation, with nothing typed at the
	// name (T7): the flag's project is created and Firebase is added to it,
	// and billing stays for the flag that names it.
	r := newProjectRig(t)
	out, _, _ := r.run(t, true, "", "--create-project")
	if cs := r.crm.Creates(); len(cs) != 1 || cs[0].ID != newProj {
		t.Errorf("creates = %+v, want exactly one, %s\n%s", cs, newProj, out)
	}
	if adds := r.fb.Adds(); len(adds) != 1 || adds[0] != newProj {
		t.Errorf("Firebase adds = %v", adds)
	}
	if len(r.bill.Links()) != 0 {
		t.Error("billing was linked without --link-billing")
	}
}

func TestOnlyATerminalLinksBilling(t *testing.T) {
	for name, tc := range map[string]struct {
		terminal bool
		stdin    string
		args     []string
	}{
		"piped":                {false, billingAcc + "\n", nil},
		"--json at a terminal": {true, billingAcc + "\n", []string{"--json"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProjectRig(t)
			r.existing(false)
			_, _, _ = r.run(t, tc.terminal, tc.stdin, append([]string{"--create-project", "--link-billing", billingAcc}, tc.args...)...)
			r.nothingDone(t, name)
		})
	}

	// A person at the terminal: nothing is typed at the link and nothing is
	// read for it (T7), so the account named by the flag is the one linked —
	// including where the line on stdin is another account.
	r := newProjectRig(t)
	r.bill.AddAccount(billingAcc, true)
	out, _, _ := r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	if l := r.bill.Links(); len(l) != 1 || l[0] != (gcpfake.Link{Project: newProj, Account: billingAcc}) {
		t.Errorf("links = %v, want the flag's own account\n%s", l, out)
	}
}

// TestProjectAndBillingInConfirmationText: what each banner says before the
// step it stands for, on the run that reads it at a person's terminal. The
// line on stdin is what a person might type out of habit: nothing is read for
// either step any more (T7, docs/no-prompt-policy), so the banners are the
// whole of what the reader has and both steps go on.
func TestProjectAndBillingInConfirmationText(t *testing.T) {
	r := newProjectRig(t)
	t.Setenv("GOOGLE_CLOUD_QUOTA_PROJECT", "my-quota-proj")
	out, _, _ := r.run(t, true, "no\n", "--create-project", "--parent", "organizations/123456", "--display-name", "Fugaro New", "--link-billing", billingAcc)
	for _, want := range []string{newProj, "organizations/123456", "Fugaro New", "my-quota-proj", "permanent", "Billing is linked separately", "CREATES"} {
		if !strings.Contains(out, want) {
			t.Errorf("the creation's confirmation lacks %q:\n%s", want, out)
		}
	}
	if cs := r.crm.Creates(); len(cs) != 1 || cs[0].ID != newProj {
		t.Errorf("creates = %+v, want the project the banner named: nothing is typed under it\n%s", cs, out)
	}

	r = newProjectRig(t)
	r.existing(false)
	out, _, _ = r.run(t, true, "no\n", "--create-project", "--link-billing", billingAcc)
	for _, want := range []string{billingAcc, newProj, "LINKS", "charges"} {
		if !strings.Contains(out, want) {
			t.Errorf("billing's confirmation lacks %q:\n%s", want, out)
		}
	}
	// No parent says so; it is never guessed.
	r = newProjectRig(t)
	out, _, _ = r.run(t, true, "no\n", "--create-project")
	if !strings.Contains(out, "no parent") {
		t.Errorf("a create without --parent does not say it has none:\n%s", out)
	}
	if cs := r.crm.Creates(); len(cs) != 1 || cs[0].Parent != "" {
		t.Errorf("creates = %+v, want one with no parent", cs)
	}
}

// A project an earlier run of fugaro setup created and finished (Firebase and
// billing are there) is the resume with nothing left to do: no create, no
// Firebase, no link, whatever the flags.
func TestCreateResumesItsOwnProject(t *testing.T) {
	r := newProjectRig(t)
	r.existing(true)
	r.bill.AddAccount(billingAcc, true)
	out, _, _ := r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc, "--plan-only")
	r.nothingDone(t, "a resumed project (plan)")
	if row := planRowOf(out, "project"); !strings.HasPrefix(row, markDone+" done") || !strings.Contains(row, "exists") {
		t.Errorf("the project stage is not reported done with the project it found: %q\n%s", row, out)
	}
	// The row is one clause on the screen and the whole reason in the run's log
	// (report.Brief), and this row is cut before what billing is left as: a
	// plan-only run prints no step for the stage, so the log's copy of the row
	// is the only whole one there is.
	if log := newestLog(t, "setup"); !strings.Contains(log, "billing is already linked") {
		t.Errorf("the log does not hold the reason the row was cut at:\n%s", log)
	}
	_, _, _ = r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	r.nothingDone(t, "a resumed project")
}

// TestCreateRefusesAProjectThatHoldsSomethingOfFugaros: a project that
// already exists, that the caller can read, and that holds something of
// Fugaro's — here the runs bucket of an installation — is refused with the one
// line that says so, before anything is created, added, linked or applied,
// whatever billing it has, and in the plan as in the apply. Fugaro adopts only
// a project that holds nothing of Fugaro's (the owner's ruling of 2026-11-22),
// and a project holding nothing is TestSetupAdoptsAnExistingEmptyProject's.
func TestCreateRefusesAProjectThatHoldsSomethingOfFugaros(t *testing.T) {
	for _, tc := range []struct {
		name    string
		billing bool
		args    []string
	}{
		{"billing linked", true, nil},
		{"no billing, --link-billing", false, []string{"--link-billing", billingAcc}},
		{"--plan-only", false, []string{"--plan-only"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProjectRig(t)
			r.foreign(tc.billing)
			r.installed()
			r.bill.AddAccount(billingAcc, true)
			out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n", append([]string{"--create-project"}, tc.args...)...)
			if ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d (%v), want a user error\n%s", ExitCode(err), err, out)
			}
			if want := newProj + " already exists and holds something of Fugaro's"; !strings.Contains(out+errString(err), want) {
				t.Errorf("the refusal does not say %q:\n%s\n%v", want, out, err)
			}
			r.nothingDone(t, "an existing project holding something of Fugaro's")
			if got := r.crm.Labels(newProj)[infra.CreatedLabelKey]; got != "" {
				t.Errorf("the refused project was labelled %s=%s", infra.CreatedLabelKey, got)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("an installation was applied into a project holding something of Fugaro's: %q", r.calls(t))
			}
		})
	}
}

// TestCreatedProjectCarriesTheCreationLabel: the label a rerun resumes by is
// on the project from its creation — sent in the create request itself, so no
// window exists in which the project is there and unlabelled.
func TestCreatedProjectCarriesTheCreationLabel(t *testing.T) {
	r := newProjectRig(t)
	_, _, _ = r.run(t, true, newProj+"\n", "--create-project")
	cs := r.crm.Creates()
	if len(cs) != 1 || cs[0].Labels[infra.CreatedLabelKey] != infra.CreatedLabelValue {
		t.Fatalf("creates = %+v, want one carrying %s=%s", cs, infra.CreatedLabelKey, infra.CreatedLabelValue)
	}
}

// An interrupted run: the project an earlier run created exists without
// Firebase; the rerun adds Firebase behind a typed ID, and never creates a
// second project.
func TestCreateRerunAddsFirebaseOnly(t *testing.T) {
	r := newProjectRig(t)
	r.crm.AddProject(newProj, 424242)
	r.crm.SetLabels(newProj, map[string]string{infra.CreatedLabelKey: infra.CreatedLabelValue})
	r.gcs.AddProject(newProj, 424242)
	r.bill.SetBilling(newProj, true)
	_, _, _ = r.run(t, true, newProj+"\n", "--create-project")
	if len(r.crm.Creates()) != 0 || len(r.fb.Adds()) != 1 {
		t.Errorf("creates %d, adds %v", len(r.crm.Creates()), r.fb.Adds())
	}
}

func TestCreateRefusesForeignExisting(t *testing.T) {
	r := newProjectRig(t)
	r.crm.AddForeign(newProj)
	out, _, err := r.run(t, true, newProj+"\n", "--create-project", "--link-billing", billingAcc)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Errorf("err = %v (exit %d), want a user error", err, ExitCode(err))
	}
	if len(r.fb.Adds()) != 0 || len(r.bill.Links()) != 0 || len(r.crm.Creates()) != 0 {
		t.Errorf("something was done for an ID someone else holds: adds %v links %v", r.fb.Adds(), r.bill.Links())
	}
	if !strings.Contains(out+errString(err), "another project") {
		t.Errorf("the refusal does not say the ID is taken:\n%s\n%v", out, err)
	}

	// A project pending deletion is refused, nothing done.
	r = newProjectRig(t)
	r.existing(true)
	r.crm.SetLifecycle(newProj, "DELETE_REQUESTED")
	out, _, err = r.run(t, true, newProj+"\n", "--create-project")
	if err == nil || !strings.Contains(out+errString(err), "DELETE_REQUESTED") || !strings.Contains(out, "undelete") {
		t.Errorf("a project pending deletion: err %v\n%s", err, out)
	}
	r.nothingDone(t, "a project pending deletion")
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestIDCollisionSuggestsAlternative(t *testing.T) {
	r := newProjectRig(t)
	r.crm.AddForeign(newProj)
	out, _, err := r.run(t, true, newProj+"\n", "--create-project")
	if err == nil || !strings.Contains(out, "such as "+newProj+"-ab12") {
		t.Errorf("no suggestion: err %v\n%s", err, out)
	}
	if got := infra.SuggestProjectID("abcdefghij-abcdefghij-abcdefg"); len(got) > 30 || !infra.ValidProjectID(got) {
		t.Errorf("suggestion %q for a long ID is not a valid ID", got)
	}
}

// Without --link-billing the stage creates the project, links nothing, lists
// nothing itself — the wizard's billing question (W4.3) is the one place in a
// run that lists the caller's accounts, and this stage never asks for one —
// and leaves the one gcloud line, exiting 1.
func TestBillingGuidedByDefault(t *testing.T) {
	r := newProjectRig(t)
	out, _, err := r.run(t, true, newProj+"\n", "--create-project")
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d (%v), want 1: billing is the user's to do", ExitCode(err), err)
	}
	if len(r.crm.Creates()) != 1 || len(r.bill.Links()) != 0 {
		t.Fatalf("creates %d links %v", len(r.crm.Creates()), r.bill.Links())
	}
	want := "gcloud billing projects link " + newProj + " --billing-account=<billing-account-id>"
	if !strings.Contains(out, want) {
		t.Errorf("the guided command is missing:\n%s", out)
	}
	for _, q := range r.bill.Requests() {
		if !strings.HasSuffix(q.Path, "/billingInfo") || q.Method != "GET" {
			t.Errorf("billing call %s %s: the project stage reads only the project's own billing, never the accounts (the wizard's billing question is the one place a run lists them, W4.3)", q.Method, q.Path)
		}
	}
	// A rerun with the project there reads, changes nothing, and says the same.
	before := r.posts(t)
	out, _, err = r.run(t, true, "", "--create-project")
	if ExitCode(err) != ExitUserError || !strings.Contains(out, want) || r.posts(t) != before {
		t.Errorf("rerun: exit %d, writes %d -> %d\n%s", ExitCode(err), before, r.posts(t), out)
	}
}

func TestBillingGuidedJSON(t *testing.T) {
	r := newProjectRig(t)
	r.existing(false)
	out, _, err := r.run(t, false, "", "--create-project", "--json")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d (%v)", ExitCode(err), err)
	}
	j := parseProjectJSON(t, out)
	if len(j.Left) != 1 {
		t.Fatalf("%+v", j)
	}
	text, _ := j.Left[0]["text"].(string)
	cmds, _ := j.Left[0]["commands"].([]any)
	if len(j.Left) != 1 || j.state("project") != "billing-pending" || !strings.Contains(text, "whoever administers billing") ||
		len(cmds) != 2 || cmds[0] != "gcloud billing projects link "+newProj+" --billing-account=<billing-account-id>" {
		t.Errorf("%+v", j)
	}
	r.nothingDone(t, "a guided billing")
}

// Linking billing needs both flags; --link-billing alone is refused before
// any call, as is a malformed ID, account, parent or name.
func TestProjectFlagsRefusedBeforeAnyCall(t *testing.T) {
	for name, args := range map[string][]string{
		"--link-billing alone":   {"--link-billing", billingAcc},
		"--parent alone":         {"--parent", "organizations/1"},
		"a lowercase account":    {"--create-project", "--link-billing", strings.ToLower(billingAcc)},
		"a bad parent":           {"--create-project", "--parent", "projects/1"},
		"an account's full name": {"--create-project", "--link-billing", "billingAccounts/" + billingAcc},
		"a bad display name":     {"--create-project", "--display-name", "x"},
		"--forget":               {"--create-project", "--forget"},
		"--config-only":          {"--create-project", "--config-only"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProjectRig(t)
			_, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n", args...)
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d (%v)", ExitCode(err), err)
			}
			r.nothingDone(t, name)
			if n := len(r.crm.Requests()) + len(r.fb.Requests()) + len(r.bill.Requests()); n != 0 {
				t.Errorf("%d call(s) sent before the refusal", n)
			}
		})
	}
	// The project's ID: validated, and never taken from anywhere but the flag.
	for _, id := range []string{"abc", "Upper-case-id", "1starts-digit", "ends-with-hyphen-", "has_underscore", "this-id-is-way-too-long-for-gcp-1", "my-google-project", "has-ssl-in-it"} {
		r := newProjectRig(t)
		_, _, err := executeStdin(t, id+"\n", "setup", "--create-project", "--gcp-project", id)
		if ExitCode(err) != ExitUserError {
			t.Errorf("%q: exit %d (%v)", id, ExitCode(err), err)
		}
		r.nothingDone(t, id)
	}
	r := newProjectRig(t)
	if _, _, err := executeStdin(t, "", "setup", "--create-project"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--gcp-project") {
		t.Errorf("--create-project without --gcp-project: %v", err)
	}
	if _, _, err := executeStdin(t, "", "setup", "--repo", "--create-project", "--gcp-project", newProj); ExitCode(err) != ExitUserError {
		t.Errorf("--repo with --create-project: %v", err)
	}
	r.nothingDone(t, "flag refusals")
}

// A refusal's text is the service's, verbatim, with the likely cause — and,
// since the owner's ruling of 2026-10-23, under the one helpful line that says
// what to ask the organization for (refusedCreate, refusedLink). The line
// leads, so a reader who stops at the first line still knows what to do; the
// service's own words are still there under it, which is what this test has
// always pinned.
func TestOrgPolicyErrorVerbatim(t *testing.T) {
	r := newProjectRig(t)
	stubSelfCommand(t)
	const msg = "Constraint constraints/gcp.restrictProjectCreation violated for the organization"
	r.crm.FailCreates(403, "PERMISSION_DENIED", msg)
	_, _, err := r.run(t, true, newProj+"\n", "--create-project")
	if err == nil || !strings.Contains(err.Error(), msg) || !strings.Contains(err.Error(), "organization policy") {
		t.Errorf("err = %v: want the service's text and the likely cause", err)
	}
	if !strings.HasPrefix(err.Error(), "Fugaro could not create the project "+newProj+":") {
		t.Errorf("err = %v: want the helpful line first", err)
	}
	if len(r.fb.Adds()) != 0 {
		t.Error("Firebase was added after a refused creation")
	}

	// Billing refusals too: the text is the service's, with the likely cause,
	// printed above the pause's block (a refused link pauses setup, exit 1),
	// whose first line is the helpful one.
	r = newProjectRig(t)
	stubSelfCommand(t)
	r.existing(false)
	r.bill.FailLinks(403, "PERMISSION_DENIED", "The caller does not have permission to link")
	out, errOut, err := r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	all := refusalText(out, errOut, err)
	if ExitCode(err) != ExitUserError || !strings.Contains(all, "The caller does not have permission to link") || !strings.Contains(all, "billing.resourceAssociations.create") {
		t.Errorf("exit %d, err %v:\n%s", ExitCode(err), err, all)
	}
	if !strings.Contains(all, "Fugaro could not link billing account "+billingAcc+" to project "+newProj+":") {
		t.Errorf("the pause does not carry the helpful line:\n%s", all)
	}
}

// stubSelfCommand makes selfCommand answer "fugaro", so a test can assert the
// whole of a message that names the binary and the door (refusedLink).
func stubSelfCommand(t *testing.T) {
	t.Helper()
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
}

// stageLine is what the loop keeps of a failure for the stage's own result:
// the first line of it (initflow's oneLine, loop.go, which cuts at the first
// newline), so a test can assert what a reader of the result sees without
// reaching into the loop for it.
func stageLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// The owner's ruling of 2026-10-23: a person who is not allowed to create the
// project gets one plain line naming what to ask the organization for, the
// service's own text under it, and the run stops with exit 1 — not a raw API
// error. A bare permission refusal and an organization-policy constraint are
// the same line: from where the reader stands they are the same problem, and
// the fix (a role, or someone else creating the project) is the same one.
func TestRefusedProjectCreationIsOneHelpfulLine(t *testing.T) {
	const want = "Fugaro could not create the project " + newProj + ": your Google account is not allowed to create projects in your organization. " +
		"Ask your organization's admin (IT) for the Project Creator role on the organization or a folder. If they create the project for you instead, rerun this command with the same --gcp-project: fugaro setup adopts a project that already exists and holds nothing of Fugaro's. " +
		"See docs/gcp-setup.md#not-an-owner."
	// The three shapes the same refusal takes: a 403, a 400 whose own text says
	// what it is (the only thing that can tell a refusal from the other 400s
	// these APIs answer with -- infra's refusalWords), and a constraint. Each
	// has to reach the line; the 400 is the one the word list is for.
	for name, c := range map[string]struct {
		code   int
		status string
		msg    string
	}{
		"a bare permission refusal":  {403, "PERMISSION_DENIED", "The caller does not have permission"},
		"an organization policy":     {403, "PERMISSION_DENIED", "Constraint constraints/gcp.resourceLocations violated for the organization"},
		"the role named in the text": {403, "PERMISSION_DENIED", "Caller is not a project creator on the organization"},
		"a 400 that names a permission": {400, "FAILED_PRECONDITION",
			"The caller does not have permission to create projects"},
		"a 400 that names a constraint": {400, "FAILED_PRECONDITION",
			"Constraint constraints/gcp.resourceLocations violated for the organization"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProjectRig(t)
			stubSelfCommand(t)
			r.crm.FailCreates(c.code, c.status, c.msg)
			_, _, err := r.run(t, true, newProj+"\n", "--create-project")
			if err == nil {
				t.Fatal("a refused creation exited 0")
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d (%v), want 1: a refusal is the reader's to act on, not a remote failure", ExitCode(err), err)
			}
			if !strings.HasPrefix(err.Error(), want+"\n") {
				t.Errorf("err = %q,\nwant the helpful line %q, then the service's text under it", err.Error(), want)
			}
			if strings.Count(err.Error(), "\n") != 1 || !strings.Contains(err.Error(), c.msg) {
				t.Errorf("err = %q: want the service's own text as the one line under the helpful one", err.Error())
			}
			// The stage's result carries the helpful line alone: the loop keeps
			// the first line of a failure for the stage (initflow's oneLine,
			// loop.go), so what a reader of the result sees is the line, never
			// the API's words and never a stack trace.
			if got := stageLine(err.Error()); got != want {
				t.Errorf("the stage's one line = %q, want %q", got, want)
			}
			r.nothingDone(t, "a refused creation")
		})
	}
}

// The same refusal can arrive asynchronously: the create is accepted and the
// operation completes with an error (an organization policy, say). It is the
// same case and gets the same line; a quota that comes back this way is not,
// and keeps its own message and exit code.
func TestRefusedCreationArrivingOnTheOperation(t *testing.T) {
	const want = "Fugaro could not create the project " + newProj + ": your Google account is not allowed to create projects in your organization. " +
		"Ask your organization's admin (IT) for the Project Creator role on the organization or a folder. If they create the project for you instead, rerun this command with the same --gcp-project: fugaro setup adopts a project that already exists and holds nothing of Fugaro's. " +
		"See docs/gcp-setup.md#not-an-owner."

	// PERMISSION_DENIED and FAILED_PRECONDITION are the two codes a refusal
	// arrives under (infra's refusedOperation); the second is how an
	// organization policy answers, and its message is what says so.
	for name, c := range map[string]struct {
		code int64
		msg  string
	}{
		"permission denied": {7, "The caller does not have permission"},
		"a constraint":      {9, "Constraint constraints/gcp.resourceLocations violated for the organization"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProjectRig(t)
			stubSelfCommand(t)
			r.crm.FailOperation(c.code, c.msg)
			_, _, err := r.run(t, true, newProj+"\n", "--create-project")
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d (%v), want 1", ExitCode(err), err)
			}
			if !strings.HasPrefix(err.Error(), want+"\n") {
				t.Errorf("err = %q,\nwant the helpful line %q first", err.Error(), want)
			}
			if !strings.Contains(err.Error(), c.msg) {
				t.Errorf("err = %q: the service's own text is gone", err.Error())
			}
			if got := stageLine(err.Error()); got != want {
				t.Errorf("the stage's one line = %q, want %q", got, want)
			}
			// The project the create recorded does not exist: the operation
			// ended in an error, and the real API leaves nothing behind.
			if r.crm.Has(newProj) {
				t.Error("the project exists after an operation that ended in an error")
			}
			r.nothingDone(t, "a refused creation")
		})
	}

	t.Run("a quota", func(t *testing.T) {
		r := newProjectRig(t)
		r.crm.FailOperation(8, "Project quota exceeded")
		_, _, err := r.run(t, true, newProj+"\n", "--create-project")
		if err == nil || ExitCode(err) != ExitRemoteError {
			t.Fatalf("exit %d (%v), want 2: a quota keeps the exit code it had", ExitCode(err), err)
		}
		if strings.Contains(err.Error(), "Fugaro could not") {
			t.Errorf("err = %q: a quota is not a missing role", err.Error())
		}
		if r.crm.Has(newProj) {
			t.Error("the project exists after an operation that ended in an error")
		}
	})
}

// The billing half: a refused link is a pause, not a failure (the owner's
// ruling of 2026-10-23). The service's own text is printed, and the run ends
// with the block for whoever administers billing: why the link was refused
// (both roles, since the 403 names neither, and the two non-role causes), the
// link line for the real project with the account's id to supply, and the
// rerun. The exit code is the left-for-you one, 1.
func TestRefusedBillingLinkPausesWithTheBlock(t *testing.T) {
	r := newProjectRig(t)
	stubSelfCommand(t)
	r.existing(false)
	r.bill.FailLinks(403, "PERMISSION_DENIED", "The caller does not have permission")
	out, errOut, err := r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	all := refusalText(out, errOut, err)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d (%v), want 1\n%s", ExitCode(err), err, all)
	}
	for _, want := range []string{
		"Fugaro could not link billing account " + billingAcc + " to project " + newProj + ": your account is missing a role the link needs (Billing Account User on the account, and Owner or Project Billing Manager on the project)",
		"The caller does not have permission",
		markLeft + " " + initflow.DisplayName(initflow.Project) + ": billing pending",
		"whoever administers billing in your organization",
		"gcloud billing projects link " + newProj + " --billing-account=<billing-account-id>",
		"fugaro setup --name " + initProjectName + " --gcp-project " + newProj,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the paused run does not say %q:\n%s", want, all)
		}
	}
	if n := r.bill.Attempts(); n != 1 {
		t.Errorf("%d write(s) attempted, want 1 (the link that was refused)", n)
	}
	r.nothingDone(t, "a refused link")
}

// The two cases the ruling leaves alone. A quota and a failure nothing
// recognises keep the message they always had: no helpful line is invented for
// them, their text is not swallowed, and their exit code does not change. A
// closed billing account is the third: it is a 400, not a missing role, and a
// helpful line about Billing Account User would be false of it.
func TestProjectQuotaAndUnknownFailuresKeepTheirOwnMessages(t *testing.T) {
	t.Run("a quota", func(t *testing.T) {
		r := newProjectRig(t)
		r.crm.FailCreates(429, "RESOURCE_EXHAUSTED", "Project quota exceeded")
		_, _, err := r.run(t, true, newProj+"\n", "--create-project")
		if err == nil || ExitCode(err) != ExitRemoteError {
			t.Fatalf("exit %d (%v), want 2: a quota keeps the exit code it had", ExitCode(err), err)
		}
		if !strings.Contains(err.Error(), "Project quota exceeded") || strings.Contains(err.Error(), "Fugaro could not") {
			t.Errorf("err = %q: a quota keeps its own message", err.Error())
		}
	})

	// The 400 guard (infra's refusalWords): a message that names a quota is
	// not a refusal even when it also holds a refusal word, so the word in it
	// is what the guard is for.
	t.Run("a 400 that names a quota", func(t *testing.T) {
		r := newProjectRig(t)
		const msg = "Project quota exceeded: you do not have permission to create more projects until the quota is raised"
		r.crm.FailCreates(400, "FAILED_PRECONDITION", msg)
		_, _, err := r.run(t, true, newProj+"\n", "--create-project")
		if err == nil || ExitCode(err) != ExitRemoteError {
			t.Fatalf("exit %d (%v), want 2: a quota keeps the exit code it had", ExitCode(err), err)
		}
		if !strings.Contains(err.Error(), msg) || strings.Contains(err.Error(), "Fugaro could not") {
			t.Errorf("err = %q: a quota keeps its own message", err.Error())
		}
	})

	// The operation guard (infra's refusedOperation): a FAILED_PRECONDITION
	// is a refusal only when its message reads like one.
	t.Run("an operation's FAILED_PRECONDITION that is not a refusal", func(t *testing.T) {
		r := newProjectRig(t)
		const msg = "Precondition check failed: the parent resource is being deleted"
		r.crm.FailOperation(9, msg)
		_, _, err := r.run(t, true, newProj+"\n", "--create-project")
		if err == nil || ExitCode(err) != ExitRemoteError {
			t.Fatalf("exit %d (%v), want 2", ExitCode(err), err)
		}
		if !strings.Contains(err.Error(), msg) || strings.Contains(err.Error(), "Fugaro could not") {
			t.Errorf("err = %q: a failed precondition that is not a refusal keeps its own message", err.Error())
		}
	})

	t.Run("an unrecognised failure", func(t *testing.T) {
		r := newProjectRig(t)
		r.crm.FailCreates(500, "INTERNAL", "the backend went away")
		_, _, err := r.run(t, true, newProj+"\n", "--create-project")
		if err == nil || ExitCode(err) != ExitRemoteError {
			t.Fatalf("exit %d (%v), want 2", ExitCode(err), err)
		}
		if !strings.HasPrefix(err.Error(), "creating project "+newProj+": ") || !strings.Contains(err.Error(), "the backend went away") {
			t.Errorf("err = %q: an unrecognised failure is unchanged", err.Error())
		}
		if strings.Contains(err.Error(), "Fugaro could not") || strings.Contains(err.Error(), "\n") {
			t.Errorf("err = %q: nothing was prepended to it", err.Error())
		}
	})

	t.Run("a closed billing account", func(t *testing.T) {
		r := newProjectRig(t)
		r.existing(false)
		r.bill.AddAccount(billingAcc, false)
		_, _, err := r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
		if err == nil || !strings.Contains(err.Error(), "closed") {
			t.Fatalf("err = %v: want the service's own text about the closed account", err)
		}
		if strings.Contains(err.Error(), "Fugaro could not link billing account") {
			t.Errorf("err = %q: a closed account is not a missing role, and must not be told it is", err.Error())
		}
	})
}

// The project is read by its ID alone: the gcloud default project (and the
// environment's) is never used, in a call or as the ID.
func TestNeverUsesGcloudDefaultProject(t *testing.T) {
	r := newProjectRig(t)
	const dflt = "their-default-9999"
	if _, _, err := executeStdin(t, dflt+"\n", "setup", "--create-project"); ExitCode(err) != ExitUserError {
		t.Errorf("without --gcp-project: exit %d (%v)", ExitCode(err), err)
	}
	// The environment's default (gcloud's, Terraform's, Google's) does not
	// stand in for the flag, and does not redirect a call: the environment
	// check refuses it before any stage runs.
	for _, k := range []string{"CLOUDSDK_CORE_PROJECT", "GOOGLE_CLOUD_PROJECT", "GOOGLE_PROJECT"} {
		t.Setenv(k, dflt)
		_, _, _ = r.run(t, true, newProj+"\n", "--create-project")
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	r.nothingDone(t, "a default project in the environment")
	_, _, _ = r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	for _, s := range []*gcpfake.Server{r.crm.Server, r.fb.Server, r.bill.Server} {
		for _, q := range s.Requests() {
			if strings.Contains(q.Path+q.Query+string(q.Body), dflt) {
				t.Errorf("a call names the default project: %s %s", q.Method, q.Path)
			}
		}
	}
	if cs := r.crm.Creates(); len(cs) != 1 || cs[0].ID != newProj {
		t.Errorf("creates = %+v", cs)
	}
}

// A run that applies the stage twice creates one project.
func TestOneProjectPerRun(t *testing.T) {
	r := newProjectRig(t)
	_, _, _ = r.run(t, true, newProj+"\n"+newProj+"\n", "--create-project")
	_, _, _ = r.run(t, true, newProj+"\n"+newProj+"\n", "--create-project")
	if n := len(r.crm.Creates()); n != 1 {
		t.Errorf("%d creates over two runs: the second adopts", n)
	}
	// The stage itself refuses a second Apply.
	e := &projectStage{started: true}
	if _, err := e.Apply(t.Context(), initflowEnv()); err == nil || !strings.Contains(err.Error(), "at most one project") {
		t.Errorf("a second Apply: %v", err)
	}
}

func initflowEnv() initflow.Env { return initflow.Env{Interactive: true} }

// Billing is never replaced: an unreadable state or a link that is only
// disabled is guided, never written; a project this run created is linked.
func TestRelinkNeverHappens(t *testing.T) {
	r := newProjectRig(t)
	r.existing(false)
	r.bill.HideBilling(newProj)
	out, _, err := r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	r.nothingDone(t, "unreadable billing")
	if n := r.bill.Attempts(); n != 0 {
		t.Errorf("unreadable billing: %d write(s) attempted", n)
	}
	// The stage's line is one clause of its reason and the log the whole of it
	// (report.Brief): the read that failed, and the line that links.
	whole := out + namedLog(t, out)
	if ExitCode(err) != ExitUserError || !strings.Contains(whole, "cannot be read") || !strings.Contains(whole, "gcloud billing projects link") {
		t.Errorf("exit %d\n%s", ExitCode(err), whole)
	}

	r = newProjectRig(t)
	r.existing(false)
	r.bill.SetSuspended(newProj, "AAAAAA-BBBBBB-CCCCCC")
	out, _, err = r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	r.nothingDone(t, "a suspended link")
	if n := r.bill.Attempts(); n != 0 {
		t.Errorf("a suspended link: %d write(s) attempted", n)
	}
	whole = out + namedLog(t, out)
	if ExitCode(err) != ExitUserError || !strings.Contains(whole, "never replaces an existing link") {
		t.Errorf("exit %d\n%s", ExitCode(err), whole)
	}

	r = newProjectRig(t)
	r.bill.AddAccount(billingAcc, true)
	_, _, _ = r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	if len(r.bill.Links()) != 1 {
		t.Errorf("a project created by this run was not linked: %v", r.bill.Links())
	}
}

// A project an earlier run created and did not finish is resumed with every
// change said to be to that project, each behind its own banner — and nothing
// is typed under either of them (T7, docs/no-prompt-policy), so a person at
// their terminal reads the two and both steps go on.
func TestResumedProjectBannersSayResuming(t *testing.T) {
	r := newProjectRig(t)
	r.crm.AddProject(newProj, 424242)
	r.crm.SetLabels(newProj, map[string]string{infra.CreatedLabelKey: infra.CreatedLabelValue})
	r.gcs.AddProject(newProj, 424242)
	r.bill.SetBilling(newProj, false)
	out, _, _ := r.run(t, true, "", "--create-project", "--link-billing", billingAcc, "--plan-only")
	if !strings.Contains(out, "resuming project "+newProj) {
		t.Errorf("the plan does not say the project is resumed:\n%s", out)
	}
	r.nothingDone(t, "the plan")

	// Nothing on stdin: the two banners are the whole of it, and the resume
	// runs to both of its changes.
	out, _, _ = r.run(t, true, "", "--create-project", "--link-billing", billingAcc)
	if n := strings.Count(out, "⚠ CONFIRM: resuming project"); n != 2 {
		t.Errorf("%d confirmations say existing, want 2 (Firebase, billing):\n%s", n, out)
	}
	if len(r.crm.Creates()) != 0 || len(r.fb.Adds()) != 1 || len(r.bill.Links()) != 1 {
		t.Errorf("adds %v links %v, want the resume's two changes and no create", r.fb.Adds(), r.bill.Links())
	}
}

// A create that times out says what to wait for, and a taken ID's text
// first asks whether an earlier run created it.
func TestCreatedButNotReadableSaysWait(t *testing.T) {
	r := newProjectRig(t)
	r.crm.PropagationReads = 1000
	out, _, err := r.run(t, true, newProj+"\n", "--create-project")
	if err == nil || !strings.Contains(out, "operation operations/cp.") || !strings.Contains(out, "wait a few minutes and rerun with the same ID") {
		t.Errorf("err %v\n%s", err, out)
	}
	if strings.Contains(out, "such as") {
		t.Errorf("a new ID is suggested for a project this run created:\n%s", out)
	}

	r = newProjectRig(t)
	r.crm.AddForeign(newProj)
	out, _, _ = r.run(t, true, newProj+"\n", "--create-project")
	if !strings.Contains(out, "created "+newProj+" a moment ago") {
		t.Errorf("taken ID text:\n%s", out)
	}
}

func TestCredentialNoteInBanner(t *testing.T) {
	var key, quotaEnv string
	write := func(t *testing.T, body string) {
		t.Helper()
		key = t.TempDir() + "/key.json"
		if err := os.WriteFile(key, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	banner := func(t *testing.T) string {
		r := newProjectRig(t)
		// The rig points the credentials at its own file; the case's wins.
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", key)
		t.Setenv("GOOGLE_CLOUD_QUOTA_PROJECT", quotaEnv)
		out, _, _ := r.run(t, true, "no\n", "--create-project")
		return out
	}
	r := newProjectRig(t)
	_ = r
	t.Run("service account", func(t *testing.T) {
		write(t, `{"type":"service_account","private_key":"SECRETKEY","quota_project_id":"qp-1"}`)
		out := banner(t)
		if !strings.Contains(out, "SERVICE ACCOUNT") || strings.Contains(out, "SECRETKEY") || strings.Contains(out, "key.json") || !strings.Contains(out, "quota project qp-1") {
			t.Errorf("%s", out)
		}
	})
	t.Run("user", func(t *testing.T) {
		write(t, `{"type":"authorized_user","quota_project_id":"qp-2"}`)
		if out := banner(t); !strings.Contains(out, "as you (your own user credentials") || !strings.Contains(out, "quota project qp-2") {
			t.Errorf("%s", out)
		}
	})
	t.Run("no quota project", func(t *testing.T) {
		write(t, `{"type":"authorized_user"}`)
		if out := banner(t); !strings.Contains(out, "set-quota-project") {
			t.Errorf("%s", out)
		}
	})
	t.Run("environment's quota is sanitized", func(t *testing.T) {
		quotaEnv = "bad\x1b[31m;proj"
		out := banner(t)
		if strings.Contains(out, "\x1b") || !strings.Contains(out, "quota project bad??31m?proj") {
			t.Errorf("%q", out)
		}
	})
}

// The stage's ID is the flag's and nothing else: an engine whose config
// holds another project (a default from anywhere) still reads and creates
// only the flag's.
func TestStageIDIsTheFlagAlone(t *testing.T) {
	r := newProjectRig(t)
	e := &initEngine{r: &initRun{o: &initOptions{createProject: true, cloud: cloudOptions{gcpProject: newProj}}},
		lc: &localcfg.Config{GCPProject: "their-default-9999"}}
	e.lc.Endpoints = localcfg.Endpoints{ResourceManager: r.crm.URL + "/", FirebaseManagement: r.fb.URL + "/", CloudBilling: r.bill.URL + "/", NoAuth: true}
	s := newProjectStage(e)
	if _, err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, sv := range []*gcpfake.Server{r.crm.Server, r.fb.Server, r.bill.Server} {
		for _, q := range sv.Requests() {
			if strings.Contains(q.Path, "their-default") {
				t.Errorf("a call names the other project: %s", q.Path)
			}
		}
	}
	if s.id != newProj {
		t.Errorf("id %q", s.id)
	}
}

// A project this run created is still linked when its billing cannot be
// read right after creation: the write is attempted (here refused by the
// fake's 403, which is the error shown).
func TestCreatedHereUnreadableBillingStillAttempted(t *testing.T) {
	r := newProjectRig(t)
	r.bill.HideBilling(newProj)
	_, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	if err == nil || r.bill.Attempts() != 1 {
		t.Errorf("err %v, attempts %d: the link should be attempted once", err, r.bill.Attempts())
	}
}

// Billing becomes linked between the decision and the write: the write is not
// sent. Nothing is read at the confirmation any more (T7), so there is no
// moment left between the two for a test to take by hand: the flip happens on
// the fake's own answer to the plan's read of the project's billing info
// (gcpfake.Billing.AfterBillingReads), and infra.LinkBilling's own read, taken
// one corner before the write, is what finds the link that appeared in between
// and refuses to replace it (ProjectLinkGuard). The run reads the link back
// after that and records it, so what it refuses to do is visible in its own
// line.
func TestBillingLinkedWhileTheRunDecidesIsNotReplaced(t *testing.T) {
	r := newProjectRig(t)
	r.existing(false)
	fakeTerminal(t)
	r.bill.AfterBillingReads(1, func() { r.bill.SetBilling(newProj, true) })
	out, _, err := r.run(t, true, "", "--create-project", "--link-billing", billingAcc)
	if n := r.bill.Attempts(); n != 0 {
		t.Errorf("%d write(s) attempted\n%s", n, out)
	}
	// The stage's reason is one clause on the screen and the whole of it in the
	// log (report.Brief), and this clause is not the first: it is the log the
	// line the run names that keeps it.
	if whole := out + namedLog(t, out); !strings.Contains(whole, "never changes an existing link") {
		t.Errorf("the run does not report the link it found between the two reads (%v)\n%s", err, whole)
	}
}

// The project stage's "nothing further was done" refusal tells the reader which
// door to rerun, and the two doors are not interchangeable: `fugaro setup`
// creates, `fugaro update` re-converges. The reader who typed the wrong name is
// exactly the one who cannot tell them apart, so a run reached through update
// must not be sent back to setup by the line that says nothing was done (task
// W2.1).
func TestTheDeclinedProjectPromptNamesTheDoorTheReaderIsAt(t *testing.T) {
	for _, door := range []string{"setup", "update"} {
		s := &projectStage{e: &initEngine{r: &initRun{o: &initOptions{door: door}}}}
		var ny *initflow.NeedsYouError
		if err := s.declined("the project's ID"); !asNeedsYou(err, &ny) {
			t.Fatalf("%s: %v", door, err)
		}
		if !strings.Contains(ny.Left.Text, "rerun "+selfCommand()+" "+door+" in your own terminal window") {
			t.Errorf("%s: the refusal does not name the door the reader is at: %q", door, ny.Left.Text)
		}
	}
}

// TestFirebaseProjectPairingRuleIsUnchanged: a project this run creates is its
// own Firebase project, and --firebase-project is the one way to say it is
// another one — which is refused, naming both ids, before anything is created
// (D7, F4). It is the case that was TestCreateWithOtherFirebaseRefused, ported
// onto the new name rather than kept beside it: the rule is the one --firebase
// had, and the port is the point, because a rename that quietly dropped the
// pairing rule would leave the creation building a budget backend in a project
// it does not create.
func TestFirebaseProjectPairingRuleIsUnchanged(t *testing.T) {
	r := newProjectRig(t)
	_, _, err := r.run(t, true, newProj+"\n", "--create-project", "--firebase-project", "other-fp-1234")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "other-fp-1234") {
		t.Errorf("err = %v", err)
	}
	if n := len(r.crm.Requests()); n != 0 {
		t.Errorf("%d calls", n)
	}
	// The other half of the same rule, on the flags alone: naming the project
	// this run creates is what the default says, and is not refused.
	o := &initOptions{door: setupDoor.name, createProject: true, cloud: cloudOptions{gcpProject: newProj}, firebase: newProj}
	if err := o.check(); err != nil {
		t.Errorf("--create-project --firebase-project %s (the project it creates) was refused: %v", newProj, err)
	}
}

// TestFirebaseProjectIsAlwaysTheInstallations pins the pairing refusal from
// both sides: it fires for a run that creates the project and for one that
// creates nothing. The budget backend lives in the installation's own project,
// so a Firebase project other than it is no layout at all: check() refuses it
// wherever both ids are on the command line, and runInit does where the GCP
// project comes from the config.
func TestFirebaseProjectIsAlwaysTheInstallations(t *testing.T) {
	// A creation whose Firebase project is another one: refused, naming the
	// flag and the project.
	with := &initOptions{door: setupDoor.name, createProject: true, cloud: cloudOptions{gcpProject: newProj}, firebase: fpID}
	err := with.check()
	if err == nil || !strings.Contains(err.Error(), fpID) || !strings.Contains(err.Error(), "--firebase-project") {
		t.Errorf("--create-project with --firebase-project %s: err = %v, want a refusal naming the flag and the project", fpID, err)
	}
	// The same flags with no creation: refused too, in both doors.
	for _, door := range []string{setupDoor.name, updateDoor.name} {
		without := &initOptions{door: door, cloud: cloudOptions{gcpProject: newProj}, firebase: fpID}
		if err := without.check(); err == nil || !strings.Contains(err.Error(), fpID) {
			t.Errorf("%s --firebase-project %s with no creation: %v, want a refusal", door, fpID, err)
		}
	}
	// Its own project is the one id that passes.
	same := &initOptions{door: updateDoor.name, cloud: cloudOptions{gcpProject: newProj}, firebase: newProj}
	if err := same.check(); err != nil {
		t.Errorf("--firebase-project %s (the installation's own): %v", newProj, err)
	}
	if err := checkFirebaseProject(fpID, newProj); err == nil {
		t.Error("checkFirebaseProject accepted another project")
	}
}

// TestTheBillingListIsNarrow pins the two halves of the rule W4.5 leaves
// behind (docs/setup-wizard/implementation-plan.md, task W4.5). The project
// stage's rule had two clauses: init never lists the caller's billing
// accounts, and it never prints the account a project is already linked to.
// W4.3 made the first false for exactly one call site — the wizard's billing
// question, at a real terminal — so what this test pins is how narrow that
// reversal is: the account list is asked for from one place in the whole tree,
// in a file that reaches it only through the value entry that asks for the
// answer. And the second clause is
// untouched, in the stage and in the question both: a run over a project that
// IS linked to an account never prints that account.
func TestTheBillingListIsNarrow(t *testing.T) {
	// The reversal is one call site in the tree, and it is the question's.
	var callers []string
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "node_modules" || (name != "." && name != ".." && strings.HasPrefix(name, ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if billingListCallRE.Match(b) {
			callers = append(callers, filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.ToSlash(filepath.Join(root, "internal", "cli", "billing_prompt.go")); len(callers) != 1 || callers[0] != want {
		t.Errorf("the caller's billing accounts are listed from %v, want only %s: a second call site is a wider reversal than the owner answered (D6)", callers, want)
	}
	// That file reads the answer through the value entry and nothing else, so
	// the one list call cannot be reached on a path that skipped it: a run with
	// no terminal is refused by readValue itself, naming the flag that supplies
	// the account, and never reaches the operator's own accounts (D1540, and
	// Global Constraint 8).
	b, err := os.ReadFile("billing_prompt.go")
	if err != nil {
		t.Fatal(err)
	}
	if reads := len(billingValueReadRE.FindAll(b, -1)); reads != 1 {
		t.Errorf("billing_prompt.go reads a value %d time(s), want the one read the question is answered through", reads)
	}
	// And the read is inside askBilling, after the asksBilling() guard that
	// reads the condition and before the list: the two halves of the question,
	// in one function, in order. A list reached without the read is a list
	// nobody was asked for.
	body := funcBody(t, string(b), "func (r *initRun) askBilling(")
	guard, ask := strings.Index(body, "if !r.asksBilling() {"), billingValueReadRE.FindStringIndex(body)
	call := billingListCallRE.FindStringIndex(body)
	if guard < 0 || ask == nil || call == nil || ask[0] < guard || call[0] < ask[0] {
		t.Errorf("askBilling reaches the account list without passing its own value entry (the guard at %d, the read at %v, the call at %v): the question's condition is asksBilling, and the list may be asked for only past a read someone can answer", guard, ask, call)
	}

	// The half of the old rule that survives. The project is linked to an
	// account that is not enabled, which is the one state the stage reports
	// and never replaces — and the run is at a terminal, with a source that
	// would answer, so nothing but the rule keeps the account out of the
	// output.
	r := newProjectRig(t)
	linked := pickerAccountID(t, "linked")
	offered := pickerAccountID(t, "offered")
	r.crm.AddProject(newProj, 424242)
	r.crm.SetLabels(newProj, map[string]string{infra.CreatedLabelKey: infra.CreatedLabelValue})
	r.gcs.AddProject(newProj, 424242)
	r.fb.AddFirebase(newProj)
	r.bill.SetSuspended(newProj, linked)
	f := gcpfake.NewBilling(t)
	f.AddAccountNamed(offered, "an account this run could link", true)
	pickerSources(t, f) // after newProjectRig, which stubs the sources out
	out, _, err := r.run(t, true, newProj+"\n"+linked+"\n", "--create-project", "--link-billing", linked)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d (%v), want 1: the link a project already has is the user's to change\n%s", ExitCode(err), err, out)
	}
	// The stage's reason is one clause on the screen and the whole of it in the
	// log (report.Brief); the accounts' own names are looked for on the screen
	// alone, which is the rule they are held to.
	if whole := out + namedLog(t, out); !strings.Contains(whole, "never replaces an existing link") {
		t.Errorf("the run does not report the link it found, so this is not the path that knows about it:\n%s", whole)
	}
	for _, leak := range []string{linked, offered, "billingAccounts/"} {
		if strings.Contains(out, leak) {
			t.Errorf("the account a project is already linked to reached the output (%q):\n%s", leak, out)
		}
	}
	if n, m := billingListCalls(f), billingListCalls(r.bill); n != 0 || m != 0 {
		t.Errorf("the accounts were listed: %d call(s) from the question's source, %d from the stage's", n, m)
	}
	if len(r.bill.Links()) != 0 || r.bill.Attempts() != 0 {
		t.Errorf("the link the project already had was written: %d link(s), %d attempt(s)", len(r.bill.Links()), r.bill.Attempts())
	}
}

// TestBillingLeftForTheAdminAndTheRerunResumes is a teammate's first setup
// (2026-10-23): the project is created, billing is not linked (the person may
// not link it: whoever administers billing in the organization does), and the
// run stops there. What it leaves is one plain block — who to ask, the exact
// link line with the real project ID and the billing account's ID explained,
// and the exact rerun — never the BILLING_ACCOUNT_ID placeholder, and the
// managed warning says in plain words that the mark comes with the rerun. Once
// billing is linked, the rerun resumes the project it created (the creation
// label: never "already exists") and completes, the managed mark included.
func TestBillingLeftForTheAdminAndTheRerunResumes(t *testing.T) {
	r := newProjectRig(t)
	out, errOut, err := r.run(t, true, newProj+"\n", "--create-project")
	all := refusalText(out, errOut, err)
	if ExitCode(err) != ExitUserError || len(r.crm.Creates()) != 1 {
		t.Fatalf("exit %d, creates %d: want the creation and a stop at billing\n%s", ExitCode(err), len(r.crm.Creates()), all)
	}
	for _, want := range []string{
		"whoever administers billing in your organization",
		"gcloud billing projects link " + newProj + " --billing-account=<billing-account-id>",
		"gcloud billing accounts list",
		selfCommand() + " setup --name " + initProjectName + " --gcp-project " + newProj,
		"#not-an-owner",
		"marked automatically when you rerun",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the stop at billing does not say %q:\n%s", want, all)
		}
	}
	for _, no := range []string{"BILLING_ACCOUNT_ID", "no Google client was built"} {
		if strings.Contains(all, no) {
			t.Errorf("the stop at billing still says %q:\n%s", no, all)
		}
	}

	// The billing administrator links it; the project's runs bucket is the one
	// the installation's apply makes.
	number := uint64(r.crm.Creates()[0].Number)
	bucket := "fugaro-runs-" + newProj
	r.bill.SetBilling(newProj, true)
	r.gcs.AddProject(newProj, number)
	r.gcs.AddBucket(bucket, number, managedBucketLabels)
	roles := map[string]string{}
	for _, role := range []string{"launcher", "job_runner", "build_submitter", "tag_mover"} {
		roles[role] = "projects/" + newProj + "/roles/fugaro" + strings.ToUpper(role[:1]) + role[1:]
	}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"runs_bucket":               bucket,
		"registry_host":             "us-east5-docker.pkg.dev/" + newProj,
		"scheduler_service_account": "fugaro-scheduler@" + newProj + ".iam.gserviceaccount.com",
		"role_ids":                  roles,
	})}
	r.save(t)
	// The rerun is what the block says to run: the config the paused run left
	// (setup_pending: billing) makes it resume the creation, with no flag.
	cfg, rerr := os.ReadFile(r.cfg)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(cfg), "setup_pending") {
		if err := os.WriteFile(r.cfg, append(cfg, []byte("setup_pending: billing\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The questions the paused run asked and could not carry come first — the
	// wizard's phase is the run's first: the rigor answer, which the paused run
	// gave and only the layer stage writes (wizardResumesCreation), and the
	// budget answer, which no config member holds either (askBudget is asked on
	// a resumed creation too, R8) — before the typed confirmations of the
	// creation it resumes.
	out, errOut, err = r.run(t, true, string(rigor.Critical)+"\n"+resumedBudget+"\n"+initProjectName+"\n"+initProjectName+"\n"+newProj+"\n", "--operator", "user:dev@example.com", "--admin", "user:dev@example.com")
	all = refusalText(out, errOut, err)
	if err != nil || strings.Contains(all, "already exists") {
		t.Fatalf("the rerun after billing was linked did not complete: %v\n%s", err, all)
	}
	// The answer lands in this machine's layer file in the run that asked it:
	// the paused run asked the question and stopped before the Layer stage,
	// which is the only writer of it, and a resume that dropped the answer
	// would leave the project on the built-in default for good — the wizard
	// asks a run with a project config nothing, and refuses --rigor besides.
	layer := readFileString(t, localLayerPath(t))
	l, problems := config.ParseProjectRepos([]byte(layer), config.ReposAnchor{Project: initProjectName, GCPProject: newProj})
	if len(problems) > 0 {
		t.Fatalf("the layer file this run wrote does not read back as a project layer: %s\n%s", layerProblemsText(problems), layer)
	}
	if l.Defaults.Rigor.Default != rigor.Critical {
		t.Errorf("the resumed run wrote defaults.rigor.default = %q into %s, want critical: the answer the pause could not carry is lost\n%s",
			l.Defaults.Rigor.Default, localLayerPath(t), layer)
	}
	// The budget question is one of them, and its answer is the one a resumed
	// creation takes: the project the pause left is linked already, and this run
	// links nothing, so no alert is created on an account it cannot name: the
	// amount the person answered is what the creation fact records and what the
	// lines that say how to add the alert name (settleBudget, markCreated),
	// while no budget block reaches the installation's Terraform, whose own rule
	// refuses one with no billing account. The question is read off its prompt
	// line like every other check that one was asked (askedPrompt): the row's
	// `what` is the question in a sentence and belongs to a refusal, so no
	// output carries it.
	if !strings.Contains(all, askedPrompt("--budget")) {
		t.Errorf("the resumed creation never asked the budget question:\n%s", all)
	}
	if !strings.Contains(all, fmt.Sprintf(budgetNoAccount, resumedBudgetAmount)) {
		t.Errorf("the resumed creation's budget answer is not settled against the account it has none of:\n%s", all)
	}
	if want := fmt.Sprintf("fugaro update --budget %d --budget-currency USD --billing-account", resumedBudgetAmount); !strings.Contains(all, want) {
		t.Errorf("the line that adds the alert does not name the amount the person answered (%q):\n%s", want, all)
	}
	if n := len(r.crm.Creates()); n != 1 {
		t.Errorf("%d project(s) created over the two runs, want the one", n)
	}
	if got, ok := markerAt(t, r.gcs, bucket); !ok || got != creationFact(newProj, resumedBudgetAmount, "USD") {
		t.Errorf("the creation fact = %q (present %v), want the budget the person answered, %d USD:\n%s", got, ok, resumedBudgetAmount, all)
	}
	if v := r.crm.Labels(newProj)[managed.ProjectLabelKey]; v != managed.ProjectLabelValue {
		t.Errorf("the resumed project is not labelled %s=%s (got %q)", managed.ProjectLabelKey, managed.ProjectLabelValue, v)
	}
	if cfg, _ := os.ReadFile(r.cfg); strings.Contains(string(cfg), "setup_pending") {
		t.Errorf("the completed setup left setup_pending in the config:\n%s", cfg)
	}
}

// TestAResumedCreationWithNoTerminalTakesTheDefaultBudget is the other half of
// the budget answer a resumed creation owes: where somebody can be asked, it is
// asked (the test above), and where nobody can — --json, a pipe, a run that
// never prompts — the default is taken rather than the run stopping or going on
// with no amount at all (D2212). The question's own row demands no flag for the
// reason it has none (setupQuestions), so a run that stopped on it would be the
// wait the no-prompt policy refuses.
//
// The amount is read off the options after the phase's own check, which is
// where a run that took the default keeps it: the run links an account with
// --link-billing — the same place a first run's account comes from — so the
// alert is created on it, and the default it took is what the installation's
// variables and the creation fact are written with (settleBudget).
func TestAResumedCreationWithNoTerminalTakesTheDefaultBudget(t *testing.T) {
	r := newProjectRig(t)
	cfg, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, append(cfg, []byte("setup_pending: billing\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	o := &initOptions{
		door: setupDoor.name, asJSON: true, linkBilling: billingAcc,
		cloud: cloudOptions{gcpProject: newProj}, rigor: string(rigor.Critical),
	}
	out := &strings.Builder{}
	run := &initRun{o: o, w: out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	if !run.wizardResumesCreation(t.Context()) {
		t.Fatalf("the config the pause left is not read as a creation to resume:\n%s", out)
	}
	st, err := newWizardStage(t.Context(), run).Check(t.Context())
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if st.State != initflow.Done {
		t.Errorf("the resumed run with no terminal stopped at %q (%s): the budget question is one a run answers for itself", st.State, st.Detail)
	}
	if o.budget != managed.DefaultBudgetAmount || o.budgetCurrency != managed.DefaultBudgetCurrency {
		t.Errorf("the resumed creation with no terminal has %d %s, want the default %d %s",
			o.budget, o.budgetCurrency, managed.DefaultBudgetAmount, managed.DefaultBudgetCurrency)
	}
}

// TestBillingPendingIsAStatusInJSON: a run whose project has no billing yet
// pauses: --json reports the project stage as billing-pending and every stage
// that needs billing as waiting-for-billing (stable statuses), nothing that
// needs billing is planned or applied, and the exit code is the left-for-you
// one (1), with the block for whoever administers billing as the step left.
func TestBillingPendingIsAStatusInJSON(t *testing.T) {
	r := newProjectRig(t)
	r.existing(false)
	out, _, err := r.run(t, false, "", "--create-project", "--json")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d (%v), want 1\n%s", ExitCode(err), err, out)
	}
	var res convergeJSON
	if jerr := json.Unmarshal([]byte(out), &res); jerr != nil {
		t.Fatalf("%v:\n%s", jerr, out)
	}
	if got := res.state(initflow.Project); got != string(initflow.BillingPending) {
		t.Errorf("project: %q, want %q\n%s", got, initflow.BillingPending, out)
	}
	if got := res.state(initflow.Installation); got != string(initflow.WaitingForBilling) {
		t.Errorf("installation: %q, want %q\n%s", got, initflow.WaitingForBilling, out)
	}
	if len(r.ran(t, "plan"))+len(r.ran(t, "apply")) != 0 {
		t.Errorf("planned or applied while billing is pending: %q", r.calls(t))
	}
	if len(res.Left) != 1 || !strings.Contains(res.Left[0]["text"], "whoever administers billing") {
		t.Errorf("left %+v", res.Left)
	}
}

// TestAPausedFirstRunWritesItsConfig: the first run that pauses for billing
// writes the local config, marked setup_pending: billing, so a rerun resumes
// exactly there; a run with a config already writes nothing here.
//
// What the paused run was answered travels with the config (IS7, D1901). It is
// the run that writes the bake switch and the one run that never reaches
// writeConfig — the Project stage is before Installation — so an answer carried
// only there would be lost for good: the rerun has a config, the wizard asks it
// nothing, and an absent key means yes.
func TestAPausedFirstRunWritesItsConfig(t *testing.T) {
	r := newProjectRig(t)
	// The answer a no is: bakeReposChanged with the zero answer, which is what
	// --bake-repos=false and a person typing no both leave on the options.
	e := rigEngine(t, r.initRig, &initOptions{door: setupDoor.name, createProject: true, bakeReposChanged: true})
	e.old = nil
	e.path = filepath.Join(t.TempDir(), "projects", initProjectName+".yaml")
	var out strings.Builder
	e.r.w = &out
	s := newProjectStage(e)
	err := s.pause([]string{"created project " + newProj})
	var bp *initflow.BillingPausedError
	if !errors.As(err, &bp) || !strings.Contains(bp.Detail, "billing pending") {
		t.Fatalf("pause: %v", err)
	}
	data, rerr := localcfg.ReadConfigFile(e.path)
	if rerr != nil || !strings.Contains(string(data), "setup_pending: billing") || !strings.Contains(string(data), "gcp_project: "+newProj) {
		t.Fatalf("the paused run's config (%v):\n%s", rerr, data)
	}
	lc, perr := localcfg.ParseJoined(data)
	if perr != nil {
		t.Fatal(perr)
	}
	if lc.BakeRepos == nil || *lc.BakeRepos {
		t.Fatalf("the paused run's config carries bake_repos = %v, and this run was answered no:\n%s", lc.BakeRepos, data)
	}
	if got := lc.BakeReposEffective(nil); got == nil || *got {
		t.Errorf("the file's answer reads as %v to the build's own rule, want no", got)
	}
	if !strings.Contains(out.String(), "fugaro settings set bake_repos") || !strings.Contains(out.String(), "rebuilt") {
		t.Errorf("the paused run wrote the bake switch and does not say what that costs:\n%s", out.String())
	}
	pe := &initEngine{r: e.r, lc: lc, old: data}
	if !pe.firstRun() {
		t.Error("a config marked setup_pending is not resumed as a first run")
	}
	if (&initEngine{lc: &localcfg.Config{}, old: data}).firstRun() {
		t.Error("a config with no setup_pending is a first run")
	}

	// The rerun writes that config again (the installation stage's writeConfig)
	// and has no answer of its own to carry: the wizard asks a run with a
	// project config nothing, so the value the paused run wrote is the one the
	// file keeps — and so the one the rerun's policy stage publishes and its
	// build reads.
	rerun := &initRun{o: &initOptions{door: setupDoor.name}, w: &strings.Builder{}, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	spec, serr := infra.Installation(lc, infra.InstallOptions{})
	if serr != nil {
		t.Fatal(serr)
	}
	if err := rerun.writeConfig(t.Context(), lc, spec, infra.InstallationOutputs{RunsBucket: "fugaro-runs-" + newProj}, e.path, data, true); err != nil {
		t.Fatalf("the rerun's write: %v", err)
	}
	after, aerr := localcfg.Load(e.path)
	if aerr != nil {
		t.Fatal(aerr)
	}
	if after.BakeRepos == nil || *after.BakeRepos {
		t.Errorf("after the rerun's write the config carries bake_repos = %v, want the answer the paused run was given: no run asks again", after.BakeRepos)
	}
	if after.SetupPending != "" {
		t.Errorf("the rerun left setup_pending = %q: the config it wrote is the finished one", after.SetupPending)
	}
}

// TestHeadsUpBeforeCreatingWhenNoBillingAccountWasListed: when the billing
// question listed no account (the list could not be read, or was empty) and
// none was given, the creation is preceded by one heads-up line, and goes on.
func TestHeadsUpBeforeCreatingWhenNoBillingAccountWasListed(t *testing.T) {
	r := newProjectRig(t)
	e := rigEngine(t, r.initRig, &initOptions{door: setupDoor.name, createProject: true})
	var out strings.Builder
	e.r.w = &out
	s := newProjectStage(e)
	s.billingHeadsUp()
	if out.Len() != 0 {
		t.Errorf("a heads-up with accounts listed:\n%s", out.String())
	}
	e.r.billingUnlisted = true
	s.billingHeadsUp()
	if !strings.Contains(out.String(), "you may not be able to link billing; setup will create the project and pause at billing") {
		t.Errorf("no heads-up:\n%s", out.String())
	}
	out.Reset()
	e.r.o.linkBilling = billingAcc
	s.billingHeadsUp()
	if out.Len() != 0 {
		t.Errorf("a heads-up with --link-billing given:\n%s", out.String())
	}
}

// Once the project exists the run bills it, and turns on the three APIs that
// takes first, one line each; nothing is asked.
func TestCreatedProjectIsEnabledForItsOwnBilling(t *testing.T) {
	r := newProjectRig(t)
	out, _, _ := r.run(t, true, "", "--create-project", "--display-name", "Fugaro New")
	for _, api := range infra.ProjectBillingAPIs {
		if !strings.Contains(out, "enabled "+api+" in "+newProj+"\n") {
			t.Errorf("no line for %s:\n%s", api, out)
		}
		if !r.su.Enabled(api) {
			t.Errorf("%s was not enabled", api)
		}
	}
	for _, q := range r.su.Requests() {
		if strings.HasSuffix(q.Path, ":enable") && !strings.Contains(q.Path, "/projects/"+newProj+"/") {
			t.Errorf("enable outside the created project: %s", q.Path)
		}
	}
}

func TestCreateProjectPreflightNamesTheQuotaProjectLine(t *testing.T) {
	r := newProjectRig(t)
	r.su.Disable("firebase.googleapis.com")
	r.su.Disable("cloudbilling.googleapis.com")
	out, errOut, err := r.run(t, true, "", "--create-project", "--display-name", "Fugaro New")
	if err == nil || !strings.Contains(err.Error()+errOut+out, "gcloud services enable firebase.googleapis.com cloudbilling.googleapis.com --project adc-quota-1") {
		t.Fatalf("no line naming the quota project: %v\n%s%s", err, out, errOut)
	}
	if n := len(r.crm.Creates()); n != 0 {
		t.Errorf("%d creates", n)
	}
}

func TestCreateProjectWithNoQuotaProjectNamesSetQuotaProject(t *testing.T) {
	r := newProjectRig(t)
	adcQuota(t, "")
	out, errOut, err := r.run(t, true, "", "--create-project", "--display-name", "Fugaro New")
	if err == nil || !strings.Contains(err.Error()+errOut+out, "gcloud auth application-default set-quota-project") {
		t.Fatalf("no set-quota-project line: %v\n%s%s", err, out, errOut)
	}
	if n := len(r.crm.Creates()); n != 0 {
		t.Errorf("%d creates", n)
	}
}

// The first enables are billed to the credentials' quota project: the client
// they go through is built with no quota override, and the new project becomes
// the quota only afterwards.
func TestCreateProjectFirstEnablesBillTheQuotaProject(t *testing.T) {
	r := newProjectRig(t)
	var quotas []string
	old := infra.PropagationRetries
	infra.PropagationRetries = nil
	t.Cleanup(func() { infra.PropagationRetries = old })
	projectClientsSeen = func(q string) { quotas = append(quotas, q) }
	t.Cleanup(func() { projectClientsSeen = nil })
	r.run(t, true, "", "--create-project", "--display-name", "Fugaro New") // pauses at billing
	i := slices.Index(quotas, newProj)
	if i < 1 || quotas[i-1] != "" || slices.Index(quotas[i+1:], newProj) >= 0 {
		t.Fatalf("clients were built with quota %q: the enables need one built with none, right before the new project's", quotas)
	}
}

func TestCreateProjectPreflightRefusedReadCarriesOn(t *testing.T) {
	r := newProjectRig(t)
	r.su.RefusePath("projects/adc-quota-1/services", 403, "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "denied")
	out, errOut, _ := r.run(t, true, "", "--create-project", "--display-name", "Fugaro New") // pauses at billing
	if !strings.Contains(out+errOut, "warning: could not check the APIs on quota project adc-quota-1") || len(r.crm.Creates()) != 1 {
		t.Errorf("no warning, or no project:\n%s%s", out, errOut)
	}
}

func TestCreateProjectRetriesUserProjectDeniedOnFirebase(t *testing.T) {
	r := newProjectRig(t)
	old := infra.PropagationRetries
	infra.PropagationRetries = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { infra.PropagationRetries = old })
	r.fb.RefusePath("addFirebase", 403, "PERMISSION_DENIED", "USER_PROJECT_DENIED", "not usable yet")
	_, _, err := r.run(t, true, "", "--create-project", "--display-name", "Fugaro New")
	if err == nil {
		t.Fatal("a permanent USER_PROJECT_DENIED passed")
	}
	n := 0
	for _, q := range r.fb.Requests() {
		if strings.Contains(q.Path, "addFirebase") {
			n++
		}
	}
	if n != 3 {
		t.Errorf("addFirebase tried %d times, want 3", n)
	}
}

// Adopt and resume turn on the same APIs a creation does, so they are refused
// the same way when the quota project cannot pay, before anything is written.
func TestAdoptAndResumeRunTheQuotaPreflight(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(*projectRig)
		args  []string
	}{
		"adopt": {func(r *projectRig) { r.foreign(true) }, []string{"--create-project"}},
		"resume": {func(r *projectRig) {
			r.crm.AddProject(newProj, 424242)
			r.gcs.AddProject(newProj, 424242)
			r.bill.SetBilling(newProj, true)
			r.crm.SetLabels(newProj, map[string]string{infra.CreatedLabelKey: infra.CreatedLabelValue})
		}, []string{"--create-project"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProjectRig(t)
			tc.setup(r)
			r.su.Disable("firebase.googleapis.com")
			out, errOut, err := r.run(t, true, newProj+"\n", tc.args...)
			if err == nil || !strings.Contains(err.Error()+errOut+out, "gcloud services enable firebase.googleapis.com --project adc-quota-1") {
				t.Fatalf("no line naming the quota project: %v\n%s%s", err, out, errOut)
			}
			if strings.Contains(out, "enabled ") || r.su.Enabled("firebase.googleapis.com") {
				t.Errorf("an API was enabled before the refusal:\n%s", out)
			}
			if n := len(r.fb.Adds()); n != 0 {
				t.Errorf("Firebase added %d time(s)", n)
			}
		})
	}
}

// A resumed creation with no terminal owes --rigor only when the pause carried
// no rigor_pending.
func TestResumeWizardInputsNamesRigorOnlyWhenNotCarried(t *testing.T) {
	for carried, wantMissing := range map[bool]bool{true: false, false: true} {
		r := newProjectRig(t)
		cfg, err := os.ReadFile(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		add := "setup_pending: billing\n"
		if carried {
			add += "rigor_pending: critical\n"
		}
		if err := os.WriteFile(r.cfg, append(cfg, []byte(add)...), 0o600); err != nil {
			t.Fatal(err)
		}
		o := &initOptions{door: setupDoor.name, asJSON: true, linkBilling: billingAcc, cloud: cloudOptions{gcpProject: newProj}}
		run := &initRun{o: o, w: &strings.Builder{}, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		_, _, flags, _ := run.wizardInputs(t.Context())
		if got := len(flags) > 0 && strings.Contains(flags[0], "--rigor"); got != wantMissing {
			t.Errorf("rigor_pending carried=%v: missing %v, want --rigor missing=%v", carried, flags, wantMissing)
		}
	}
}
