package cli

//fugaro:labels init

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/place"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// firstRunEnv isolates a run with no project config anywhere, outside any
// checkout, with the environment that could name a project cleared.
func firstRunEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	isolateProjects(t, dir)
	t.Setenv("HOME", filepath.Join(dir, "home"))
	for _, k := range []string{"GOOGLE_CLOUD_PROJECT", "GOOGLE_PROJECT", "CLOUDSDK_CORE_PROJECT", "CLOUDSDK_CONFIG", "GOOGLE_APPLICATION_CREDENTIALS"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	// The wizard's billing question (billing_prompt.go, W4.3) asks
	// internal/billing for the caller's accounts. A first run here stubs both
	// of its sources out (billing_prompt_test.go's noBillingSources): a test
	// that is about something else must not list a real account, and this
	// repository's CI has a real gcloud on PATH.
	noBillingSources(t)
	return dir
}

func TestNameDefaultSanitised(t *testing.T) {
	for in, want := range map[string]string{
		"Acme Corp":                    "acme-corp",
		"acme":                         "acme",
		"  --Acme_Inc.--  ":            "acme-inc",
		"UPPER.case":                   "upper-case",
		"ünï":                          "n",
		"---":                          "",
		"":                             "",
		strings.Repeat("a", 60):        strings.Repeat("a", 40),
		strings.Repeat("a", 39) + "-b": strings.Repeat("a", 39),
		"1password":                    "1password",
	} {
		if got := sanitiseName(in); got != want {
			t.Errorf("sanitiseName(%q) = %q, want %q", in, got, want)
		}
	}
	// From the checkout's origin owner, else the directory's name.
	firstRunEnv(t)
	root := t.TempDir()
	dir := filepath.Join(root, "My App")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.IsolateGit(t)
	testutil.Git(t, dir, "init", "-q")
	t.Chdir(dir)
	if got := suggestName(t.Context()); got != "my-app" {
		t.Errorf("without an origin: %q, want my-app", got)
	}
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/Acme-Corp/webapp.git")
	if got := suggestName(t.Context()); got != "acme-corp" {
		t.Errorf("with an origin: %q, want acme-corp", got)
	}
}

// noInstallation stubs the read-only "is an installation already there?" lookup
// (installationName) with "no": these tests are about the questions, and none of
// them reaches a cloud.
func noInstallation(t *testing.T) {
	t.Helper()
	old := installationName
	installationName = func(context.Context, string, string, string) string { return "" }
	t.Cleanup(func() { installationName = old })
}

// TestProjectIDDefaultIsFugaroName: the wizard's ID question suggests a new
// project named after this one — "fugaro-" + the Fugaro project's name (D4,
// reconciliation F3) — and Enter takes it. The default is a name to *create*
// (D4, answered 2026-10-20 as recommended), which is why it is not
// suggestGCPProject()'s answer: that project is one this machine happens to be
// working in, and the name suggested here is the installation's own — a run
// that finds it already there and holding nothing of Fugaro's adopts it.
func TestProjectIDDefaultIsFugaroName(t *testing.T) {
	dir := firstRunEnv(t)
	noInstallation(t)
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	fakeTerminal(t)
	// --name is the run's own word for the project, and the region is a flag, so
	// the ID question is the one Enter that matters here; the two questions after
	// it — the budget amount and the bake switch — take their suggestions
	// (D2210, IS7), which is why the input below is three lines.
	var out strings.Builder
	r := &initRun{o: &initOptions{name: "aurora", cloud: cloudOptions{region: defaultRegion}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := r.o.cloud.gcpProject; got != "fugaro-aurora" {
		t.Errorf("Enter took %q, want the new project fugaro-aurora\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), questionFor("--gcp-project").label+" [fugaro-aurora]") {
		t.Errorf("the question does not suggest fugaro-aurora:\n%s", out.String())
	}

	// Without --name the suggestion is built from the name the name question
	// would itself suggest: the checkout's origin owner, else the directory.
	work := filepath.Join(dir, "Acme Webapp")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.IsolateGit(t)
	testutil.Git(t, work, "init", "-q")
	t.Chdir(work)
	out.Reset()
	r = &initRun{o: &initOptions{cloud: cloudOptions{region: defaultRegion}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("\n\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := r.o.cloud.gcpProject; got != "fugaro-acme-webapp" {
		t.Errorf("the directory's name: id %q, want fugaro-acme-webapp\n%s", got, out.String())
	}
	if got := r.o.name; got != "acme-webapp" {
		t.Errorf("the name question suggests %q, and the id was built from another name\n%s", got, out.String())
	}
}

// TestProjectIDSuggestionIsTheCredentialProjectSecond: the project this
// machine is already working in — GOOGLE_CLOUD_PROJECT or the credentials'
// quota project — exists, so `fugaro setup`, whose suggestion is the project
// the installation will live in and nothing else, never offers it. `fugaro update` on a new machine asks for an installation that
// exists, and offers it as the **second** suggestion, after the fugaro-<name>
// default and with the line saying why (D4). Enter takes the first; the second
// is an answer a person types.
func TestProjectIDSuggestionIsTheCredentialProjectSecond(t *testing.T) {
	firstRunEnv(t)
	noInstallation(t)
	t.Setenv("GOOGLE_CLOUD_PROJECT", "env-proj-1")
	fakeTerminal(t)
	var out strings.Builder
	r := &initRun{o: &initOptions{door: setupDoor.name, name: "aurora", cloud: cloudOptions{region: defaultRegion}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "env-proj-1") {
		t.Errorf("setup offered a project that already exists:\n%s", out.String())
	}

	update := func() *initOptions {
		return &initOptions{door: updateDoor.name, name: "aurora", cloud: cloudOptions{region: defaultRegion}}
	}
	out.Reset()
	r = &initRun{o: update(), w: &out, in: bufio.NewReader(strings.NewReader("\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := r.o.cloud.gcpProject; got != "fugaro-aurora" {
		t.Errorf("Enter took %q, want the default\n%s", got, out.String())
	}
	got := out.String()
	at, second := strings.Index(got, "[fugaro-aurora]"), strings.Index(got, "env-proj-1")
	if second < 0 || !strings.Contains(got, "you are already working in env-proj-1") {
		t.Errorf("update does not offer the credentials' project with the line saying why:\n%s", got)
	}
	if at < 0 || second < at {
		t.Errorf("the credentials' project is not the second suggestion:\n%s", got)
	}

	// Typed, it is the answer: the second suggestion is not only a sentence.
	out.Reset()
	r = &initRun{o: update(), w: &out, in: bufio.NewReader(strings.NewReader("env-proj-1\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := r.o.cloud.gcpProject; got != "env-proj-1" {
		t.Errorf("the credentials' project typed: %q\n%s", got, out.String())
	}

	// Nothing to offer second when the credentials name the one the default
	// already is.
	t.Setenv("GOOGLE_CLOUD_PROJECT", "fugaro-aurora")
	out.Reset()
	r = &initRun{o: update(), w: &out, in: bufio.NewReader(strings.NewReader("\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "(or ") {
		t.Errorf("the same project is offered twice:\n%s", out.String())
	}
}

// TestProjectIDIsCheckedBeforeAnyCreate: the ID the wizard takes is held to
// what a creation is held to, inside gatherInputs — before the engine exists,
// so before anything is read, planned or created. The prompt accepts an ID
// Google reserves a word in (that rule is not a shape rule), and the create
// answer's own checks refuse it; and the *default* the wizard offers is checked
// the same way, so a project named after this one cannot reach Google with an
// ID Google refuses.
func TestProjectIDIsCheckedBeforeAnyCreate(t *testing.T) {
	firstRunEnv(t)
	noInstallation(t)
	fakeTerminal(t)
	for _, tc := range []struct {
		name   string
		stdin  string
		o      *initOptions
		projID string
	}{
		{
			name:   "an id typed that Google restricts",
			stdin:  "fugaro-google-ads\n",
			projID: "fugaro-google-ads",
		},
		{
			name:   "the default the run suggests",
			stdin:  "\n",
			o:      &initOptions{name: "google-ads", cloud: cloudOptions{region: defaultRegion}},
			projID: "fugaro-google-ads",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := tc.o
			if o == nil {
				o = &initOptions{name: "aurora", cloud: cloudOptions{region: defaultRegion}}
			}
			var out strings.Builder
			r := &initRun{o: o, w: &out, in: bufio.NewReader(strings.NewReader(tc.stdin)), cmd: NewRootCmd()}
			err := r.gatherInputs(t.Context())
			if err == nil {
				t.Fatalf("the run took %q as an ID to create with\n%s", tc.projID, out.String())
			}
			if !strings.Contains(err.Error(), "google") || ExitCode(err) != ExitUserError {
				t.Errorf("err = %v (exit %d), want the refusal naming the restricted word", err, ExitCode(err))
			}
			if r.o.cloud.gcpProject != tc.projID {
				t.Errorf("the id checked is %q, want %q\n%s", r.o.cloud.gcpProject, tc.projID, out.String())
			}
		})
	}
}

// TestProjectIDDefaultIsSanitised: the default is built from a project name,
// and a project name may hold capitals, spaces, an underscore, a non-ASCII
// letter or a leading digit — none of which a project ID holds. Enter is always
// a legal answer: what comes out is a project ID, and a name with nothing
// usable in it suggests nothing rather than something illegal.
func TestProjectIDDefaultIsSanitised(t *testing.T) {
	for in, want := range map[string]string{
		"aurora":                "fugaro-aurora",
		"Acme Corp":             "fugaro-acme-corp",
		"  --Acme_Inc.--  ":     "fugaro-acme-inc",
		"UPPER.case":            "fugaro-upper-case",
		"1password":             "fugaro-1password",
		"ünï":                   "fugaro-n",
		strings.Repeat("a", 60): "fugaro-" + strings.Repeat("a", 23),
		"---":                   "",
		"":                      "",
	} {
		got := defaultGCPProject(in)
		if got != want {
			t.Errorf("defaultGCPProject(%q) = %q, want %q", in, got, want)
			continue
		}
		if got != "" && !infra.ValidProjectID(got) {
			t.Errorf("defaultGCPProject(%q) = %q, which is not a project ID", in, got)
		}
	}
}

// TestProjectIDDefaultIsNotTakenWhenItExists: the ID the wizard suggests is a
// name to create, and a project that already carries it is not created twice.
// The read is where availability and ownership are settled, before anything is
// created, and what it finds decides the run: a project holding nothing of
// Fugaro's is adopted (the owner's ruling of 2026-11-22), and one holding
// anything of Fugaro's is refused, with the one line that says to pick another
// ID.
func TestProjectIDDefaultIsNotTakenWhenItExists(t *testing.T) {
	r := newProjectRig(t)
	id := defaultGCPProject(initProjectName)
	if id == "" {
		t.Fatalf("the wizard suggests no id for the project name %q", initProjectName)
	}
	// There and readable, with no Firebase and nothing else of Fugaro's.
	r.crm.AddProject(id, 424242)
	r.gcs.AddProject(id, 424242)
	r.bill.SetBilling(id, true)
	fakeTerminal(t)
	out := &strings.Builder{}
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(id + "\n"))
	e := &initEngine{
		r: &initRun{o: &initOptions{door: setupDoor.name, createProject: true, cloud: cloudOptions{gcpProject: id, region: defaultRegion}},
			w: out, in: bufio.NewReader(strings.NewReader(id + "\n")), cmd: cmd},
		lc: &localcfg.Config{GCPProject: id, Region: defaultRegion, Name: initProjectName, RunsBucket: "fugaro-runs-" + id},
	}
	// The rig's own endpoints: the footprint read builds a full client set,
	// which under no_auth needs every endpoint a run has.
	rig, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.lc.Endpoints = rig.Endpoints
	s := newProjectStage(e)
	// The project is there, created by nobody's run of fugaro setup, and holds
	// nothing of Fugaro's: the stage adopts it rather than creating it or
	// refusing it.
	st, err := s.Check(t.Context())
	if err != nil {
		t.Fatalf("the check of an existing default id: %v\n%s", err, out)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "adopt existing project "+id) {
		t.Errorf("the check of an existing empty default id = %s %q, want the adoption:\n%s", st.State, st.Detail, out)
	}
	if n := len(r.crm.Creates()); n != 0 {
		t.Errorf("the id already exists and %d project(s) were created:\n%s", n, out)
	}

	// The same ID holding an installation is refused: what a run of fugaro
	// setup created is not adopted.
	r.gcs.AddBucket("fugaro-runs-"+id, 424242, map[string]string{"fugaro": "managed"})
	_, err = newProjectStage(e).Check(t.Context())
	if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), id+" already exists and holds something of Fugaro's") {
		t.Fatalf("the check of a default id holding an installation: %v\n%s", err, out)
	}
}

// TestGatherInputsWithoutATerminalNamesEveryFlag: the ID's default is a
// suggestion, never an answer taken on nobody's behalf. A run that cannot ask —
// no terminal on stdin, which is what a pipe, --json and a coding agent's
// session all are — still refuses, and the one error names every flag that is
// missing, the ID's among them (D4 changes the suggestion, not what a scripted
// run must pass).
func TestGatherInputsWithoutATerminalNamesEveryFlag(t *testing.T) {
	firstRunEnv(t)
	noInstallation(t)
	noTerminal(t)
	// Every flag but the ID's: the ID's own default is what a run may not take
	// for a person, so it is the one still missing.
	_, _, err := executeStdin(t, "aurora\n", "setup", "--name", "aurora", "--region", defaultRegion)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "there is no project config yet: pass") || !strings.Contains(err.Error(), "--gcp-project <id>") {
		t.Errorf("the refusal does not name the id's flag: %v", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("more than one error: %v", err)
	}
	for _, f := range []string{"--name", "--region"} {
		if strings.Contains(err.Error(), f) {
			t.Errorf("the refusal names %s, which the run was given: %v", f, err)
		}
	}

	// Nothing given: every question with a flag is named, in one error.
	_, _, err = executeStdin(t, "", "setup")
	if err == nil {
		t.Fatal("a first run with no terminal and no flags exited 0")
	}
	for _, q := range setupQuestions {
		if q.missing == "" {
			continue
		}
		if !strings.Contains(err.Error(), q.missing) {
			t.Errorf("the refusal does not name %q: %v", q.missing, err)
		}
	}
}

// The GCP project is suggested from GOOGLE_CLOUD_PROJECT or the credentials'
// quota project, never from gcloud's configured default project, whichever
// way gcloud holds it.
func TestProjectIDNeverFromGcloudDefault(t *testing.T) {
	dir := firstRunEnv(t)
	t.Setenv("CLOUDSDK_CORE_PROJECT", "gcloud-default-1")
	gc := filepath.Join(dir, "home", ".config", "gcloud")
	if err := os.MkdirAll(filepath.Join(gc, "configurations"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{
		"configurations/config_default": "[core]\nproject = gcloud-default-2\n",
		"properties":                    "[core]\nproject = gcloud-default-3\n",
	} {
		if err := os.WriteFile(filepath.Join(gc, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := suggestGCPProject(); got != "" {
		t.Fatalf("suggested %q from gcloud's own default project", got)
	}
	// At the prompt gcloud's default is named nowhere: the suggestion is this
	// run's own name for the project (D4's fugaro-<name>), and Enter takes it.
	// The answers: Enter at the ID, and Enter at the two questions the wizard
	// asks next — the budget amount and the bake switch (W1.3, D2210).
	noInstallation(t)
	fakeTerminal(t)
	var out strings.Builder
	r := &initRun{o: &initOptions{name: "aurora", cloud: cloudOptions{region: "us-east5"}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("\n\n\n")), cmd: NewRootCmd()}
	r.cmd.SetIn(strings.NewReader(""))
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r.o.cloud.gcpProject != "fugaro-aurora" || strings.Contains(out.String(), "gcloud-default") || strings.Contains(out.String(), "GOOGLE_CLOUD_PROJECT") {
		t.Errorf("gcp project %q:\n%s", r.o.cloud.gcpProject, out.String())
	}
	// A person who means another id types it, and it is what the run takes.
	out.Reset()
	r = &initRun{o: &initOptions{name: "aurora", cloud: cloudOptions{region: "us-east5"}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("proj-5678\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r.o.cloud.gcpProject != "proj-5678" {
		t.Errorf("the typed id: gcp project %q:\n%s", r.o.cloud.gcpProject, out.String())
	}

	// What is allowed: the environment, then the credentials' quota project.
	adc := filepath.Join(gc, "application_default_credentials.json")
	if err := os.WriteFile(adc, []byte(`{"type":"authorized_user","client_secret":"s","quota_project_id":"quota-proj-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := suggestGCPProject(); got != "quota-proj-1" {
		t.Errorf("quota project: %q", got)
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "env-proj-1")
	if got := suggestGCPProject(); got != "env-proj-1" {
		t.Errorf("GOOGLE_CLOUD_PROJECT: %q", got)
	}
}

// A first run in a terminal asks for the three inputs once, each with its
// suggestion; Enter takes it. (The project question W1.3 puts between the
// region and the name is one more Enter, and is pinned in setup_wizard_test.go.)
func TestFirstRunAsksWithSuggestions(t *testing.T) {
	firstRunEnv(t)
	noInstallation(t)
	t.Setenv("GOOGLE_CLOUD_PROJECT", "env-proj-1")
	root := t.TempDir()
	testutil.IsolateGit(t)
	testutil.Git(t, root, "init", "-q")
	testutil.Git(t, root, "remote", "add", "origin", "https://github.com/acme/webapp.git")
	t.Chdir(root)
	fakeTerminal(t)
	var out strings.Builder
	// The rigor mode is typed rather than passed: this run is the wizard with
	// no flags at all, and the rigor question is the one of its questions Enter
	// is not an answer to (task W). The two after it — the budget amount and the
	// bake switch — take their suggestions (D2210, IS7).
	r := &initRun{o: &initOptions{}, w: &out, in: bufio.NewReader(strings.NewReader("\n\n\n" + string(rigor.Pro) + "\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The ID's suggestion is the new project named after this one (D4); the
	// project the credentials name exists, so setup does not offer it. The
	// place question's suggestion is US — the region us-east5 is what the place
	// settles rather than what the question offers (LP4, D3086).
	if o := r.o; o.name != "acme" || o.cloud.gcpProject != "fugaro-acme" || o.cloud.region != "us-east5" {
		t.Errorf("name %q, project %q, region %q\n%s", o.name, o.cloud.gcpProject, o.cloud.region, out.String())
	}
	for _, want := range []string{"[acme]", "[fugaro-acme]", "[" + string(place.US) + "]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no suggestion %s:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "env-proj-1") {
		t.Errorf("setup suggested a project that already exists:\n%s", out.String())
	}
	// A bad answer is asked again; a question that suggests nothing is not
	// answered by an input that ends — there is nothing to take — and the run
	// refuses rather than go on with an empty value.
	r = &initRun{o: &initOptions{name: "aurora", cloud: cloudOptions{region: "us-east5"}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("Not A Project\nproj-1234\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil || r.o.cloud.gcpProject != "proj-1234" {
		t.Errorf("a bad answer: %v, %q", err, r.o.cloud.gcpProject)
	}
	// An input that ends with nothing on the line is noAnswer even where the
	// question suggests an answer: the suggestion is what the person takes with
	// Enter, and a Ctrl-D at the project ID question must not create the
	// suggested project in their place (readValue says the input ended).
	r = &initRun{o: &initOptions{name: "aurora", cloud: cloudOptions{region: "us-east5"}}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	err := r.gatherInputs(t.Context())
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("ended input: exit %d, %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "the input ended") {
		t.Errorf("the refusal does not say the input ended: %v", err)
	}
	if r.o.cloud.gcpProject != "" {
		t.Errorf("an ended input created the suggested project %q", r.o.cloud.gcpProject)
	}
}

// A question that suggests an answer takes it from an empty line and from
// nothing else: an input that ends on the question is a question nobody
// answered, and the suggestion is not taken in the person's place — Ctrl-D at
// the project ID question must not create the suggested project. The value
// entry is what tells the two apart (readValue: a read that ended with nothing
// on the line is io.EOF), and this is the question's own rule about it.
func TestPromptChoiceEndedInputIsNoAnswer(t *testing.T) {
	fakeTerminal(t)
	spec := valueSpec{what: "the GCP project ID", flag: "--gcp-project"}
	ask := wizardAsk{label: "GCP project ID", def: "fugaro-aurora"}
	var out strings.Builder
	r := &initRun{o: &initOptions{}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	v, err := r.askValue(ask, spec, func(string) error { return nil })
	var na *noAnswerError
	if !errors.As(err, &na) {
		t.Fatalf("an ended input: err = %v, want noAnswer", err)
	}
	if !strings.Contains(err.Error(), "the input ended") {
		t.Errorf("the refusal does not say the input ended: %v", err)
	}
	if v != "" {
		t.Errorf("an ended input answered %q, want no answer", v)
	}
	if !strings.Contains(out.String(), "[fugaro-aurora]") {
		t.Errorf("the question did not offer its suggestion:\n%s", out.String())
	}

	// The empty line is the other answer, and it is the person taking the
	// suggestion rather than the run taking it for them.
	out.Reset()
	r = &initRun{o: &initOptions{}, w: &out, in: bufio.NewReader(strings.NewReader("\n")), cmd: NewRootCmd()}
	if v, err = r.askValue(ask, spec, func(string) error { return nil }); err != nil || v != "fugaro-aurora" {
		t.Fatalf("an empty line: %v, %q, want the suggestion", err, v)
	}
}

// A run with no terminal never asks and names every missing flag in one error:
// the three inputs, and the GitHub App's ID of a GitHub checkout whose
// default branch has its fugaro.yaml.
func TestARunThatCannotAskNamesEveryFlag(t *testing.T) {
	firstRunEnv(t)
	noTerminal(t)
	_, _, err := executeStdin(t, "aurora\n", "setup")
	if ExitCode(err) != ExitUserError || err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "there is no project config yet: pass") {
		t.Errorf("the refusal is not the one sentence naming the flags: %v", err)
	}
	for _, f := range []string{"--name <name>", "--gcp-project <id>", "--region <region>"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("the error lacks %q: %v", f, err)
		}
	}
	if strings.Contains(err.Error(), "--github-app-id") {
		t.Errorf("no checkout, no App ID: %v", err)
	}
	// What was given is not named again.
	_, _, err = executeStdin(t, "", "setup", "--name", "aurora", "--region", "us-east5")
	if err == nil || !strings.Contains(err.Error(), "--gcp-project") || strings.Contains(err.Error(), "--name") || strings.Contains(err.Error(), "--region") {
		t.Errorf("only --gcp-project is missing: %v", err)
	}
	// A run whose stdout is one document never asks either — not even at a
	// terminal: --json confirms no step and answers no question, so the same
	// flags are named.
	fakeTerminal(t)
	_, _, err = executeStdin(t, "aurora\n", "setup", "--json")
	if err == nil || !strings.Contains(err.Error(), "--name") || !strings.Contains(err.Error(), "--gcp-project") {
		t.Errorf("--json: %v", err)
	}
}

// In a GitHub checkout whose default branch has a fugaro.yaml, the App's ID
// is one more flag in a run that cannot ask.
func TestTheAppIDIsNamedWhenTheCheckoutNeedsIt(t *testing.T) {
	firstRunEnv(t)
	root := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
	t.Chdir(root)
	// A checkout's own fugaro.yaml does not name a new installation by itself.
	_, _, err := executeStdin(t, "", "setup", "--region", "us-east5")
	if err == nil || !strings.Contains(err.Error(), "--name <name>") || !strings.Contains(err.Error(), "fugaro.yaml says aurora") || !strings.Contains(err.Error(), "--gcp-project") {
		t.Errorf("%v", err)
	}
	// Named, and the repository opted in: the App ID is one more.
	_, _, err = executeStdin(t, "", "setup", "--region", "us-east5", "--name", "aurora", "--onboard-repo", "acme/app")
	if err == nil || !strings.Contains(err.Error(), "--gcp-project") || !strings.Contains(err.Error(), "--github-app-id") || strings.Contains(err.Error(), "--name") {
		t.Errorf("%v", err)
	}
	// A repository that is not opted in is never asked about here.
	_, _, err = executeStdin(t, "", "setup", "--region", "us-east5", "--name", "aurora")
	if err == nil || strings.Contains(err.Error(), "--github-app-id") {
		t.Errorf("%v", err)
	}
}

// With a project config, nothing is asked: the answers waiting on stdin are
// never read.
func TestPromptsSkippedWhenConfigExists(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	fakeTerminal(t)
	spy := &readerSpy{Reader: strings.NewReader("never-read\n")}
	run := &initRun{o: &initOptions{}, w: &strings.Builder{}, in: bufio.NewReader(spy), cmd: NewRootCmd()}
	if err := run.gatherInputs(t.Context()); err != nil || spy.read {
		t.Fatalf("err %v, read %v", err, spy.read)
	}
	out, _, err := executeStdin(t, initProjectName+"\n", "setup", "--plan-only")
	if err != nil || strings.Contains(out, "first run") || strings.Contains(out, regionPrompt) {
		t.Fatalf("err %v\n%s", err, out)
	}
}

// repoCheckout is a git checkout on main whose origin is origin and whose
// default branch holds yaml as fugaro.yaml ("" for none), the working
// directory's checkout once the caller chdirs into it.
func repoCheckout(t *testing.T, origin, yaml string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", origin)
	file := "README"
	if yaml != "" {
		file = "fugaro.yaml"
	} else {
		yaml = "x\n"
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", ".")
	testutil.Git(t, dir, "commit", "-q", "-m", "init")
	fetched(t, dir)
	return dir
}

// fetched makes origin/main what main is, as a fetch would (the stages read
// only the remote-tracking ref).
func fetched(t *testing.T, dir string) {
	t.Helper()
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "main")
	testutil.Git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
}

// A checkout's fugaro.yaml does not silently name a new, permanent
// installation: the name is typed (no default), or passed with --name.
func TestCheckoutProjectNeverNamesANewInstallation(t *testing.T) {
	firstRunEnv(t)
	root := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "evil-project", ""))
	t.Chdir(root)
	fakeTerminal(t)
	var out strings.Builder
	// An empty answer to the name, then the name; the run's last two questions
	// (the budget amount and the bake switch) take their suggestions (D2210, IS7).
	r := &initRun{o: &initOptions{cloud: cloudOptions{gcpProject: "proj-1234", region: "us-east5"}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("\nmy-team\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r.o.name != "my-team" || !strings.Contains(out.String(), "a value is needed") || strings.Contains(out.String(), "[evil-project]") || !strings.Contains(out.String(), "fugaro.yaml says evil-project") {
		t.Errorf("name %q\n%s", r.o.name, out.String())
	}
	// With --name it is the user's own word, and the wizard's last two questions
	// — the budget amount and the bake switch (D2210, IS7) — take their
	// suggestions.
	r = &initRun{o: &initOptions{name: "evil-project", cloud: cloudOptions{gcpProject: "proj-1234", region: "us-east5"}, rigor: string(rigor.Pro)}, w: &out, in: bufio.NewReader(strings.NewReader("\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Errorf("--name: %v", err)
	}
	if r.o.name != "evil-project" {
		t.Errorf("--name: name %q, want the user's own word", r.o.name)
	}
}

// A new machine's `fugaro update` (an existing installation, no local config):
// once the GCP project and region are known, the installation in them is read,
// and its name is the run's — never the directory's, and never a question (D11,
// W1.3). A name typed by hand is still the user's own word. `fugaro setup`
// refuses the same ID instead (setup_wizard_test.go).
func TestFirstRunSuggestsTheInstallationsName(t *testing.T) {
	firstRunEnv(t)
	root := filepath.Join(t.TempDir(), "My App")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.IsolateGit(t)
	testutil.Git(t, root, "init", "-q")
	t.Chdir(root)
	fakeTerminal(t)
	var asked []string
	old := installationName
	installationName = func(_ context.Context, gcpProject, region, runsBucket string) string {
		asked = append(asked, gcpProject+" "+region)
		return "team-x"
	}
	t.Cleanup(func() { installationName = old })
	var out strings.Builder
	r := &initRun{o: &initOptions{door: updateDoor.name}, w: &out, in: bufio.NewReader(strings.NewReader("proj-1234\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The name is the installation's, so the name question is not asked at all
	// (the ID's suggestion is the directory's name prefixed — fugaro-my-app —
	// which is a suggestion for a project to create, not this run's name).
	if r.o.name != "team-x" || r.o.createProject || !strings.Contains(out.String(), "writing it from the installation, and applying nothing") || strings.Contains(out.String(), askedPrompt("--name")) {
		t.Errorf("name %q, create %v:\n%s", r.o.name, r.o.createProject, out.String())
	}
	if len(asked) != 1 || asked[0] != "proj-1234 us-east5" {
		t.Errorf("the installation was looked up with %q, want once with the GCP project and region already known", asked)
	}
	// Typing another name is still the user's word (the run then refuses it
	// against the installation as before); --name is never replaced.
	asked = nil
	r = &initRun{o: &initOptions{door: updateDoor.name, name: "mine", cloud: cloudOptions{gcpProject: "proj-1234", region: "us-east5"}}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil || r.o.name != "mine" || len(asked) != 0 {
		t.Errorf("--name: %v %q %v", err, r.o.name, asked)
	}
	// Nothing found: the ordinary suggestion (region and name — two Enters
	// after the ID).
	installationName = func(context.Context, string, string, string) string { return "" }
	out.Reset()
	r = &initRun{o: &initOptions{door: updateDoor.name}, w: &out, in: bufio.NewReader(strings.NewReader("proj-1234\n\n\n")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err != nil || r.o.name != "my-app" {
		t.Errorf("no installation: %v %q\n%s", err, r.o.name, out.String())
	}
}

// The installation's name comes from its runs bucket's marker, accepted only
// from a bucket of the GCP project that is Fugaro's.
func TestReadInstallationName(t *testing.T) {
	r := newInitRig(t)
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := readInstallationName(t.Context(), lc); got != "" {
		t.Errorf("no bucket: %q", got)
	}
	r.markedRuns(t, "team-x", initProject)
	if got := readInstallationName(t.Context(), lc); got != "team-x" {
		t.Errorf("marked: %q, want team-x", got)
	}
	// A marker naming another GCP project, or an invalid name, is not used.
	r2 := newInitRig(t)
	lc2, _ := localcfg.Load(r2.cfg)
	r2.markedRuns(t, "team-x", "other-proj-1")
	if got := readInstallationName(t.Context(), lc2); got != "" {
		t.Errorf("a marker for another GCP project: %q", got)
	}
	r3 := newInitRig(t)
	lc3, _ := localcfg.Load(r3.cfg)
	r3.markedRuns(t, "Not A Name", initProject)
	if got := readInstallationName(t.Context(), lc3); got != "" {
		t.Errorf("an invalid name: %q", got)
	}
}

// updateRegionGolden rewrites testdata/region_prompts.golden. It is a flag of
// its own: the package's other goldens already own -update, -update-review,
// -update-retire, -update-cloudrun and -update-diagnose, and a second
// flag.Bool of the same name panics.
var updateRegionGolden = flag.Bool("update-region", false, "rewrite testdata/region_prompts.golden")

// TestRegionDefaultIsUsEast5: the region keeps its own constant as the default
// — us-east5 (D4, answered 2026-10-20 as recommended), which is also the US
// place's own answer (D3086) — the wizard asks for the place once, and Enter
// takes the suggestion. An answer that is neither a place nor a region is asked
// again rather than taken.
func TestRegionDefaultIsUsEast5(t *testing.T) {
	if defaultRegion != "us-east5" {
		t.Fatalf("defaultRegion = %q, want us-east5 (D4)", defaultRegion)
	}
	if !regionRE.MatchString(defaultRegion) {
		t.Errorf("defaultRegion = %q, which is not the shape a region has", defaultRegion)
	}
	// Everything else this first run needs came from a flag, so the place is
	// the first question of the wizard's this run has to answer for the rest of
	// the test to read the region: the budget amount's Enter and then the bake
	// switch's follow it (D2210, IS7).
	first := func(stdin string) (*initRun, *strings.Builder) {
		return wizardRun(t, stdin, &initOptions{name: initProjectName, cloud: cloudOptions{gcpProject: initProject}, rigor: string(rigor.Pro)})
	}
	r, out := first("\n\n\n")
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := r.o.cloud.region; got != defaultRegion {
		t.Errorf("Enter took %q, want the US place's region %s\n%s", got, defaultRegion, out)
	}
	if !strings.Contains(out.String(), "["+string(place.US)+"]") {
		t.Errorf("the question does not show the US place as its suggestion:\n%s", out)
	}
	if n := strings.Count(out.String(), askedPrompt("--location")); n != 1 {
		t.Errorf("the wizard asked the place %d times, want once:\n%s", n, out)
	}
	r, out = first("Not A Region\n" + defaultRegion + "\n\n\n")
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := r.o.cloud.region; got != defaultRegion || !strings.Contains(out.String(), "a region looks like us-east5") {
		t.Errorf("a region that is not one: %q\n%s", got, out)
	}
}

// TestRegionQuestionIsNotTheFirestoreQuestion: where the installation's jobs
// and the scheduler run and where the Firestore database is created are two
// separate things (reconciliation C1). The first is the place question
// `fugaro setup` asks once, with its suggestion, and the region it settles is
// the installation's own — a later run may not move it (LP8, D3088); the
// second is permanent too, and the line saying where is printed with nothing
// asked and no note (LP10, D3090; O2). Both are pinned here in one golden, so
// the two cannot converge: an edit that made the wizard ask for the database's
// location, or gave the database's own line the region question's entry line,
// moves this file.
func TestRegionQuestionIsNotTheFirestoreQuestion(t *testing.T) {
	// The wizard's first run chdirs into a temporary directory, so the
	// golden's path is taken first — the same reason init_retire_test.go takes
	// its own before its rig runs.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	regionRun, out := wizardRun(t, "\n\n\n", &initOptions{name: initProjectName, cloud: cloudOptions{gcpProject: initProject}, rigor: string(rigor.Pro)})
	if err := regionRun.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if regionRun.o.cloud.region != defaultRegion {
		t.Fatalf("Enter took the region %q, want the question's own default %q\n%s", regionRun.o.cloud.region, defaultRegion, out)
	}
	region := promptLine(t, out.String(), questionFor("--location").label, askedPrompt("--budget"))

	// The database's own line, as the Firebase step prints it: the harness
	// init_confirm_test.go uses, at a terminal, with nothing typed for it.
	c := condition{name: "a terminal", opts: initOptions{door: setupDoor.name}, terminal: true}
	location, spy, locationOut := c.run(t, "")
	location.locationLine(fsLocation("us-east5"))
	if spy.read {
		t.Fatalf("the database's location was read:\n%s", locationOut)
	}

	var b strings.Builder
	b.WriteString("== the place question: fugaro setup's own, asked once (the region question in a person's words, LP4)\n" + region + "\n")
	b.WriteString("== the Firestore location: the database's own, permanent, printed and created with nothing asked (LP10)\n" + trimTrailingSpaces(locationOut.String()))

	path := filepath.Join(wd, "testdata", "region_prompts.golden")
	if *updateRegionGolden {
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no golden file: run go test ./internal/cli -run TestRegionQuestionIsNotTheFirestoreQuestion -update-region")
		}
		t.Fatal(err)
	}
	if string(want) != b.String() {
		t.Fatalf("a prompt moved, and the region question and the Firestore location's must stay apart (go test -update-region to accept):\n%s\nwant:\n%s", b.String(), want)
	}
}

// TestSetupAsksThePlace is LP4's own test (docs/location-preference; D3080,
// D3081, D3086): the first question a first run of `fugaro setup` asks is
// where the installation lives, US is the suggestion Enter takes, and one
// answer has three spellings — the place at the terminal, --location without
// one, `location` in the answers file — with --region the precise form of the
// same question (R2, F2).
//
// What the run carries afterwards is the region and never the place: the
// region is the one setting an installation stores, and the place is read back
// from it wherever it is needed (place.Of, D3080), so the two cannot drift.
func TestSetupAsksThePlace(t *testing.T) {
	// US is the suggestion and its region is a first run's own default: both
	// are the one mapping's answer (LP1), and the EU place's region is the one
	// D3086 names.
	if got := place.DefaultRegion(place.US); got != defaultRegion {
		t.Fatalf("the US place's region is %q and a first run's default is %q", got, defaultRegion)
	}
	if got := place.DefaultRegion(place.EU); got != "europe-west1" {
		t.Fatalf("the EU place's region is %q, want europe-west1 (D3086)", got)
	}

	// first is a first run of `fugaro setup` whose other answers came from
	// flags, so the place is the one question its terminal is asked and the two
	// questions after it — the budget amount and the bake switch — take their
	// suggestions (D2210, IS7).
	first := func(t *testing.T, stdin string, o *initOptions) (*initRun, *strings.Builder) {
		t.Helper()
		if o == nil {
			o = &initOptions{}
		}
		o.name, o.rigor = initProjectName, string(rigor.Pro)
		if o.cloud.gcpProject == "" {
			o.cloud.gcpProject = initProject
		}
		return wizardRun(t, stdin, o)
	}
	placeAsked := func(t *testing.T, out string) {
		t.Helper()
		if strings.Contains(out, askedPrompt("--location")) {
			t.Errorf("the place was answered, and the wizard asked it anyway:\n%s", out)
		}
	}

	t.Run("the question is the place, its suggestion is US, and Enter takes it", func(t *testing.T) {
		r, out := first(t, "\n\n\n", nil)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := r.o.cloud.region; got != place.DefaultRegion(place.US) {
			t.Errorf("Enter answered the place with the region %q, want the US place's %q\n%s", got, place.DefaultRegion(place.US), out)
		}
		if !strings.Contains(out.String(), "["+string(place.US)+"]") {
			t.Errorf("the place question's suggestion is not US:\n%s", out)
		}
		if n := strings.Count(out.String(), askedPrompt("--location")); n != 1 {
			t.Errorf("the place was asked %d times, want once:\n%s", n, out)
		}
	})

	// --location answers the question without a terminal, and what it settles
	// is the place's region (place.DefaultRegion), which is the answer the
	// installation keeps.
	for _, tc := range []struct {
		answer string
		region string
		pl     place.Place
	}{
		{"us", "us-east5", place.US},
		{"eu", "europe-west1", place.EU},
	} {
		t.Run("--location "+tc.answer, func(t *testing.T) {
			r, out := first(t, "\n\n", &initOptions{location: tc.answer})
			if err := r.gatherInputs(t.Context()); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if r.o.cloud.region != tc.region {
				t.Errorf("--location %s settled the region %q, want %q\n%s", tc.answer, r.o.cloud.region, tc.region, out)
			}
			if got := place.Of(r.o.cloud.region); got != tc.pl {
				t.Errorf("the place read back from %q is %q, want %q", r.o.cloud.region, got, tc.pl)
			}
			placeAsked(t, out.String())
		})
	}

	t.Run("location in the answers file answers it too", func(t *testing.T) {
		// The file is the same door as the flag (setup_answers.go): the place
		// question is one of the wizard's, so it has a member, and a document
		// that answers it settles the region exactly as --location does.
		doc := answersDoc(`"gcp_project":"`+initProject+`"`, `"location":"eu"`, `"name":"`+initProjectName+`"`, `"rigor":"pro"`)
		r, out := answersRun(t, answersFile(t, doc), "\n\n", nil)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if r.o.cloud.region != place.DefaultRegion(place.EU) {
			t.Errorf("the file's place settled the region %q, want the EU place's %q\n%s", r.o.cloud.region, place.DefaultRegion(place.EU), out)
		}
		placeAsked(t, out.String())
	})

	t.Run("--region is the same question's precise form", func(t *testing.T) {
		// A region typed in full answers the place question and keeps the
		// region the person named — it is not the place's default (R2).
		o := &initOptions{cloud: cloudOptions{region: "europe-west4"}}
		r, out := first(t, "\n\n", o)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if r.o.cloud.region != "europe-west4" {
			t.Errorf("--region settled %q, want the region it named\n%s", r.o.cloud.region, out)
		}
		if got := place.Of(r.o.cloud.region); got != place.EU {
			t.Errorf("the place read back from %q is %q, want EU", r.o.cloud.region, got)
		}
		placeAsked(t, out.String())
	})
}

// TestALocationAndARegionThatDisagreeAreRefused is R2: the place and the
// region are one answer, so two answers that name different places are refused
// at once — before anything is read, planned or created — in one sentence
// naming both flags, and a value that is no place at all is refused with the
// region named as its fix.
func TestALocationAndARegionThatDisagreeAreRefused(t *testing.T) {
	firstRunEnv(t)
	noInstallation(t)
	noTerminal(t)

	for _, tc := range []struct {
		name string
		args []string
		both [2]string
	}{
		{
			name: "a US place and a European region",
			args: []string{"--location", "us", "--region", "europe-west4"},
			both: [2]string{"--location us", "--region europe-west4"},
		},
		{
			name: "a European place and an American region",
			args: []string{"--location", "eu", "--region", "us-east5"},
			both: [2]string{"--location eu", "--region us-east5"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := executeStdin(t, "", append([]string{"setup"}, tc.args...)...)
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d, err %v", ExitCode(err), err)
			}
			if !strings.Contains(err.Error(), "disagree") || strings.Contains(err.Error(), "\n") {
				t.Errorf("the refusal is not the one sentence about two answers disagreeing: %v", err)
			}
			for _, want := range tc.both {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not name %q: %v", want, err)
				}
			}
			// The fix is one of the two, not a retry of both: the sentence
			// says so (settleLocation, init_inputs.go).
			if !strings.Contains(err.Error(), "pass one of the two") {
				t.Errorf("the refusal does not say how to answer: %v", err)
			}
		})
	}

	t.Run("a value that is no place is refused with the region as its fix", func(t *testing.T) {
		_, _, err := executeStdin(t, "", "setup", "--location", "asia")
		if err == nil || !strings.Contains(err.Error(), "--location asia") || !strings.Contains(err.Error(), "--region <region>") {
			t.Errorf("--location that is not a place: %v", err)
		}
	})

	t.Run("two answers that agree are the one answer", func(t *testing.T) {
		// Agreement is not a refusal: the run goes past the place question and
		// is refused for the project ID alone, which is what says the two
		// spellings were read as one answer.
		_, _, err := executeStdin(t, "", "setup", "--location", "eu", "--region", "europe-west4")
		if err == nil || !strings.Contains(err.Error(), "--gcp-project <id>") {
			t.Fatalf("an agreed place and region did not answer the question: %v", err)
		}
		if strings.Contains(err.Error(), "disagree") {
			t.Errorf("two answers of one place were refused: %v", err)
		}
	})

	t.Run("the wizard refuses it at the terminal too", func(t *testing.T) {
		// The same sentence, from the same place: settleLocation runs in the
		// questions' own path as well, so a run that has both answers does not
		// ask them again and does not go on with two (wizard_stage.go).
		r, out := wizardRun(t, "", &initOptions{
			name:  initProjectName,
			rigor: string(rigor.Pro),
			cloud: cloudOptions{gcpProject: initProject, region: "europe-west4"},
			// The place a person answered at an earlier question, or passed
			// beside the region on the command line.
			location: string(place.US),
		})
		err := r.gatherInputs(t.Context())
		if err == nil || !strings.Contains(err.Error(), "disagree") {
			t.Fatalf("a run whose place and region disagree: %v\n%s", err, out)
		}
	})
}

// TestSetupWithNoTerminalNamesTheLocationFlags is the place question's own
// refusal: with no terminal to ask and neither flag passed, a first run is
// refused at once with both — --location and its precise form --region — and
// either one alone is the whole answer, so a run given either is not refused
// for the other (LP4 of docs/location-preference).
//
// The place is the first run's own question: `fugaro update` on a machine with
// no local config is looking for an installation that already has a region, so
// its refusal names the region alone (setupCreates).
func TestSetupWithNoTerminalNamesTheLocationFlags(t *testing.T) {
	firstRunEnv(t)
	noInstallation(t)
	noTerminal(t)

	_, _, err := executeStdin(t, "", "setup")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("more than one error: %v", err)
	}
	for _, f := range []string{"--location <us|eu>", "--region <region>"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("the refusal does not name %q: %v", f, err)
		}
	}

	// Either one alone is a whole answer: with the rest of the flags given,
	// the run is refused for the project ID alone and names neither of them.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"--location us", []string{"--location", "us"}},
		{"--location eu", []string{"--location", "eu"}},
		{"--region europe-west4", []string{"--region", "europe-west4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"setup", "--name", "aurora", "--rigor", "pro"}, tc.args...)
			_, _, err := executeStdin(t, "", args...)
			if err == nil || !strings.Contains(err.Error(), "--gcp-project <id>") {
				t.Fatalf("the run did not get past the place question: %v", err)
			}
			for _, f := range []string{"--location", "--region"} {
				if strings.Contains(err.Error(), f) {
					t.Errorf("the refusal names %s, which the run was given: %v", f, err)
				}
			}
		})
	}

	t.Run("update is refused with the region alone", func(t *testing.T) {
		// A run on a machine with no config is not a first run of `setup`: the
		// installation it is looking for has a region already, and the place
		// is not a question about it (R6, D3080).
		_, _, err := executeStdin(t, "", "update")
		if err == nil || !strings.Contains(err.Error(), "--region <region>") {
			t.Fatalf("update with no terminal and no region: %v", err)
		}
		if strings.Contains(err.Error(), "--location") {
			t.Errorf("update named the place question: %v", err)
		}
	})
}

// TestALocationThatCreatesNothingIsRefused: --location is the first run's own
// flag, as --rigor beside it is (setupCreates), and a run that creates no
// installation refuses it by name.
//
// Left on the run's options it is not inert. settleLocation turns the place into
// the place's default region — a region the caller never typed — which the
// region-move guard then refuses in the region's own words, printing a --region
// the caller never passed as the fix for the --location they did, and that pair
// is itself refused beside the place it came from; where the default region
// happens to be the installation's own, the answer is accepted and dropped in
// silence (LP4's review).
func TestALocationThatCreatesNothingIsRefused(t *testing.T) {
	refusal := func(t *testing.T, err error, out string) {
		t.Helper()
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("a run that creates no installation took --location: %v\n%s", err, out)
		}
		for _, want := range []string{"--location", "is a first run's flag", "--region <region>", "nothing was written"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal lacks %q: %v", want, err)
			}
		}
		// The flag's own refusal, not the region-move guard's: that one names a
		// --region the caller never passed, and the fix it prints is refused
		// beside the --location that produced it.
		for _, unwanted := range []string{"is not the installation's region", "--region us-east5", "--region europe-west1"} {
			if strings.Contains(err.Error(), unwanted) {
				t.Errorf("the refusal is the region-move guard's (%q): %v", unwanted, err)
			}
		}
	}

	t.Run("an installation whose region is the place's default", func(t *testing.T) {
		// The rig's installation is in us-east5, which is what --location us
		// materializes to: this is the pair that was accepted and dropped in
		// silence before the refusal.
		newInitRig(t)
		out, errOut, err := executeStdin(t, "", "setup", "--location", "us")
		refusal(t, err, out+errOut)
	})

	t.Run("an installation in another place", func(t *testing.T) {
		// europe-west1's place is the EU, so --location us here is the pair the
		// region-move guard used to answer with a --region nobody passed.
		r := newInitRig(t)
		cfg, err := os.ReadFile(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.cfg, []byte(strings.ReplaceAll(string(cfg), "us-east5", "europe-west1")), 0o600); err != nil {
			t.Fatal(err)
		}
		out, errOut, err := executeStdin(t, "", "setup", "--location", "us")
		refusal(t, err, out+errOut)
	})

	t.Run("fugaro update with no project config", func(t *testing.T) {
		// The door creates nothing whether or not an installation is found, and
		// its own question is the region: the refusal is before anything is
		// read, so nothing is asked on the way to it.
		firstRunEnv(t)
		fakeTerminal(t)
		noInstallation(t)
		out, errOut, err := executeStdin(t, "", "update", "--location", "eu")
		refusal(t, err, out+errOut)
		if asked := out + errOut; strings.Contains(asked, regionPrompt) {
			t.Errorf("the run asked its own question on the way to refusing the flag:\n%s", asked)
		}
	})

	t.Run("the flags that stop before the creation", func(t *testing.T) {
		for _, args := range [][]string{
			{"setup", "--config-only", "--location", "us"},
			{"setup", "--print-vars", "--location", "us"},
			{"setup", "--publish-config", "--location", "us"},
			// --forget is the update door's own flag — `fugaro setup --forget`
			// is refused for the door it names — so the pair is met there.
			{"update", "--forget", "--location", "us"},
		} {
			t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
				newInitRig(t)
				out, errOut, err := executeStdin(t, "", args...)
				refusal(t, err, out+errOut)
			})
		}
	})

	t.Run("the answers file's location member", func(t *testing.T) {
		// The file is the same door as the flag (setup_answers.go), so the
		// member is refused in the flag's own sentence — ahead of the rigor
		// answer the document carries beside it, which is the question the place
		// precedes.
		newInitRig(t)
		doc := answersDoc(`"gcp_project":"`+initProject+`"`, `"location":"eu"`, `"name":"aurora"`,
			`"rigor":"pro"`, `"bake_repos":true`)
		out, errOut, err := executeStdin(t, "", "setup", "--answers-file", answersFile(t, doc))
		refusal(t, err, out+errOut)
	})
}

// TestSetupPrintsWhereEachThingGoes is R7: before anything is created the run
// says where each thing it creates will go — one row per location, the things
// that share a place named together on it, the place in its own column and a
// fallback's reason as the parenthetical beside it — and there is nothing to
// answer in it. The rows follow the mapping's own words (place.For), so the
// same facts are on the screen as before the grouping, in fewer lines.
//
// A region in neither place (D3081) is not refused and is not silent either:
// everything it falls back to is on a row above, and the run says in one line
// that the region carries no promise.
func TestSetupPrintsWhereEachThingGoes(t *testing.T) {
	// A first run whose answers all came from flags: the block is the only
	// thing it says about the placement — the budget amount is the one question
	// left after it (Enter takes its suggestion, D2210), and the billing
	// question follows that.
	printed := func(t *testing.T, region string) string {
		t.Helper()
		r, out := wizardRun(t, "\n", &initOptions{
			name:             initProjectName,
			rigor:            string(rigor.Pro),
			cloud:            cloudOptions{gcpProject: initProject, region: region},
			bakeRepos:        true,
			bakeReposChanged: true,
		})
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.Contains(out.String(), whereEachThingGoesIntro) {
			t.Fatalf("a first run in %s printed nothing about where things go:\n%s", region, out)
		}
		return out.String()
	}

	for _, region := range []string{"us-east5", "europe-west1", "us-west8"} {
		t.Run(region, func(t *testing.T) {
			got := printed(t, region)
			m := place.For(region)
			rows := locationBlock(t, got)
			// The mapping as the block has to read it: every thing the
			// installation creates, in the order the block names them, each
			// gathered onto the row of the place it goes to. The three that
			// follow the installation's own region come first, and the four
			// place.For answers after them.
			here := place.Location{Where: m.Region}
			want := []expectedLocationRow{{whats: []string{"jobs", "registry", "runs bucket"}, where: m.Region, reason: here.Reason}}
			for _, row := range []struct {
				what string
				loc  place.Location
			}{
				{"Firestore", m.Firestore},
				{"secrets", m.Secrets},
				{"budget database", m.RealtimeDatabase},
				{"run logs", m.LogBucket},
			} {
				if n := len(want); n > 0 && want[n-1].where == row.loc.Where {
					want[n-1].whats = append(want[n-1].whats, row.what)
					if want[n-1].reason == "" {
						want[n-1].reason = row.loc.Reason
					}
					continue
				}
				want = append(want, expectedLocationRow{whats: []string{row.what}, where: row.loc.Where, reason: row.loc.Reason})
			}
			if len(rows) != len(want) {
				t.Fatalf("%d row(s) for %d location(s):\n%s", len(rows), len(want), got)
			}
			var starts []int
			for i, row := range rows {
				if wantRow := strings.Join(want[i].whats, ", "); row.whats != wantRow {
					t.Errorf("row %d names %q, want %q:\n%s", i, row.whats, wantRow, got)
				}
				if row.where != want[i].where {
					t.Errorf("%s goes to %q, want %q:\n%s", row.whats, row.where, want[i].where, got)
				}
				if row.reason != want[i].reason {
					t.Errorf("%s's reason is %q, want %q:\n%s", row.whats, row.reason, want[i].reason, got)
				}
				// The reason is the parenthetical at the end of its own row and
				// never a line under it: a reader has to be able to tell what is
				// where from what is why on one line.
				switch {
				case want[i].reason == "" && row.rest != "":
					t.Errorf("%s's row carries %q, and this place falls nowhere: %q", row.whats, row.rest, row.raw)
				case want[i].reason != "" && row.rest != "("+want[i].reason+")":
					t.Errorf("%s's row ends in %q, want its reason as one parenthetical %q: %q", row.whats, row.rest, "("+want[i].reason+")", row.raw)
				}
				starts = append(starts, row.at)
			}
			// The locations are a column: every row's place starts where the
			// first row's does, so the reasons after them do too.
			for i, at := range starts {
				if at != starts[0] {
					t.Errorf("row %d's place starts at column %d, row 0's at %d:\n%s", i, at, starts[0], got)
				}
			}
			// The scheduler is not one of the things that follow the region:
			// its own region is gcp.SchedulerRegion's answer, which for the US
			// default is us-east4 rather than us-east5 (F3), and naming it in a
			// row that is the region's own would be a fallback described as the
			// region.
			if strings.Contains(got[strings.Index(got, whereEachThingGoesIntro):], "scheduler") {
				t.Errorf("the block claims the scheduler, whose region is not the region's:\n%s", got)
			}
			carries := m.Place == place.None
			if carries != strings.Contains(got, "carries no promise") {
				t.Errorf("a region in %s does not say whether it carries a promise:\n%s", m.Place, got)
			}
			// Nothing is asked about it: the block is a reading, and none of
			// its rows is a question.
			for _, row := range rows {
				if strings.Contains(row.raw, "[") || strings.HasSuffix(strings.TrimSpace(row.raw), ":") {
					t.Errorf("the run asked a question about the placement: %q", row.raw)
				}
			}
		})
	}
}

// expectedLocationRow is one row of the mapping as the test expects the
// block to draw it: the things gathered on it, the place and its reason.
type expectedLocationRow struct {
	whats  []string
	where  string
	reason string
}

// locationBlockRow is one row of the mapping as the test reads it back: the
// things gathered on it, the place in its own column, the reason in the
// parenthetical at its end, and where in the raw line the place starts.
type locationBlockRow struct {
	raw    string
	whats  string
	where  string
	reason string
	rest   string
	at     int
}

// locationRowRE is one row of the block: what goes where, two or more spaces,
// and the place.
var locationRowRE = regexp.MustCompile(`^(\S.*?)\s{2,}(\S+)$`)

// locationBlock reads the rows of the block back out of a run's output: the
// lines under the heading up to the first one that is not a row. A row is the
// things, two or more spaces, the place — and, where it has one, two or more
// spaces and the reason in brackets.
func locationBlock(t *testing.T, out string) []locationBlockRow {
	t.Helper()
	rest := out[strings.Index(out, whereEachThingGoesIntro)+len(whereEachThingGoesIntro):]
	var rows []locationBlockRow
	for _, line := range strings.Split(strings.TrimPrefix(rest, "\n"), "\n") {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		row := locationBlockRow{raw: line}
		body := strings.TrimPrefix(line, "  ")
		if i := strings.Index(body, "("); i >= 0 {
			row.rest = strings.TrimRight(body[i:], " ")
			row.reason = strings.TrimSuffix(strings.TrimPrefix(row.rest, "("), ")")
			body = strings.TrimRight(body[:i], " ")
		}
		m := locationRowRE.FindStringSubmatch(body)
		if m == nil {
			// The line about a region that carries no promise, or the next
			// block: the rows ended.
			break
		}
		row.whats, row.where = m[1], m[2]
		row.at = len(body) - len(m[2])
		rows = append(rows, row)
	}
	return rows
}

// promptLine is the question itself: the line the wizard prints above the entry
// (the question's own name, with the suggestion in brackets) and the entry's
// "Type …: " under it, up to the colon it stops at. The run goes on writing on
// that same line (the billing note, here), and a golden holds the question
// rather than what follows it.
// regionPrompt is the region question's own prompt. It is `fugaro update`'s
// line rather than a row of setupQuestions — the setup door asks the place
// instead (LP4) — so its label is the one wizard_stage.go writes at the
// prompt, spelled here.
const regionPrompt = "Region: "

// askedPrompt is the start of the line a question's prompt prints: the row's
// label and, where the row has one, what it says about the answer after it
// (Style.Ask). The suggestion — what Enter takes — is drawn after this, right
// before the colon the answer is typed at, so this is the part of the line that
// says which question is being asked.
//
// It is what a check that a question was, or was not, asked reads. The row's
// `what` is the question in a sentence and belongs to the refusals a run with
// no terminal prints, so an output never carries it: a question is one line,
// asked once, and its line is built from the row's own label.
func askedPrompt(flag string) string {
	q := questionFor(flag)
	if q.hint == "" {
		return q.label
	}
	return q.label + ": " + q.hint
}

// promptLine is one question's own line as the terminal shows it: what out
// holds from label up to until, which is the next thing the run says after the
// answer's colon, without the spaces a prompt leaves there. The question is one
// line, suggestion included — "Location: US, EU or a region [us]:" — and the
// answers of a scripted run are not echoed, so the questions run into one
// another in the captured output and until is what ends this one.
func promptLine(t *testing.T, out, label, until string) string {
	t.Helper()
	i := strings.Index(out, label)
	if i < 0 {
		t.Fatalf("no prompt %q in:\n%s", label, out)
	}
	rest := out[i:]
	if j := strings.Index(rest, until); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimRight(rest, " ")
}

// trimTrailingSpaces is out without the spaces a prompt writes after its colon
// (the cursor's place, not the question): a golden carries no trailing
// whitespace.
func trimTrailingSpaces(out string) string {
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

// `update` on a machine with no local config takes the project from the
// checkout and asks nothing; `setup` still takes neither.
func TestUpdateTakesTheInstallationFromTheCheckout(t *testing.T) {
	firstRunEnv(t)
	t.Cleanup(checkoutNamedProjects.Clear)
	testutil.IsolateGit(t)
	testutil.Git(t, ".", "init", "-q")
	if err := os.WriteFile("fugaro.yaml", []byte("version: 2\nproject: aurora\ngcp_project: aurora-gcp-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noTerminal(t)
	old := sharedFetch
	t.Cleanup(func() { sharedFetch = old })
	sharedFetch = func(_ context.Context, _ func(string) string, _ time.Time, name, gcp string) (*localcfg.Config, string, error) {
		return &localcfg.Config{Name: name, GCPProject: gcp, Region: "europe-west4"}, "", nil
	}
	oldOwned := ownedInstallationName
	t.Cleanup(func() { ownedInstallationName = oldOwned })
	ownedInstallationName = func(context.Context, *localcfg.Config) (string, error) { return "aurora", nil }
	var out strings.Builder
	var r *initRun
	// --name and --project saying the checkout's own project ask nothing either.
	for _, o := range []initOptions{{}, {name: "aurora"}, {cloud: cloudOptions{project: "aurora"}}} {
		o.door = updateDoor.name
		r = &initRun{o: &o, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		if c := r.o.cloud; r.o.name != "aurora" || c.gcpProject != "aurora-gcp-1" || c.region != "europe-west4" {
			t.Errorf("name %q, cloud %+v\n%s", r.o.name, c, out.String())
		}
		// The file alone named the project, which the installation stage
		// answers for where the installation is not there (#6929).
		if !r.projectFromCheckout {
			t.Errorf("a project taken from the checkout is not recorded as such")
		}
	}
	// A bucket that is not the project's is refused, with the cause.
	ownedInstallationName = func(context.Context, *localcfg.Config) (string, error) { return "", errors.New("not yours") }
	r = &initRun{o: &initOptions{door: updateDoor.name}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err == nil || !strings.Contains(err.Error(), "not yours") || r.o.cloud.gcpProject != "" {
		t.Errorf("foreign bucket: %v %q", err, r.o.cloud.gcpProject)
	}

	// Runs the file must not steer: none fetches, even where a fetch would fail.
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		t.Error("fetched")
		return nil, "", errors.New("nothing published")
	}
	for name, o := range map[string]initOptions{
		"forget":        {forget: true},
		"firebase":      {firebase: "aurora-gcp-1"},
		"budget":        {budget: 100},
		"print-vars":    {printVars: true},
		"runs-bucket":   {runsBucket: "fugaro-runs-custom"},
		"both flags":    {cloud: cloudOptions{gcpProject: "aurora-gcp-1", region: "us-east5"}},
		"other name":    {name: "borealis"},
		"other project": {cloud: cloudOptions{gcpProject: "other-gcp-1"}},
	} {
		o.door = updateDoor.name
		r = &initRun{o: &o, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		if taken, err := r.takeCheckoutInstallation(t.Context()); taken || err != nil || r.projectFromCheckout {
			t.Errorf("%s: taken %v, %v, from the checkout %v", name, taken, err, r.projectFromCheckout)
		}
	}

	r = &initRun{o: &initOptions{door: setupDoor.name}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	if err := r.gatherInputs(t.Context()); err == nil || r.o.cloud.gcpProject != "" {
		t.Errorf("setup took the checkout's project: %v %q", err, r.o.cloud.gcpProject)
	}
}

// A --gcp-project that is not the checkout's is refused before anything is
// asked or written.
func TestSetupAndUpdateRefuseAnotherGCPProjectThanTheCheckouts(t *testing.T) {
	firstRunEnv(t)
	testutil.IsolateGit(t)
	testutil.Git(t, ".", "init", "-q")
	if err := os.WriteFile("fugaro.yaml", []byte("version: 2\nproject: aurora\ngcp_project: aurora-gcp-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noTerminal(t)
	for _, door := range []string{setupDoor.name, updateDoor.name} {
		o := &initOptions{door: door, name: "aurora", cloud: cloudOptions{gcpProject: "other-gcp-1", region: "us-east5"}}
		r := &initRun{o: o, w: io.Discard, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		if err := r.gatherInputs(t.Context()); err == nil || !strings.Contains(err.Error(), "fix that line or the ID") {
			t.Errorf("%s: %v", door, err)
		}
	}
}
