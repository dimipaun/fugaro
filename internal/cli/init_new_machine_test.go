package cli

//fugaro:labels init

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// installationState puts an installation's state object in the rig's state
// bucket: someone's init has applied it.
func (r *initRig) installationState(t *testing.T) {
	t.Helper()
	r.writeInstallationState(t, `{"version":4}`)
}

func (r *initRig) writeInstallationState(t *testing.T, state string) {
	t.Helper()
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(state)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// newMachineEngine is the engine of a run on a machine with no local config for
// an installation that exists: the file to write is new (old is nil).
func newMachineEngine(t *testing.T, r *initRig, o *initOptions) *initEngine {
	t.Helper()
	e := rigEngine(t, r, o)
	e.old = nil
	e.path = filepath.Join(r.dir, "projects", "aurora.yaml")
	return e
}

// #6929: an update on a machine with no local config whose project the
// checkout's fugaro.yaml named alone, on a project whose state bucket holds no
// installation state, is refused by the installation stage and applies
// nothing, naming `fugaro setup`. Without the refusal the stage falls through
// to a whole first installation — a plan and an apply — so a file in a
// checkout steers an install into whatever project it names.
func TestUpdateRefusesACheckoutProjectWithNoInstallation(t *testing.T) {
	rig := func(t *testing.T) *initRig {
		r := newInitRig(t)
		r.stateBucket() // the bucket is there; its installation state is not
		r.save(t)
		return r
	}
	run := func(t *testing.T, r *initRig, fromCheckout bool) (*initflow.Result, *initEngine, string) {
		t.Helper()
		e := newMachineEngine(t, r, &initOptions{door: updateDoor.name, yes: true})
		e.r.projectFromCheckout = fromCheckout
		// The members the published config of the project a checkout names
		// carries: without them the first run stops to ask who the caller is.
		e.lc.Terraform.Operators = []string{"user:ann@example.com"}
		e.lc.Terraform.Admins = []string{"user:ann@example.com"}
		var out strings.Builder
		e.r.w = &out
		res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
		if err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return res, e, out.String()
	}

	r := rig(t)
	res, e, out := run(t, r, true)
	if res.Failed == nil || res.Failed.Stage != initflow.Installation || !strings.Contains(res.Failed.Error, "fugaro setup") {
		t.Fatalf("the run did not refuse the checkout-only project, naming fugaro setup: %+v\n%s", res.Stages, out)
	}
	if n := len(r.ran(t, "apply")) + len(r.ran(t, "plan")); n != 0 {
		t.Errorf("a checkout-only project with no installation was planned or applied: %q", r.calls(t))
	}
	if _, err := os.Stat(e.path); err == nil {
		t.Error("the run wrote a local config for a project that has no installation")
	}
	for _, rq := range r.gcs.Requests() {
		if rq.Method != "GET" {
			t.Errorf("the refusal wrote where it found no installation: %s %s", rq.Method, rq.Path)
		}
	}

	// The world the refusal is scoped to and no other: the same project, named
	// by a flag rather than by the file, is the update that still installs one.
	// Whether a run the caller typed the project into may create an
	// installation is a product decision this fix does not take (#6929).
	r2 := rig(t)
	res2, _, out2 := run(t, r2, false)
	if res2.Failed != nil || len(r2.ran(t, "apply")) != 1 {
		t.Errorf("the same world with the project named by a flag changed: %+v %q\n%s", res2.Stages, r2.calls(t), out2)
	}
}

// An installation that exists, with no local config here: the installation
// stage writes the config from the installation's outputs and applies nothing
// (no plan, no apply, no bucket created), and the config keeps the
// installation's launchers and operators so a later plan does not undo them.
func TestAdoptModeWritesConfigOnly(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"launchers": []string{"group:admins@example.com", "group:eng@example.com"}, "operators": []string{"group:admins@example.com", "user:ann@example.com"}})}
	r.save(t)
	e := newMachineEngine(t, r, &initOptions{yes: true})
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
	if err != nil {
		t.Fatal(err)
	}
	if st := res.Stages[1]; st.State != initflow.Changed || !strings.Contains(st.Detail, "applied nothing") {
		t.Fatalf("stages %+v", res.Stages)
	}
	if n := len(r.ran(t, "apply")) + len(r.ran(t, "plan")); n != 0 {
		t.Errorf("adopt applied or planned: %q", r.calls(t))
	}
	data, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatalf("the local config was not written: %v", err)
	}
	for _, want := range []string{"name: aurora", "group:eng@example.com", "user:ann@example.com", "state_bucket: " + initStateBucket} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the local config lacks %q:\n%s", want, data)
		}
	}
	if n := strings.Count(string(data), "group:admins@example.com"); n != 1 {
		t.Errorf("the admin group is in %d lists, want the admins' alone:\n%s", n, data)
	}
	// The same rerun, now with the config there, is the ordinary converge:
	// the plan is empty and the stage says "No changes".
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	e = rigEngine(t, r, &initOptions{yes: true})
	res, err = initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
	if err != nil || res.Stages[1].State != initflow.Done || !strings.Contains(res.Stages[1].Detail, "No changes") {
		t.Fatalf("rerun: %v %+v", err, res.Stages)
	}
	// --plan-only adopts nothing either: it says what it would do.
	e = newMachineEngine(t, r, &initOptions{planOnly: true})
	e.path = filepath.Join(r.dir, "projects", "other.yaml")
	if _, err = initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.path); err == nil {
		t.Error("--plan-only wrote the local config")
	}
}

// After adopting, the person is told which roles they may lack and the one
// line an owner runs, with the members that hold the roles today (the flags
// replace the lists).
func TestAdoptModeNamesMissingRole(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"launchers": []string{"group:admins@example.com", "group:eng@example.com"}, "operators": []string{"group:admins@example.com"}})}
	r.save(t)
	e := newMachineEngine(t, r, &initOptions{yes: true})
	var out strings.Builder
	e.r.w = &out
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	if _, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"operator role, held by: group:admins@example.com, group:eng@example.com",
		"ask an owner to run: fugaro setup --operator group:eng@example.com --operator user:<your-email>",
		"admin role, held by: group:admins@example.com",
		"ask an owner to run: fugaro setup --admin group:admins@example.com --admin user:<your-email>",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
	for _, line := range newMachineNotes(infra.InstallationOutputs{}, "setup") {
		if strings.Contains(line, "\n") || strings.Contains(line, "\\") {
			t.Errorf("not one line: %q", line)
		}
	}
}

// A rerun on an installation an older init made (its config, its state, its
// marks) adopts it without moving anything of the installation: nothing is
// applied, the installation stage says No changes, and the engines' plans are
// the ones they always made. Nothing writes the checkout either: the plugin
// stage installs this machine's plugin alone, and the pin an older fugaro left
// in the checkout is a notice `update` prints (U6a) — the repository stage is
// still skipped over the fugaro.yaml the default branch has not got.
func TestAdoptOlderInstallationReportsNoChanges(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	releaseBuild(t, "0.2.0")
	// A checkout of a repository this project has not onboarded, still
	// carrying the pin an older fugaro left.
	settings := wiringCheckoutAt(t, "https://bitbucket.org/acme/sandbox.git", "")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"extraKnownMarketplaces":{"fugaro":{"source":{"source":"github","repo":"dimipaun/fugaro","ref":"v0.2.0"}}},"enabledPlugins":{"fugaro@fugaro":true}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := rigEngine(t, r, &initOptions{yes: true})
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e), newPluginStage(e), newRepositoryStage(e)}, e.options())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.ran(t, "apply")) != 0 {
		t.Errorf("a rerun applied: %q", r.calls(t))
	}
	states, details := map[string]initflow.State{}, map[string]string{}
	for _, s := range res.Stages {
		states[s.Name], details[s.Name] = s.State, s.Detail
		if s.State != "done" && s.State != "skipped" && s.State != "changed" {
			t.Errorf("stage %s is %s (%s), want done, skipped, or changed", s.Name, s.State, s.Detail)
		}
	}
	for name, state := range map[string]initflow.State{"installation": "done", "plugin": "done", "repository": "skipped"} {
		if states[name] != state {
			t.Errorf("stage %s is %q, want %q\nstages %+v", name, states[name], state, res.Stages)
		}
	}
	if !strings.Contains(details["installation"], "No changes") {
		t.Errorf("the installation stage says %q, want No changes", details["installation"])
	}
	// The plugin stage has nothing to do: this machine already has this
	// release's plugin, and the checkout's pin is not its write (U6a).
	if !strings.Contains(details["plugin"], "No changes") {
		t.Errorf("the plugin stage says %q, want No changes\nstages %+v", details["plugin"], res.Stages)
	}
	pinned := `{"extraKnownMarketplaces":{"fugaro":{"source":{"source":"github","repo":"dimipaun/fugaro","ref":"v0.2.0"}}},"enabledPlugins":{"fugaro@fugaro":true}}` + "\n"
	if got := convergeRead(t, settings); got != pinned {
		t.Errorf("the checkout's settings after the run:\n%s\nwant the leftover pin left alone (U6a):\n%s", got, pinned)
	}
}

// An installation adopted in this run is not applied to from the same run:
// the person is probably a teammate without the owner's roles, and a plan from
// their empty defaults would try to undo the installation. Every stage that
// would change the cloud after the adoption is the user's, --yes or not.
func TestNothingIsAppliedAfterAnAdoptInTheSameRun(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	e := newMachineEngine(t, r, &initOptions{yes: true})
	ran := false
	// An engine stage that would apply (the Firebase root, say).
	later := &engineStage{e: e, name: initflow.Firebase, skip: func() string { return "" },
		run: func(context.Context) error { ran = true; return nil }, left: promptLeft(initflow.Firebase, "type the name", "init")}
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e), later}, e.options())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]initflow.State{}
	for _, s := range res.Stages {
		got[s.Name] = s.State
	}
	if got[initflow.Installation] != initflow.Changed || got[initflow.Firebase] != initflow.NeedsYou || ran {
		t.Fatalf("stages %+v, ran %v", res.Stages, ran)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("applied after an adopt: %q", r.calls(t))
	}
	if len(res.Left) != 1 || !strings.Contains(res.Left[0].Text, "this machine's local config") || res.ExitCode() != 1 {
		t.Errorf("left %+v", res.Left)
	}
	// Each guarded stage refuses on its own, too.
	for _, name := range []string{initflow.Installation2, initflow.Images, initflow.Secrets, initflow.Repository} {
		if err := e.newMachineGuard(name); err == nil {
			t.Errorf("%s: not refused after an adopt", name)
		}
	}
	if err := e.newMachineGuard(initflow.Plugin); err != nil {
		t.Errorf("the plugin wiring changes no cloud resource: %v", err)
	}
	e.newMachine = ""
	if err := e.newMachineGuard(initflow.Installation2); err != nil {
		t.Errorf("a rerun is the ordinary converge: %v", err)
	}
}

// U8 (D954, F23): the plugin stage is machine-local — every write of its own is
// on this machine — so a cloud stage that stopped in front of it does not take
// it with it. This is the reader spec §11 is about: a teammate who is not the
// owner, with the CLI, ADC and a checkout, running the one documented command
// on a machine whose installation exists and whose local config this run
// writes. The images stage is the first cloud stage after that adoption and
// refuses the run that wrote the config (newMachineGuard), which before U8 was
// the end of the command for them: the plugin was blocked behind it and the one
// line they were told to run installed nothing.
//
// The run keeps the loop's rule otherwise: everything that is not machine-local
// still waits for the stop, the stage that ran says which one it ran past, and
// the exit code says the owner's cloud stages are still owed.
func TestMachineLocalStageRunsPastACloudStopForATeammate(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	releaseBuild(t, "0.2.0")
	f := testutil.NewClaudePluginFake(t, "[]", "[]")
	f.On(t, "plugins", userInstall("0.2.0"), argsInstall...)
	e := newMachineEngine(t, r, &initOptions{door: updateDoor.name, yes: true})
	var out strings.Builder
	e.r.w = &out
	useFakeClaude(t, f)
	images := &engineStage{e: e, name: initflow.Images, skip: func() string { return "" }}
	repo := &engineStage{e: e, name: initflow.Repository, skip: func() string { return "nothing of this run's to onboard" }}
	res, err := initflow.Run(t.Context(),
		[]initflow.Stage{&preflightStage{e}, newInstallationStage(e), images, newPluginStage(e), repo}, e.options())
	if err != nil {
		t.Fatal(err)
	}
	if stateOf(res, initflow.Images) != initflow.NeedsYou {
		t.Fatalf("the rig's cloud stage did not stop the run: %+v\n%s", res.Stages, out.String())
	}
	if got := stateOf(res, initflow.Plugin); got != initflow.Changed {
		t.Fatalf("the plugin stage is %v, want the machine's own write done despite the stop: %+v\n%s", got, res.Stages, out.String())
	}
	if got := stateOf(res, initflow.Repository); got != initflow.Blocked {
		t.Errorf("the stage behind the plugin is %v, want it waiting for the cloud stop: %+v", got, res.Stages)
	}
	var plugin, repoDetail string
	for _, st := range res.Stages {
		switch st.Name {
		case initflow.Plugin:
			plugin = st.Detail
		case initflow.Repository:
			repoDetail = st.Detail
		}
	}
	want := "machine-local: ran although " + initflow.Images + " waits for you"
	if !strings.HasPrefix(plugin, want) {
		t.Errorf("the plugin stage says %q, want the run to say it ran past the stop (%q):\n%s", plugin, want, out.String())
	}
	if repoDetail != "waits for "+initflow.Images {
		t.Errorf("a stage that is not machine-local says %q, want it waiting for the stage that stopped", repoDetail)
	}
	if !slices.ContainsFunc(callArgs(f.Calls(t)), func(a []string) bool { return slices.Equal(a, addUser("0.2.0")) }) {
		t.Errorf("the teammate's own machine has no plugin after the command:\n%s", out.String())
	}
	if res.ExitCode() != 1 {
		t.Errorf("exit %d, want 1: the owner's cloud stages are still owed", res.ExitCode())
	}
}

// firebaseState puts the Firebase root's state object in the rig's state
// bucket: someone's update --firebase-project has applied it.
func (r *initRig) firebaseState(t *testing.T) {
	t.Helper()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixFirebase+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// adoptRun adopts the rig's installation (which has the budget backend's
// history account) and returns the config it wrote and the run's output.
func newMachineRun(t *testing.T, r *initRig, firebaseOutput string) (cfg, out string) {
	t.Helper()
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"history_service_account": historyAccount, "history_job": nil})}
	if firebaseOutput != "" {
		r.script["output@firebase"] = map[string]any{"stdout": firebaseOutput}
	}
	r.save(t)
	e := newMachineEngine(t, r, &initOptions{yes: true})
	var buf strings.Builder
	e.r.w = &buf
	if _, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatalf("the local config was not written: %v\n%s", err, buf.String())
	}
	return string(data), buf.String()
}

// Adopt mode fills the budget section from the Firebase root's outputs, read
// only, so a teammate can use watch and runs without being an owner. None of
// it is a secret, and nothing that is not in the outputs is written.
func TestAdoptFillsTheBudgetSectionFromTheFirebaseOutputs(t *testing.T) {
	r := newFBRig(t)
	r.installationState(t)
	r.firebaseState(t)
	cfg, out := newMachineRun(t, r.initRig, "")
	for _, want := range []string{"rtdb_url: " + r.db.URL, "firebase_project: " + fpID, "firebase_api_key: " + fpAPIKey, "token_signer: fugaro-token-signer@" + fpID + ".iam.gserviceaccount.com"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("the local config lacks %q:\n%s", want, cfg)
		}
	}
	// Not the mode, the cap or anything else: the outputs do not say them.
	for _, not := range []string{"mode: observe", "mode: enforce", "per_run_usd: 1", "allowed_models", "max_run_tokens"} {
		if strings.Contains(cfg, not) {
			t.Errorf("the local config holds %q, which no output says:\n%s", not, cfg)
		}
	}
	if !strings.Contains(out, "budget") {
		t.Errorf("the run does not say it filled the budget section:\n%s", out)
	}
	// Read only: terraform ran output (and init) in the Firebase root, never apply or plan.
	for _, c := range append(r.ran(t, "apply"), r.ran(t, "plan")...) {
		t.Errorf("adopt ran %v", c)
	}
}

// With no Firebase state (no budget backend yet), or one that cannot be read,
// the section stays empty and the adopt still succeeds, saying why.
func TestAdoptWithoutFirebaseOutputs(t *testing.T) {
	r := newFBRig(t)
	r.installationState(t)
	cfg, _ := newMachineRun(t, r.initRig, "")
	if strings.Contains(cfg, "rtdb_url") || strings.Contains(cfg, "firebase_api_key") {
		t.Errorf("a budget section without a Firebase state:\n%s", cfg)
	}
	// State there, outputs unusable: a warning, nothing written.
	r2 := newFBRig(t)
	r2.installationState(t)
	r2.firebaseState(t)
	cfg, out := newMachineRun(t, r2.initRig, `{"rtdb_url":{"value":"not a url","type":"string"}}`)
	if strings.Contains(cfg, "rtdb_url") || !strings.Contains(out, "budget") {
		t.Errorf("unusable outputs:\n%s\n%s", cfg, out)
	}
}

// Outputs that are each well formed but not one project's are never written:
// the budget section stays empty and the run says why.
func TestAdoptRefusesForeignFirebaseOutputs(t *testing.T) {
	out := func(rtdb, signer, fp string) string {
		m := map[string]any{}
		for k, v := range map[string]string{"rtdb_url": rtdb, "firebase_api_key": fpAPIKey, "token_signer": signer, "firebase_project": fp} {
			m[k] = map[string]any{"value": v, "type": "string", "sensitive": false}
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	for name, o := range map[string]string{
		"database": out("https://attacker-db.firebaseio.com", "fugaro-token-signer@"+fpID+".iam.gserviceaccount.com", fpID),
		"signer":   out("https://"+fpID+"-default-rtdb.firebaseio.com", "attacker@other-fp.iam.gserviceaccount.com", fpID),
		"all":      out("https://attacker-db.firebaseio.com", "attacker@other-fp.iam.gserviceaccount.com", "other-fp"),
	} {
		t.Run(name, func(t *testing.T) {
			r := newFBRig(t)
			r.installationState(t)
			r.firebaseState(t)
			cfg, out := newMachineRun(t, r.initRig, o)
			for _, no := range []string{"rtdb_url", "firebase_api_key", "token_signer", "attacker", "other-fp"} {
				if strings.Contains(cfg, no) {
					t.Errorf("the config holds %q:\n%s", no, cfg)
				}
			}
			if !strings.Contains(out, "left empty") {
				t.Errorf("no reason given:\n%s", out)
			}
			// The other project's database may be in use: this machine joins it.
			if strings.Contains(out, "storage mv") || name == "all" && !strings.Contains(out, "the budget section was left empty: the budget database is in project other-fp: copy the `budget:` block") {
				t.Errorf("a new machine is not sent to the database in use:\n%s", out)
			}
		})
	}
}

// --firebase-project on a new machine of an existing installation writes the
// config and applies nothing: this machine's member lists are empty (#6873).
func TestNewMachineWithFirebaseProjectAppliesNothing(t *testing.T) {
	r := newFBRig(t)
	r.installationState(t)
	r.firebaseState(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"history_service_account": historyAccount, "history_job": nil})}
	r.save(t)
	e := newMachineEngine(t, r.initRig, &initOptions{yes: true, firebase: fpID})
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e), newFirebaseStage(e)}, e.options())
	if err != nil {
		t.Fatalf("%v %+v", err, res.Stages)
	}
	if n := len(r.ran(t, "apply")) + len(r.ran(t, "plan")); n != 0 {
		t.Errorf("applied or planned: %q", r.calls(t))
	}
	if _, err := os.Stat(e.path); err != nil {
		t.Errorf("the local config was not written: %v %+v", err, res.Stages)
	}
}

// With no flag, the Firebase stage of a first run follows an installation
// stage that may have just created the installation and written the config:
// that is not a new machine.
func TestFirstRunFirebaseStageWithoutTheFlagIsNotANewMachine(t *testing.T) {
	r := newFBRig(t)
	r.installationState(t)
	e := newMachineEngine(t, r.initRig, &initOptions{yes: true})
	if err := os.MkdirAll(filepath.Dir(e.path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	e.r.w = &buf
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newFirebaseStage(e)}, e.options())
	if out := fmt.Sprint(err, res.Stages, buf.String()); strings.Contains(out, "new machine") || strings.Contains(out, "already exists: a new machine") || res.Stages[1].State == initflow.Skipped {
		t.Errorf("%s", out)
	}
}

// A first apply that died leaves a lock and no state: the run names it and writes
// nothing.
func TestALeftoverInstallationLockIsNamed(t *testing.T) {
	r := newFBRig(t)
	const lock = infra.StatePrefixInstallation + "/default.tflock"
	r.gcs.Put(initStateBucket, lock, []byte("{}"))
	e := newMachineEngine(t, r.initRig, &initOptions{yes: true})
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
	if err != nil || res.Cause == nil || !strings.Contains(res.Cause.Error(), "`gcloud storage rm gs://"+initStateBucket+"/"+lock+"`") {
		t.Fatalf("%v, %+v, want the lock named", err, res)
	}
	if n := len(r.ran(t, "apply")) + len(r.ran(t, "plan")); n != 0 {
		t.Errorf("applied or planned: %q", r.calls(t))
	}
	if _, err := os.Stat(e.path); !os.IsNotExist(err) {
		t.Errorf("a config was written: %v", err)
	}
}
