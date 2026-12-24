package cli

//fugaro:labels setup

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/infra"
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
	if s := refusalText(out, errOut, err); err == nil || !strings.Contains(s, "billed in CAD, not USD: pass --budget-currency CAD") {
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
		for _, l := range []string{"note: this raises the CLI: every older one is refused\n", "/x.yaml\n  + defaults:\n", "⚠ no repository\n", "/x.yaml\n  - default: pro\n  + default: poc\n"} {
			_, _ = io.WriteString(cmd.OutOrStdout(), l)
		}
		return nil
	})
	if got, want := screen.String(), "⚠ no repository\n/x.yaml\n  - default: pro\n  + default: poc\n"; got != want {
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

// A setup that stops before it takes the default accounts' roles back says so.
func TestAFailedSetupNamesTheDefaultAccountsRoles(t *testing.T) {
	for _, risks := range [][]string{nil, {"1-compute@developer.gserviceaccount.com (roles/editor)"}} {
		e := freshEngine(t, newInitRig(t), &initOptions{})
		var out strings.Builder
		e.r.w, e.r.defaultRisks = &out, risks
		_ = e.outcome(t.Context(), nil, errors.New("stopped"))
		if got := strings.Contains(strings.Join(e.r.res.Warnings, "\n"), "still hold a primitive role"); got != (risks != nil) {
			t.Errorf("risks %v: warned = %v: %q", risks, got, e.r.res.Warnings)
		}
	}
}
