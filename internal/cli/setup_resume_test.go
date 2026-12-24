package cli

//fugaro:labels setup

import (
	"bufio"
	"cmp"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const resumeMember = "user:dev@example.com"

// pendingEngine is a creating first run's engine at the installation stage:
// no config yet, the project created by this run, a spec holding the members.
func pendingEngine(t *testing.T, r *initRig) *initEngine {
	t.Helper()
	e := rigEngine(t, r, &initOptions{door: setupDoor.name, createProject: true, operators: []string{resumeMember}, admins: []string{resumeMember}, operatorsChanged: true, adminsChanged: true})
	e.old = nil
	e.path = filepath.Join(t.TempDir(), "projects", initProjectName+".yaml")
	e.r.res.Created = e.lc.GCPProject
	spec, err := installOptions(e.r.o, e.lc)
	if err != nil {
		t.Fatal(err)
	}
	e.spec = spec
	return e
}

func TestSetupResumesWithNoPause(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.writeFirstApplyPending()
	if e.r.beforeFirstApply == nil {
		t.Fatal("a creating first run armed no write before its apply")
	}
	if err := e.r.beforeFirstApply(); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.SetupPending != "installation" || len(lc.Terraform.Operators) != 1 || len(lc.Terraform.Admins) != 1 {
		t.Errorf("the pre-apply config holds setup_pending=%q operators=%v admins=%v", lc.SetupPending, lc.Terraform.Operators, lc.Terraform.Admins)
	}
}

func TestSetupPlanOnlyWritesNoPending(t *testing.T) {
	for name, tc := range map[string]func(*initEngine){
		"plan-only":                          func(*initEngine) {},
		"a project this setup never created": func(e *initEngine) { e.r.res.Created = "" },
		"a complete config":                  func(e *initEngine) { e.old = []byte("name: x\n") },
	} {
		e := pendingEngine(t, newInitRig(t))
		e.r.o.planOnly = true
		tc(e)
		e.writeFirstApplyPending()
		if e.r.beforeFirstApply != nil {
			t.Errorf("%s: a write is armed before the apply", name)
		}
	}
}

// resumeEngine is the engine of a rerun over a config carrying the mark.
func resumeEngine(t *testing.T, r *initRig, door, mark string) *initEngine {
	t.Helper()
	e := rigEngine(t, r, &initOptions{door: door})
	e.lc.SetupPending = mark
	e.old = []byte("setup_pending: " + mark + "\n")
	if err := e.setupCloud(t.Context()); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestSetupResumesAFailedFirstApply(t *testing.T) {
	e := resumeEngine(t, forgetRig(t), setupDoor.name, "billing")
	e.r.resumedCreation = "true"
	e.r.o.operators, e.r.o.operatorsChanged = []string{resumeMember}, true
	spec, err := installOptions(e.r.o, e.lc)
	if err != nil {
		t.Fatal(err)
	}
	e.spec = spec
	e.path = filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(e.path, e.old, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.resumesFirstApply(t.Context()); err != nil || !ok {
		t.Fatalf("resumes = %v, %v", ok, err)
	}
	e.writeFirstApplyPending()
	if e.r.beforeFirstApply == nil {
		t.Fatal("a rerun of a billing pause armed no write before its apply")
	}
	if err := e.r.beforeFirstApply(); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(e.path)
	if err != nil || lc.SetupPending != "installation" || len(lc.Terraform.Operators) != 1 {
		t.Errorf("the rerun's pre-apply config (%v): pending %q operators %v", err, lc.SetupPending, lc.Terraform.Operators)
	}
}

func TestSetupResumeKeepsTheFirstRunsMembers(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.writeFirstApplyPending()
	if err := e.r.beforeFirstApply(); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := installOptions(&initOptions{door: setupDoor.name}, lc)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Launchers) != 1 || spec.Launchers[0] != resumeMember || len(spec.Operators) != 1 || spec.Operators[0] != resumeMember {
		t.Errorf("a rerun with no flags applies launchers %v admins %v, want the first run's %s", spec.Launchers, spec.Operators, resumeMember)
	}
}

func TestSetupResumeWithFirebaseProject(t *testing.T) {
	e := resumeEngine(t, forgetRig(t), setupDoor.name, "installation")
	e.r.o.firebase = "fb-proj"
	e.r.resumedCreation = "true"
	if ok, err := e.resumesFirstApply(t.Context()); err != nil || !ok {
		t.Errorf("the Firebase twin does not resume: %v, %v", ok, err)
	}
}

func TestSetupNewMachineStillWritesConfigOnly(t *testing.T) {
	e := resumeEngine(t, forgetRig(t), setupDoor.name, "")
	e.r.resumedCreation = "true"
	if ok, err := e.resumesFirstApply(t.Context()); err != nil || ok {
		t.Errorf("a config with no mark resumes: %v, %v", ok, err)
	}
}

func TestUpdateOnAPendingConfigNamesSetup(t *testing.T) {
	e := resumeEngine(t, forgetRig(t), updateDoor.name, "installation")
	e.r.resumedCreation = "true"
	if _, err := e.resumesFirstApply(t.Context()); err == nil || !strings.Contains(err.Error(), "fugaro setup") {
		t.Errorf("update over a pending config: %v", err)
	}
}

func TestSetupPendingOnAMarkedProjectConvergesAsUpdate(t *testing.T) {
	e := resumeEngine(t, newInitRig(t), setupDoor.name, "installation")
	e.path = filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(e.path, e.old, 0o600); err != nil {
		t.Fatal(err)
	}
	e.r.resumedCreation = "true"
	if ok, err := e.resumesFirstApply(t.Context()); err != nil || !ok || e.lc.SetupPending != "" {
		t.Fatalf("resumes = %v, %v, pending %q", ok, err, e.lc.SetupPending)
	}
	if b, _ := os.ReadFile(e.path); strings.Contains(string(b), "setup_pending") {
		t.Errorf("the stale mark is still in the file:\n%s", b)
	}
}

func TestAnArmedWriteIsConsumedByTheFirstRootCall(t *testing.T) {
	r := newInitRig(t)
	fakeTerminal(t)
	r.stateBucket()
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name})
	if err := e.setup(t.Context()); err != nil {
		t.Fatal(err)
	}
	fired := 0
	e.r.beforeFirstApply = func() error { fired++; return nil }
	if _, _, err := e.r.installRoot(t.Context(), e.c, e.t, e.wd, e.lc, e.spec); err != nil {
		t.Fatal(err)
	}
	if e.r.beforeFirstApply != nil {
		t.Error("an empty plan left the write armed for a later root")
	}
	if fired != 0 {
		t.Errorf("an empty plan fired the write %d time(s)", fired)
	}
}

func TestTheInstallationStageArmsTheWrite(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.writeFirstApplyPending()
	if e.r.beforeFirstApply == nil {
		t.Fatal("not armed")
	}
}

func TestSetupResumeAsksNoAnsweredQuestion(t *testing.T) {
	var out strings.Builder
	r := &initRun{o: &initOptions{createProject: true}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	r.pending = &localcfg.Config{RigorPending: "critical", BudgetPending: &localcfg.BudgetPending{Amount: 50, Currency: "EUR"}}
	s := &wizardStage{r: r}
	if err := s.askRigor(); err != nil {
		t.Fatal(err)
	}
	if err := s.askBudget(); err != nil {
		t.Fatal(err)
	}
	if r.o.rigor != "critical" || r.o.budget != 50 || r.o.budgetCurrency != "EUR" || len(s.a.asked) != 0 {
		t.Errorf("rigor %q budget %d %s asked %v out %q: the paused answers were not taken as they are", r.o.rigor, r.o.budget, r.o.budgetCurrency, s.a.asked, out.String())
	}
}

func TestSetupResumeBudgetReachesAlertAndMarker(t *testing.T) {
	o := &initOptions{createProject: true}
	r := &initRun{o: o, w: &strings.Builder{}, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd(), pending: &localcfg.Config{BudgetPending: &localcfg.BudgetPending{Amount: 50, Currency: "EUR"}}}
	if err := (&wizardStage{r: r}).askBudget(); err != nil {
		t.Fatal(err)
	}
	if n, c := o.budgetFigures(); n != 50 || c != "EUR" {
		t.Errorf("budgetFigures = %d %s, want the carried 50 EUR", n, c)
	}
}

func TestPauseCarriesTheAnswers(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.r.o.rigor, e.r.o.budget, e.r.o.budgetCurrency = "critical", 50, "EUR"
	e.writeFirstApplyPending()
	if err := e.r.beforeFirstApply(); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(e.path)
	if err != nil || lc.RigorPending != "critical" || lc.BudgetPending == nil || lc.BudgetPending.Amount != 50 || lc.BudgetPending.Currency != "EUR" {
		t.Fatalf("the pre-apply config (%v) carries rigor %q budget %+v", err, lc.RigorPending, lc.BudgetPending)
	}
}

func TestWriteConfigClearsBudgetPending(t *testing.T) {
	lc, err := newProjectConfig("aurora", "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	lc.BudgetPending = &localcfg.BudgetPending{Amount: 50, Currency: "EUR"}
	got, _, err := writeIntakeConfig(t, lc, infra.InstallationOutputs{})
	if err != nil {
		t.Fatal(err)
	}
	if got.BudgetPending != nil {
		t.Errorf("budget_pending survives writeConfig: %+v", got.BudgetPending)
	}
}

func TestSetupResumeIgnoresABadCarriedBudget(t *testing.T) {
	for name, b := range map[string]localcfg.BudgetPending{
		"huge": {Amount: 1e12, Currency: "USD"}, "nan": {Amount: math.NaN(), Currency: "USD"},
		"negative": {Amount: -5, Currency: "USD"}, "fractional": {Amount: 5.5, Currency: "USD"},
		"bad currency": {Amount: 50, Currency: "x"},
	} {
		var out strings.Builder
		r := &initRun{o: &initOptions{createProject: true}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd(), pending: &localcfg.Config{BudgetPending: &b}}
		if err := (&wizardStage{r: r}).askBudget(); err != nil {
			t.Fatal(err)
		}
		if r.o.budget != managed.DefaultBudgetAmount || !strings.Contains(out.String(), "budget_pending") {
			t.Errorf("%s: budget %d, out %q: want the default and one warning", name, r.o.budget, out.String())
		}
	}
}

func TestResumeWithNoTerminalTakesTheCarriedRigorOrTheDefault(t *testing.T) {
	for _, carried := range []string{"critical", ""} {
		r := &initRun{o: &initOptions{createProject: true, asJSON: true}, w: &strings.Builder{}, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd(), pending: &localcfg.Config{RigorPending: carried}}
		s := &wizardStage{r: r}
		if err := s.askRigor(); err != nil {
			t.Fatal(err)
		}
		if got := r.o.rigor; got != cmp.Or(carried, string(setupDefaultRigor)) {
			t.Errorf("carried %q: rigor %q", carried, got)
		}
	}
}

func TestPauseCarriesTheAnswersAtBilling(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.r.o.rigor, e.r.o.budget, e.r.o.budgetCurrency = "critical", 50, "EUR"
	s := &projectStage{e: e}
	_ = s.pause(nil)
	lc, err := localcfg.Load(e.path)
	if err != nil || lc.SetupPending != "billing" || lc.RigorPending != "critical" || lc.BudgetPending == nil || lc.BudgetPending.Amount != 50 {
		t.Fatalf("the billing pause's config (%v): %+v", err, lc)
	}
}

func TestResumedSetupNamesTheSavedAnswers(t *testing.T) {
	var out strings.Builder
	r := &initRun{o: &initOptions{createProject: true}, w: &out, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	r.pending = &localcfg.Config{RigorPending: "critical", BudgetPending: &localcfg.BudgetPending{Amount: 50, Currency: "EUR"}}
	s := &wizardStage{r: r}
	if err := s.askRigor(); err != nil {
		t.Fatal(err)
	}
	if err := s.askBudget(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "resuming setup with the saved rigor critical and budget 50 EUR\n"; got != want {
		t.Errorf("out %q, want %q", got, want)
	}
}

func TestBadSavedRigorNamesTheConfig(t *testing.T) {
	r := &initRun{o: &initOptions{createProject: true}, w: &strings.Builder{}, cmd: NewRootCmd(), pending: &localcfg.Config{RigorPending: "bogus"}}
	err := (&wizardStage{r: r}).askRigor()
	if err == nil || !strings.Contains(err.Error(), "rigor_pending") || strings.Contains(err.Error(), "--rigor") {
		t.Errorf("err = %v: want rigor_pending named, not --rigor", err)
	}
}

func TestResumesFirstApplyNeedsTheCreatedLabel(t *testing.T) {
	e := resumeEngine(t, forgetRig(t), setupDoor.name, "installation")
	if ok, err := e.resumesFirstApply(t.Context()); err != nil || ok {
		t.Errorf("a marked config on a project with no created label resumes: %v, %v", ok, err)
	}
}
