package cli

//fugaro:labels setup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

// Cloud Billing refuses a budget in any currency but the account's own, so a
// creation nobody named a currency for takes it, in the alert and in the record.
func TestSetupBudgetTakesTheBillingAccountsCurrency(t *testing.T) {
	r, bucket := newManagedCreateRig(t)
	r.bill.SetCurrency(billingAcc, "CAD")
	out, errOut, err := r.run(t, true, createStdin, "--create-project", "--link-billing", billingAcc)
	if err != nil {
		t.Fatal(refusalText(out, errOut, err))
	}
	if got := createBudgetBlock(t, r); !strings.Contains(got, `"currency_code":"CAD"`) {
		t.Errorf("the alert is %s, want CAD", got)
	}
	if got, _ := markerAt(t, r.gcs, bucket); !strings.Contains(got, `"currency":"CAD"`) {
		t.Errorf("the creation fact is %s, want CAD", got)
	}
}

func TestSetupRefusesAnotherCurrencyThanTheAccounts(t *testing.T) {
	r, _ := newManagedCreateRig(t)
	r.bill.SetCurrency(billingAcc, "CAD")
	out, errOut, err := r.run(t, true, createStdin, "--create-project", "--link-billing", billingAcc, "--budget", "7", "--budget-currency", "USD")
	if s := refusalText(out, errOut, err); err == nil || !strings.Contains(s, "billed in CAD, not USD: pass --budget 7 --budget-currency CAD") {
		t.Fatalf("err %v:\n%s", err, s)
	}
}

// The currency a failed setup saved before it knew the account's is corrected.
func TestAResumedSetupCorrectsTheSavedCurrency(t *testing.T) {
	r := &initRun{o: &initOptions{createProject: true, linkBilling: billingAcc}, w: &strings.Builder{}, cmd: NewRootCmd(),
		pending:    &localcfg.Config{BudgetPending: &localcfg.BudgetPending{Amount: 50, Currency: "USD"}},
		currencies: map[string]string{billingAcc: "CAD"}}
	s := &wizardStage{r: r}
	if err := s.askBudget(); err != nil {
		t.Fatal(err)
	}
	b := &infra.Budget{BillingAccount: billingAcc, Amount: 50, CurrencyCode: "USD"}
	if err := r.accountCurrency(t.Context(), &infra.Clients{}, b); err != nil {
		t.Fatal(err)
	}
	if b.CurrencyCode != "CAD" || r.o.budgetCurrency != "CAD" || r.o.budget != 50 {
		t.Errorf("alert %+v, run %d %s, want 50 CAD", b, r.o.budget, r.o.budgetCurrency)
	}
}

// An installation already there is refused, not converted: its record holds the
// old currency, and only --budget-currency rewrites it.
func TestUpdateRefusesAnotherCurrencyThanTheAccounts(t *testing.T) {
	r := &initRun{o: &initOptions{door: updateDoor.name, budget: 50, budgetCurrency: "USD"}, w: &strings.Builder{}, cmd: NewRootCmd()}
	if err := r.settleCurrency(billingAcc, "CAD"); err == nil || !strings.Contains(err.Error(), "--budget-currency CAD") {
		t.Fatalf("err = %v", err)
	}
}

// The setup screen follows update's: no plan, IAM or cover prose, and a summary.
func TestSetupScreenIsQuiet(t *testing.T) {
	screenOnly(t)
	r, _ := newManagedCreateRig(t)
	out, errOut, err := r.run(t, true, createStdin, "--create-project", "--link-billing", billingAcc)
	if err != nil {
		t.Fatal(refusalText(out, errOut, err))
	}
	t.Logf("screen:\n%s\nstderr:\n%s", out, errOut)
	for _, no := range []string{"Review:", "CONFIRM", "covered by", "will do (", "enabled ", "not deployed", "bake switch"} {
		if strings.Contains(out, no) {
			t.Errorf("the screen shows %q", no)
		}
	}
	for _, want := range []string{"CREATES", "permanent", "may incur charges", " SUMMARY ", "fugaro setup ", "\nLog: "} {
		if !strings.Contains(out, want) {
			t.Errorf("the screen lacks %q", want)
		}
	}
	if log := newestLog(t, "setup"); !strings.Contains(log, "Review:") || !strings.Contains(log, "enabled ") {
		t.Error("the log lacks the lines the screen leaves out")
	}
}

// The helpers setup shares with other doors write to the command's stdout: on
// setup's screen only a warning, a removed value or a question stays.
func TestSetupQuestionLinesAreQuiet(t *testing.T) {
	var screen bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&screen)
	r := newInitRun(cmd, &initOptions{door: setupDoor.name})
	log := detailSink{&bytes.Buffer{}}
	r.rep, r.repLog = report.New(report.Options{Out: &screen, Sink: log}), log
	_ = r.asking(func() error {
		for _, l := range []string{"note: this raises the CLI: every older one is refused\n", "note: this publish loosens a cap\n", "/x.yaml\n  + defaults:\n", "⚠ no repository\n", "/x.yaml\n  - default: pro\n  + default: poc\n"} {
			_, _ = io.WriteString(cmd.OutOrStdout(), l)
		}
		return nil
	})
	if got, want := screen.String(), "note: this publish loosens a cap\n⚠ no repository\n/x.yaml\n  - default: pro\n  + default: poc\n"; got != want {
		t.Errorf("the screen is %q, want %q", got, want)
	}
	if !strings.Contains(log.String(), "note: this raises") || !strings.Contains(log.String(), "+ defaults:") {
		t.Errorf("the log lacks the hidden lines: %q", log.String())
	}
}

// A currency the answers file names is refused where it is wrong; one it left
// out takes the account's.
func TestSetupAnswersCurrencyIsNeverReplaced(t *testing.T) {
	for doc, refused := range map[string]bool{`{"version":1,"rigor":"pro","budget":7,"budget_currency":"EUR"}`: true, `{"version":1,"rigor":"pro","budget":7}`: false} {
		r := &initRun{o: &initOptions{createProject: true, answersFile: "-"}, w: &strings.Builder{}, cmd: NewRootCmd(), in: strings.NewReader(doc)}
		if err := r.applySetupAnswers(); err != nil {
			t.Fatal(err)
		}
		if err := r.settleCurrency(billingAcc, "CAD"); (err != nil) != refused {
			t.Errorf("%s: err = %v", doc, err)
		}
		if got := r.o.budgetCurrency; (got == "CAD") == refused {
			t.Errorf("%s: the budget is in %s", doc, got)
		}
	}
}

// Only a first run's review covers the operators' grant on the state bucket.
func TestCoverNamesTheStateBucketOnAFirstRunOnly(t *testing.T) {
	r := newInitRig(t)
	e := freshEngine(t, r, &initOptions{})
	e.spec.StateBucket, e.spec.Operators = initStateBucket, []string{"user:op@example.com"}
	e.r.o.adminsChanged = true
	if c := e.cover(); c.StateBucket != initStateBucket || !slices.Equal(c.StateMembers, e.spec.Operators) {
		t.Errorf("a first run covers %q for %v", c.StateBucket, c.StateMembers)
	}
	e.old = []byte("name: aurora\n")
	if c := e.cover(); c.StateBucket != "" || len(c.StateMembers) != 0 {
		t.Errorf("an update covers %q for %v", c.StateBucket, c.StateMembers)
	}
}

// A setup that made the project and stops, at any stage, names the default
// accounts' roles, which only a finished one takes back.
func TestAFailedSetupNamesTheDefaultAccountsRoles(t *testing.T) {
	for _, made := range []bool{false, true} {
		e := freshEngine(t, newInitRig(t), &initOptions{door: setupDoor.name})
		var out strings.Builder
		e.r.w = &out
		if made {
			e.r.res.Created = e.r.gcpProject
		}
		_ = e.outcome(t.Context(), nil, errors.New("stopped"))
		if got := strings.Contains(strings.Join(e.r.res.Warnings, "\n"), "may still hold a primitive role"); got != made {
			t.Errorf("made %v: warned = %v: %q", made, got, e.r.res.Warnings)
		}
	}
}

// A setup that created the project and pauses at billing names the default
// accounts' roles too: the paused run leaves them, and the resumed setup is the
// one that takes them back, so the pause says so in the same short line a
// failed run does.
func TestAPausedSetupNamesTheDefaultAccountsRoles(t *testing.T) {
	r := newProjectRig(t)
	r.withDefaultAccountGrants()
	out, errOut, err := r.run(t, true, newProj+"\n", "--create-project")
	if ExitCode(err) != ExitUserError || len(r.crm.Creates()) != 1 {
		t.Fatalf("exit %d, creates %d: want the creation and the pause at billing (%v):\n%s", ExitCode(err), len(r.crm.Creates()), err, refusalText(out, errOut, err))
	}
	if !strings.Contains(refusalText(out, errOut, err), "may still hold a primitive role") {
		t.Errorf("the pause does not name the default accounts' roles:\n%s", refusalText(out, errOut, err))
	}
	if !r.holdsPrimitive(defCompute) {
		t.Error("the paused run removed the roles it only says may still be held")
	}
}

// A currency a person chose survives a pause: the rerun refuses another one.
// One nobody chose takes the account's.
func TestAChosenCurrencySurvivesAPause(t *testing.T) {
	for _, chosen := range []bool{true, false} {
		paused := &initRun{o: &initOptions{budget: 50, budgetCurrency: "EUR", currencyAnswered: chosen}, cmd: NewRootCmd()}
		var saved localcfg.Config
		paused.carryPauseAnswers(&saved)
		r := &initRun{o: &initOptions{createProject: true}, w: &strings.Builder{}, cmd: NewRootCmd(), pending: &saved}
		if err := (&wizardStage{r: r}).askBudget(); err != nil {
			t.Fatal(err)
		}
		err := r.settleCurrency(billingAcc, "CAD")
		if chosen && (err == nil || !strings.Contains(err.Error(), "pass --budget 50 --budget-currency CAD")) || !chosen && err != nil {
			t.Errorf("chosen %v: err = %v", chosen, err)
		}
	}
}

// Setup keeps its review in the log, but not who else gets access.
func TestSetupScreenNamesWhoElseGetsAccess(t *testing.T) {
	tr := newTeeRun(t, setupDoor.name)
	tr.r.projectName, tr.r.gcpProject = initProjectName, initProject
	tr.r.o.operatorsChanged, tr.r.o.adminsChanged = true, true
	e := &initEngine{r: tr.r, lc: &localcfg.Config{Name: initProjectName}, defaulted: "user:me@example.com", spec: infra.InstallationSpec{RunsBucket: initRunsBucket, StateBucket: initStateBucket,
		Launchers: []string{"user:me@example.com"}, Operators: []string{"user:me@example.com", "user:other@example.com", "domain:example.com"}}, adminsRead: true}
	tr.open(t)
	e.reviewScreen(t.Context(), "created by this run")
	got := tr.screen.String()
	if !strings.Contains(got, "access as admins: user:other@example.com, domain:example.com\n") || !strings.Contains(got, "WARNING: admins lists domain:example.com") {
		t.Errorf("the screen does not name the others or warn of the domain:\n%s", got)
	}
	if strings.Contains(got, "Review:") || strings.Contains(got, "access as operators") {
		t.Errorf("the screen shows more than the others:\n%s", got)
	}
}

// A setup rerun after a billing pause is over a project this run did not
// create and nothing marks yet: owner() answers not owned, so the review is
// never shown — and who else gets access, with the domain warning, must reach
// the person anyway (init_review.go, runCovers).
func TestSetupResumeNamesWhoElseGetsAccessWithoutAReview(t *testing.T) {
	r := forgetRig(t)
	fakeTerminal(t)
	noAgentSession(t)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name, operatorsChanged: true, adminsChanged: true})
	e.spec.Launchers = []string{"user:me@example.com"}
	e.spec.Operators = []string{"user:me@example.com", "user:other@example.com", "domain:example.com"}
	e.defaulted, e.adminsRead = "user:me@example.com", true
	out := &syncBuf{}
	e.r.w = out
	e.r.rep = report.New(report.Options{Out: out, Getenv: func(string) string { return "" }, NoColor: true, Sink: &fakeSink{}})
	e.r.review = &runReview{cover: e.cover, firebase: e.firebaseVerified, owner: e.owner, screen: e.reviewScreen, access: e.accessOnScreen}
	if why, owned := e.owner(t.Context()); owned {
		t.Fatalf("the rig's project is owned (%s): the test needs one nothing marks", why)
	}
	covered, err := e.r.runCovers()
	if err != nil {
		t.Fatal(err)
	}
	if covered {
		t.Fatalf("a project this run does not own was covered:\n%s", out.String())
	}
	got := out.String()
	if !strings.Contains(got, "access as admins: user:other@example.com, domain:example.com\n") || !strings.Contains(got, "WARNING: admins lists domain:example.com") {
		t.Errorf("the screen does not name the others or warn of the domain:\n%s", got)
	}
	if strings.Contains(got, "Review:") || strings.Contains(got, "access as operators") {
		t.Errorf("the screen shows more than the others:\n%s", got)
	}
}

// A plan the review does not cover may be a run's first step, and hold the
// domain grant itself: the access lines come before its banner, once a run.
func TestSetupNamesWhoElseGetsAccessBeforeAnUncoveredPlan(t *testing.T) {
	grant := &tf.Plan{ResourceChanges: []tf.ResourceChange{{Type: "google_project_iam_member", Change: tf.Change{Actions: []string{"create"}, After: map[string]any{"member": "user:node@example.com"}}}}}
	for name, tc := range map[string]struct {
		owned bool
		plan  *tf.Plan
	}{"not owned": {}, "owned": {owned: true}, "a grant only the node holds": {plan: grant}} {
		t.Run(name, func(t *testing.T) {
			fakeTerminal(t)
			noAgentSession(t)
			tr := newTeeRun(t, setupDoor.name)
			tr.r.projectName, tr.r.gcpProject = initProjectName, initProject
			tr.r.o.operatorsChanged, tr.r.o.adminsChanged = true, true
			tr.r.accessHeldRead = tc.plan != nil
			e := &initEngine{r: tr.r, lc: &localcfg.Config{Name: initProjectName}, defaulted: "user:me@example.com", spec: infra.InstallationSpec{RunsBucket: initRunsBucket, StateBucket: initStateBucket,
				Launchers: []string{"user:me@example.com"}, Operators: []string{"user:me@example.com", "domain:example.com"}}, adminsRead: true}
			tr.r.review = &runReview{cover: e.cover, screen: e.reviewScreen, access: e.accessOnScreen,
				owner: func(context.Context) (string, bool) { return "the test's", tc.owned }}
			tr.open(t)
			if err := tr.r.confirmPlanned("applies the domain grant", "nothing was applied", tc.plan, "outside the review"); err != nil {
				t.Fatal(err)
			}
			if covered, err := tr.r.runCovers(); err != nil || covered != tc.owned {
				t.Fatalf("covered %v, err %v", covered, err)
			}
			got := tr.screen.String()
			for _, want := range []string{"access as admins: domain:example.com\n", "WARNING: admins lists domain:example.com"} {
				if at := strings.Index(got, want); at < 0 || at > strings.Index(got, "CONFIRM (") || strings.Count(got, want) != 1 {
					t.Errorf("want %q once, before the step's banner:\n%s", want, got)
				}
			}
		})
	}
}

// Setup is silent on an undeployed service only until its first apply and its
// database are there.
func TestSetupSaysNotDeployedOnceItCouldBe(t *testing.T) {
	for name, tc := range map[string]struct {
		out  *infra.InstallationOutputs
		lc   *localcfg.Config
		says bool
	}{
		"before the first apply": {nil, &localcfg.Config{Budget: &localcfg.Budget{FirebaseProject: initProject}}, false},
		"before the database":    {&infra.InstallationOutputs{}, &localcfg.Config{}, false},
		"after both":             {&infra.InstallationOutputs{}, &localcfg.Config{Budget: &localcfg.Budget{FirebaseProject: initProject}}, true},
	} {
		tr := newTeeRun(t, setupDoor.name)
		tr.open(t)
		tr.r.res.Outputs = tc.out
		e := &initEngine{r: tr.r, lc: tc.lc}
		if err := e.notDeployed("the credentials service", false, "no image"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(tr.screen.String(), "is not deployed"); got != tc.says {
			t.Errorf("%s: on the screen = %v", name, got)
		}
	}
}
