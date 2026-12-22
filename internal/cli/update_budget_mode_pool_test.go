package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// poolBudgetRig is an engine over a fake budget database: only what B1 reads,
// so the tests name the state each guard answers to.
func poolBudgetRig(t *testing.T, localMode string, managedProj bool) (*initEngine, *gcpfake.RTDB, *bytes.Buffer) {
	t.Helper()
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathMark, auroraMark())
	db.Set(budget.PathProject, initProjectName)
	db.Set(budget.PathMode, budget.ModeObserve)
	buf := &bytes.Buffer{}
	lc := &localcfg.Config{Name: initProjectName, GCPProject: initProject,
		Budget:    &localcfg.Budget{Mode: localMode, RTDBURL: db.URL, FirebaseProject: initProject},
		Endpoints: localcfg.Endpoints{NoAuth: true}}
	r := &initRun{o: &initOptions{}, w: buf, gate: &initGate{managed: managedProj}}
	return &initEngine{r: r, lc: lc}, db, buf
}

func TestBudgetForLauncherPoolWritesOnlyWhatIsUnset(t *testing.T) {
	e, db, out := poolBudgetRig(t, "", true)
	db.Set(budget.PathCapsGlobal, map[string]any{"dailyMicros": 7 * usd1})
	if why := e.enforceBudgetForLauncherPool(context.Background()); why != "" {
		t.Fatalf("skipped: %s", why)
	}
	if db.Value(budget.PathMode) != budget.ModeEnforce || db.Value(budget.PathModeSet) != budget.ChosenByUpdate || db.Value(budget.PathCapsSet) != budget.ChosenByUpdate {
		t.Errorf("mode %v, modeSet %v, capsSet %v", db.Value(budget.PathMode), db.Value(budget.PathModeSet), db.Value(budget.PathCapsSet))
	}
	g, _ := db.Value(budget.PathCapsGlobal).(map[string]any)
	if fmt.Sprint(g["dailyMicros"]) != "7000000" || fmt.Sprint(g["perRunMicros"]) != "5000000" {
		t.Errorf("global caps %v: the set daily cap must stay, the unset per-run one is written", g)
	}
	if d, _ := db.Value(budget.PathCapsDefaults).(map[string]any); fmt.Sprint(d["repoDailyMicros"]) != "20000000" {
		t.Errorf("defaults %v", d)
	}
	if e.lc.Budget.Mode != budget.ModeEnforce || e.lc.Budget.PerRunUSD != 5 {
		t.Errorf("lc.Budget = %+v: the same update must publish enforce and the per-run cap", *e.lc.Budget)
	}
	_ = out
}

func TestBudgetForLauncherPoolNeverWritesACapAlone(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	db.Set(budget.PathMode, budget.ModeEnforce)
	db.Set(budget.PathCapsGlobal, map[string]any{"dailyMicros": 7 * usd1, "perRunMicros": 3 * usd1})
	db.Set(budget.PathCapsDefaults, map[string]any{"repoDailyMicros": 4 * usd1})
	if why := e.enforceBudgetForLauncherPool(context.Background()); why != "" {
		t.Fatalf("skipped: %s", why)
	}
	if db.Value(budget.PathCapsSet) != nil || db.Value(budget.PathModeSet) != nil {
		t.Errorf("an enforcing database with every cap set was written to: capsSet %v, modeSet %v", db.Value(budget.PathCapsSet), db.Value(budget.PathModeSet))
	}
}

func TestBudgetForLauncherPoolWritesTheDatabaseFirst(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	db.DenyNext(1)
	why := e.enforceBudgetForLauncherPool(context.Background())
	if !strings.Contains(why, "writing the budget failed") {
		t.Errorf("answer %q, want a skip naming the failed write", why)
	}
	if e.lc.Budget.Mode != "" || e.lc.Budget.PerRunUSD != 0 {
		t.Errorf("lc.Budget = %+v: a failed database write must leave it untouched", *e.lc.Budget)
	}
}

func TestBudgetForLauncherPoolWritesModeAndCapsAtomically(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	db.DenyNext(1)
	_ = e.enforceBudgetForLauncherPool(context.Background())
	for _, p := range []string{budget.PathModeSet, budget.PathCapsSet, budget.PathCapsGlobal, budget.PathCapsDefaults} {
		if db.Value(p) != nil {
			t.Errorf("%s = %v after a refused Patch, want untouched", p, db.Value(p))
		}
	}
	if db.Value(budget.PathMode) != budget.ModeObserve {
		t.Errorf("mode = %v after a refused Patch", db.Value(budget.PathMode))
	}
}

func TestBudgetForLauncherPoolKeepsAnExplicitLocalMode(t *testing.T) {
	e, db, _ := poolBudgetRig(t, budget.ModeObserve, true)
	if why := e.enforceBudgetForLauncherPool(context.Background()); !strings.Contains(why, "local config") {
		t.Errorf("answer %q, want a skip naming the local config", why)
	}
	if db.Value(budget.PathMode) != budget.ModeObserve {
		t.Errorf("mode = %v", db.Value(budget.PathMode))
	}
}

func TestBudgetForLauncherPoolKeepsAnOwnersMode(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	db.Set(budget.PathModeSet, budget.ChosenByOwner)
	if why := e.enforceBudgetForLauncherPool(context.Background()); !strings.Contains(why, "owner chose") {
		t.Errorf("answer %q, want a skip naming the owner's mode", why)
	}
	if db.Value(budget.PathMode) != budget.ModeObserve || db.Value(budget.PathCapsGlobal) != nil {
		t.Errorf("an owner's mode was written over")
	}
}

func TestBudgetForLauncherPoolSkipsUnmanaged(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", false)
	if why := e.enforceBudgetForLauncherPool(context.Background()); !strings.Contains(why, "not managed") {
		t.Errorf("answer %q", why)
	}
	if db.Value(budget.PathMode) != budget.ModeObserve {
		t.Errorf("an unmanaged project's mode was written")
	}
}

func TestBudgetForLauncherPoolSkipsWithNoDatabase(t *testing.T) {
	e, _, _ := poolBudgetRig(t, "", true)
	e.lc.Budget.RTDBURL = ""
	if why := e.enforceBudgetForLauncherPool(context.Background()); !strings.Contains(why, "no budget database") {
		t.Errorf("answer %q", why)
	}
}

func TestBudgetForLauncherPoolSaysItsInFlightLine(t *testing.T) {
	e, _, out := poolBudgetRig(t, "", true)
	_ = e.enforceBudgetForLauncherPool(context.Background())
	for _, want := range []string{"budget mode: observe -> enforce", "budget caps: $5 a run, $50 a day, $20 a day per repository", "a running run meets the caps at its next lease"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestUpdateSummaryNamesTheCapsItWrote(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	_ = e.enforceBudgetForLauncherPool(context.Background())
	e.capsStillUpdates(context.Background())
	e.capsStillUpdates(context.Background())
	if len(e.r.owed) != 2 || !strings.Contains(e.r.owed[0], "$5 a run, $50 a day, $20 a day per repository") {
		t.Fatalf("owed = %q, want the figures on every update while update's caps stand", e.r.owed)
	}
	db.Set(budget.PathCapsSet, budget.ChosenByOwner)
	e.r.owed = nil
	e.capsStillUpdates(context.Background())
	if len(e.r.owed) != 0 {
		t.Errorf("owed = %q once an owner wrote a cap", e.r.owed)
	}
}

type beforeWrite struct{ do func() }

func (b beforeWrite) RoundTrip(r *http.Request) (*http.Response, error) {
	if (r.Method == http.MethodPut || r.Method == http.MethodPatch) && b.do != nil {
		b.do()
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestBudgetForLauncherPoolLosesToAConcurrentOwnerWrite(t *testing.T) {
	e, db, out := poolBudgetRig(t, "", true)
	budgetTransport = beforeWrite{do: func() {
		db.Set(budget.PathModeSet, budget.ChosenByOwner)
		db.Set(budget.PathCapsGlobal, map[string]any{"perRunMicros": 1 * usd1})
	}}
	t.Cleanup(func() { budgetTransport = nil })
	why := e.enforceBudgetForLauncherPool(context.Background())
	if why != "the budget changed while update read it" {
		t.Errorf("answer %q", why)
	}
	if db.Value(budget.PathMode) != budget.ModeObserve || db.Value(budget.PathModeSet) != budget.ChosenByOwner {
		t.Errorf("the owner's mode was overwritten: %v / %v", db.Value(budget.PathMode), db.Value(budget.PathModeSet))
	}
	if g, _ := db.Value(budget.PathCapsGlobal).(map[string]any); fmt.Sprint(g["perRunMicros"]) != "1000000" || g["dailyMicros"] != nil {
		t.Errorf("the owner's cap was overwritten: %v", g)
	}
	if e.lc.Budget.Mode != "" || strings.Contains(out.String(), "enforce") {
		t.Errorf("a lost write was reported or published: %+v\n%s", *e.lc.Budget, out)
	}
}

func TestBudgetForLauncherPoolKeepsCapsSetOwner(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	db.Set(budget.PathCapsSet, budget.ChosenByOwner)
	db.Set(budget.PathCapsGlobal, map[string]any{"perRunMicros": 1 * usd1})
	if why := e.enforceBudgetForLauncherPool(context.Background()); why != "" {
		t.Fatalf("skipped: %s", why)
	}
	if got := db.Value(budget.PathCapsSet); got != budget.ChosenByOwner {
		t.Errorf("capsSet = %v, want owner kept", got)
	}
	g, _ := db.Value(budget.PathCapsGlobal).(map[string]any)
	if fmt.Sprint(g["perRunMicros"]) != "1000000" || fmt.Sprint(g["dailyMicros"]) != "50000000" {
		t.Errorf("global caps %v: owner's per-run stays, unset daily written", g)
	}
}

func TestBudgetForLauncherPoolWritesNothingToAnEnforcingDatabase(t *testing.T) {
	e, db, out := poolBudgetRig(t, "", true)
	db.Set(budget.PathMode, budget.ModeEnforce)
	db.Set(budget.PathModeSet, budget.ChosenByOwner)
	db.Set(budget.PathCapsGlobal, map[string]any{"dailyMicros": 7 * usd1, "perRunMicros": 3 * usd1})
	if why := e.enforceBudgetForLauncherPool(context.Background()); why != "" {
		t.Fatalf("skipped: %s", why)
	}
	if db.Value(budget.PathCapsDefaults) != nil || db.Value(budget.PathCapsSet) != nil || db.Value(budget.PathModeSet) != budget.ChosenByOwner {
		t.Errorf("an enforcing database was written to: defaults %v, capsSet %v", db.Value(budget.PathCapsDefaults), db.Value(budget.PathCapsSet))
	}
	if out.Len() != 0 || e.lc.Budget.Mode != budget.ModeEnforce {
		t.Errorf("output %q, lc.Budget %+v", out, *e.lc.Budget)
	}
}

func TestBudgetForLauncherPoolKeepsEveryOtherNodeOfConfig(t *testing.T) {
	e, db, _ := poolBudgetRig(t, "", true)
	seeded := map[string]any{
		budget.PathKillGlobal:         map[string]any{"on": true, "by": "owner"},
		"config/policy/shared":        map[string]any{"v": 1, "x": []any{"a", "b"}},
		"config/admin/devices/uid1":   map[string]any{"name": "laptop"},
		budget.PathLimits:             map[string]any{"maxReserveMicros": 9007199254740993},
		"config/someFutureKey":        map[string]any{"k": "v"},
		budget.PathCapsRepo("aurora"): map[string]any{"dailyMicros": 9007199254740993},
	}
	before := map[string]string{}
	for p, v := range seeded {
		db.Set(p, v)
		b, _ := json.Marshal(db.Value(p))
		before[p] = string(b)
	}
	if why := e.enforceBudgetForLauncherPool(context.Background()); why != "" {
		t.Fatalf("skipped: %s", why)
	}
	for p, want := range before {
		b, _ := json.Marshal(db.Value(p))
		if string(b) != want {
			t.Errorf("%s changed by the raise: %s, was %s", p, b, want)
		}
	}
}
