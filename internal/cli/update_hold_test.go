package cli

//fugaro:labels budget,update

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// updateHoldEngine is an update's engine over f's installation.
func updateHoldEngine(t *testing.T) (*initEngine, *bytes.Buffer) {
	t.Helper()
	lc, err := localcfg.Load(installationConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &initEngine{r: &initRun{w: &out, o: &initOptions{door: updateDoor.name}}, lc: lc}, &out
}

func holdIsOn(f *budgetFixture) bool { return holdNodeAt(f, budget.PathHoldGlobal)["on"] == true }

func TestUpdateHoldsNewRunsWhileItApplies(t *testing.T) {
	f := holdFixture(t)
	e, out := updateHoldEngine(t)
	ctx, cancel := context.WithCancel(context.Background())
	lift := e.holdNewRuns(ctx)
	n := holdNodeAt(f, budget.PathHoldGlobal)
	if !holdIsOn(f) || n["reason"] != "fugaro update" ||
		nodeNumber(n["until"]) != nodeNumber(holdAt.Add(time.Hour).UnixMilli()) {
		t.Errorf("the hold is %v", n)
	}
	says(t, out.String(), "new runs are on hold while this update applies; runs in progress finish\n")
	cancel() // Ctrl-C during a stage
	lift()
	if holdIsOn(f) || len(e.r.res.Warnings) != 0 {
		t.Errorf("after the lift: %v, warnings %q", holdNodeAt(f, budget.PathHoldGlobal), e.r.res.Warnings)
	}
}

func TestUpdateLeavesAPersonsHold(t *testing.T) {
	f := holdFixture(t)
	holdOK(t, "--reason", "db move")
	e, _ := updateHoldEngine(t)
	e.holdNewRuns(context.Background())()
	if n := holdNodeAt(f, budget.PathHoldGlobal); !holdIsOn(f) || n["reason"] != "db move" || n["until"] != nil {
		t.Errorf("a hold set before the update is %v", n)
	}
	holdOK(t, "--lift")
	lift := e.holdNewRuns(context.Background())
	holdOK(t, "--reason", "db move")
	lift()
	if n := holdNodeAt(f, budget.PathHoldGlobal); !holdIsOn(f) || n["reason"] != "db move" {
		t.Errorf("a hold set during the update is %v", n)
	}
}

func TestUpdateLeavesAnUnreadableHold(t *testing.T) {
	f := holdFixture(t)
	f.db.Set(budget.PathHold, "stop")
	e, _ := updateHoldEngine(t)
	e.holdNewRuns(context.Background())()
	if got := f.db.Value(budget.PathHold); got != "stop" {
		t.Errorf("config/hold is %v", got)
	}
}

func TestUpdateTakesOverADeadUpdatesHold(t *testing.T) {
	f := holdFixture(t)
	e, _ := updateHoldEngine(t)
	e.r.lease = &infra.UpdateLease{}
	e.holdNewRuns(context.Background()) // killed before its lift
	budgetNow = func() time.Time { return holdAt.Add(10 * time.Minute) }
	lift := e.holdNewRuns(context.Background())
	if n := holdNodeAt(f, budget.PathHoldGlobal); nodeNumber(n["until"]) != nodeNumber(holdAt.Add(70*time.Minute).UnixMilli()) {
		t.Errorf("the hold was not taken over: %v", n)
	}
	lift()
	if holdIsOn(f) {
		t.Error("the hold outlived the update that took it over")
	}
}

// Without the update lease, the update that set the hold may still be running.
func TestUpdateWithNoLeaseLeavesAnotherUpdatesHold(t *testing.T) {
	f := holdFixture(t)
	first, _ := updateHoldEngine(t)
	liftFirst := first.holdNewRuns(context.Background())
	budgetNow = func() time.Time { return holdAt.Add(10 * time.Minute) }
	second, _ := updateHoldEngine(t)
	second.holdNewRuns(context.Background())()
	if n := holdNodeAt(f, budget.PathHoldGlobal); !holdIsOn(f) || nodeNumber(n["at"]) != nodeNumber(holdAt.UnixMilli()) {
		t.Errorf("the first update's hold is %v", n)
	}
	liftFirst()
	if holdIsOn(f) {
		t.Error("the first update could not lift its own hold")
	}
}

// An update would take a person's hold with its own reason for a dead update's.
func TestProjectHoldRefusesAnUpdatesReason(t *testing.T) {
	f := holdFixture(t)
	_, _, err := execute(t, "project", "hold", "--reason", updateHoldReason)
	if err == nil || !strings.Contains(ErrorText(err), "give another --reason") || f.db.Value(budget.PathHold) != nil {
		t.Errorf("the hold is %v: %v", f.db.Value(budget.PathHold), err)
	}
}

func TestUpdateGoesOnWithoutAHold(t *testing.T) {
	for name, break_ := range map[string]func(*budgetFixture){
		"the write is refused": func(f *budgetFixture) { f.db.Deny(budget.PathHoldGlobal) },
		"the read is refused":  func(f *budgetFixture) { f.db.DenyRead(budget.PathHold) },
	} {
		t.Run(name, func(t *testing.T) {
			f := holdFixture(t)
			break_(f)
			e, out := updateHoldEngine(t)
			e.holdNewRuns(context.Background())()
			w := e.r.res.Warnings
			if len(w) != 1 || !strings.HasPrefix(w[0], "new runs are not on hold during this update: ") || utf8.RuneCountInString(w[0]) > maxHoldLine {
				t.Errorf("warnings = %q", w)
			}
			if strings.Contains(out.String(), "new runs are on hold while") {
				t.Errorf("a hold that was not set is reported:\n%s", out)
			}
		})
	}
}

func TestUpdateSaysAHoldItCouldNotLift(t *testing.T) {
	f := holdFixture(t)
	e, _ := updateHoldEngine(t)
	lift := e.holdNewRuns(context.Background())
	f.db.Deny(budget.PathHoldGlobal)
	lift()
	if w := e.r.res.Warnings; len(w) != 1 || w[0] != "the hold on new runs was not lifted: fugaro project hold --lift" {
		t.Errorf("warnings = %q", w)
	}
}

func TestOnlyAnApplyingUpdateHoldsNewRuns(t *testing.T) {
	f := holdFixture(t)
	for name, o := range map[string]*initOptions{
		"setup":        {},
		"--plan-only":  {door: updateDoor.name, planOnly: true},
		"--print-vars": {door: updateDoor.name, printVars: true},
	} {
		e, _ := updateHoldEngine(t)
		e.r.o = o
		e.holdNewRuns(context.Background())
		if f.db.Value(budget.PathHold) != nil {
			t.Fatalf("%s set a hold", name)
		}
	}
}

// The door itself, on an update that ends well and one whose stage fails.
func TestUpdateLiftsItsHoldHoweverItEnds(t *testing.T) {
	for name, fail := range map[string]bool{"done": false, "a stage fails": true} {
		t.Run(name, func(t *testing.T) {
			r := credentialsRigAt(t, "1.2.4")
			r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt("1.2.4"))...)
			credentialsOutputs(t, r)
			seedNoRepoClaimRecord(t, r)
			r.db.Set("fugaro/project", "aurora")
			r.db.Set(budget.PathMark, auroraMark())
			if fail {
				r.resolveErr = errors.New("the registry refused the read")
			}
			out, errOut, err := executeStdin(t, "", "update")
			if (err != nil) != fail {
				t.Fatalf("update: %v\n%s", err, out+errOut)
			}
			says(t, out+errOut, "new runs are on hold while this update applies")
			n, _ := r.db.Value(budget.PathHoldGlobal).(map[string]any)
			if n == nil || n["on"] == true {
				t.Errorf("the hold after the update is %v", n)
			}
		})
	}
}

// A coding agent's session takes the lease after the door, so its update must
// not touch the hold of the update that has it.
func TestAnAgentsUpdateLeavesALiveUpdatesHold(t *testing.T) {
	r := credentialsRigAt(t, "1.2.4")
	r.setPlanAt(t, "installation", installationCredentialsPlan("no-op", r.credentialsRefAt("1.2.4"))...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, r.credentialsRefAt("1.2.4"))
	r.installationState(t)
	r.db.Set("fugaro/project", "aurora")
	r.db.Set(budget.PathMark, auroraMark())
	live := budget.Hold{On: true, By: "ada", At: time.Now().UnixMilli(), Reason: updateHoldReason, Until: time.Now().Add(time.Hour).UnixMilli()}
	r.db.Set(budget.PathHoldGlobal, live)
	otherMachine(t, r.initRig, infra.UpdateLeaseHolder{Host: "builder-7", PID: 4211, Command: "fugaro update"})
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(ErrorText(err), "builder-7") {
		t.Fatalf("the second update was not refused: %v\n%s", err, out+errOut)
	}
	if n, _ := r.db.Value(budget.PathHoldGlobal).(map[string]any); n["on"] != true || n["by"] != "ada" {
		t.Errorf("the live update's hold is %v", n)
	}
}

// lostHoldAnswer lets the write of a hold land, then ends the run and loses the
// answer.
type lostHoldAnswer struct{ stop func() }

func (l lostHoldAnswer) RoundTrip(rq *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(rq)
	if err != nil || rq.Method != http.MethodPut || rq.Context().Err() != nil {
		return resp, err
	}
	l.stop()
	if rq.Context().Err() != nil {
		_ = resp.Body.Close()
		return nil, rq.Context().Err()
	}
	return resp, nil
}

func TestUpdateLiftsAHoldWhoseAnswerWasLost(t *testing.T) {
	f := holdFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	budgetTransport = lostHoldAnswer{cancel}
	t.Cleanup(func() { budgetTransport = nil })
	e, _ := updateHoldEngine(t)
	e.holdNewRuns(ctx)
	if len(e.r.res.Warnings) != 1 {
		t.Errorf("warnings = %q", e.r.res.Warnings)
	}
	if n := holdNodeAt(f, budget.PathHoldGlobal); n == nil || n["on"] == true {
		t.Errorf("the hold is %v, want one written and lifted", n)
	}
}
