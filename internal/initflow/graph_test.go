package initflow

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/report"
)

// barrier is a stage that says nothing and does nothing but hold: it starts a
// check, then waits in its apply until the test lets it go. Two of them in
// flight at once is what a loop that runs every ready stage together reaches,
// and one after another never reaches at all — the first waits for a release
// the test only gives once both have started.
type barrier struct {
	name    string
	started chan<- struct{}
	release <-chan struct{}
	// reached, when set, counts the stages that have been looked at.
	reached *int32
}

func (b *barrier) Name() string { return b.name }
func (b *barrier) Check(context.Context) (Status, error) {
	return Status{State: Todo, Detail: "plans when applied"}, nil
}
func (b *barrier) Plan(context.Context, Env) (Plan, error) { return Plan{}, nil }
func (b *barrier) Apply(context.Context, Env) (Outcome, error) {
	// Counted here and not at the check: the plan view checks every stage
	// before the converge does, so a check is not "the run reached it".
	if b.reached != nil {
		atomic.AddInt32(b.reached, 1)
	}
	if b.started != nil {
		b.started <- struct{}{}
	}
	if b.release != nil {
		<-b.release
	}
	return Outcome{Changed: true, Detail: "applied"}, nil
}
func (b *barrier) Verify(context.Context) error { return nil }
func (b *barrier) Left() Left                   { return Left{} }

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestIndependentStagesOverlap: two stages neither of which the graph makes a
// need of the other run at once (D3475). Each holds until the other has
// started, so a loop that ran them one after the other never starts the
// second and this test times out rather than passing quietly.
//
// The pair is the plugin and the repository stage: the plugin needs nothing of
// the installation and the repository does not need the plugin, so on a run
// that has converged the machine's own half the two have nothing to say to
// each other.
func TestIndependentStagesOverlap(t *testing.T) {
	done := make(chan *Result, 1)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	preflight := &fake{name: Preflight, log: new([]string), status: Status{State: Done}}
	plugin := &barrier{name: Plugin, started: started, release: release}
	repository := &barrier{name: Repository, started: started, release: release}
	go func() {
		res, _ := Run(context.Background(), []Stage{preflight, plugin, repository}, yesOpts())
		done <- res
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d of the two independent stages started: they ran one after another", i)
		}
	}
	close(release)
	res := <-done
	if st := states(res); st[Plugin] != Changed || st[Repository] != Changed {
		t.Errorf("states %v, want the two independent stages both changed", st)
	}
}

// TestSharedStateRunsOneStageAtATime: a caller whose stages share one
// machine's state (Options.SharedState, the CLI's only applying door) settles
// its wave one stage at a time, in the canonical order, even where the graph
// leaves two stages free of each other. That is what keeps a stage that reads
// the terminal — a confirmation or an ask — from running beside another and
// losing its input, the red-main regression #4541 caused; the pair here is the
// one TestIndependentStagesOverlap runs at once when the caller's stages stand
// apart.
func TestSharedStateRunsOneStageAtATime(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	preflight := &fake{name: Preflight, log: new([]string), status: Status{State: Done}}
	plugin := &barrier{name: Plugin, started: started, release: release}
	repository := &barrier{name: Repository, started: started, release: release}
	opts := yesOpts()
	opts.SharedState = true
	done := make(chan *Result, 1)
	go func() {
		res, _ := Run(context.Background(), []Stage{preflight, plugin, repository}, opts)
		done <- res
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the first stage never started")
	}
	select {
	case <-started:
		t.Fatalf("%s started while %s was still applying: a caller whose stages share one machine's state must settle its wave one stage at a time", Repository, Plugin)
	case <-time.After(250 * time.Millisecond):
	}
	close(release)
	res := <-done
	if st := states(res); st[Plugin] != Changed || st[Repository] != Changed {
		t.Errorf("states %v, want both stages changed", st)
	}
}

// TestSharedStateKeepsTheCanonicalOrderPastAStop: the account of a stopped run
// reads in the canonical order, whatever the graph settled first. A caller
// whose stages share one machine's state runs one stage at a time, and the
// machine-local stage that runs past the stop (the plugin's own install) keeps
// its own place in the account — between the stages ahead of it and the ones
// behind the stop — rather than being settled after every blocked stage.
func TestSharedStateKeepsTheCanonicalOrderPastAStop(t *testing.T) {
	stages := fakes(new([]string), Preflight, Installation, Secrets, Plugin, Repository)
	stages[1].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Installation, Kind: LeftCommand, Text: "run fugaro setup"}}
	opts := yesOpts()
	opts.SharedState = true
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	order := make([]string, len(res.Stages))
	for i, r := range res.Stages {
		order[i] = r.Name
	}
	want := []string{Preflight, Installation, Secrets, Plugin, Repository}
	if !slices.Equal(order, want) {
		t.Errorf("the account is %v, want %v: the stages behind the stop are recorded after the machine-local stage that runs past it", order, want)
	}
}

// TestNeededStageWaits: a stage the graph says needs another does not start
// until that stage has settled (D3475). The stage it needs is held in its
// apply, and nothing of the one behind it — not even its check — may have been
// looked at while it is held.
func TestNeededStageWaits(t *testing.T) {
	var reached int32
	release := make(chan struct{})
	installation := &barrier{name: Installation, release: release, reached: &reached}
	firebase := &barrier{name: Firebase, reached: &reached}
	done := make(chan struct{})
	go func() {
		_, _ = Run(context.Background(), []Stage{installation, firebase}, yesOpts())
		close(done)
	}()
	waitUntil(t, Installation+" to start applying", func() bool { return atomic.LoadInt32(&reached) >= 1 })
	if n := atomic.LoadInt32(&reached); n != 1 {
		t.Errorf("%d stages applied while %s was still applying: %s did not wait for it", n, Installation, Firebase)
	}
	close(release)
	<-done
	if n := atomic.LoadInt32(&reached); n != 2 {
		t.Errorf("%d stages applied, want both", n)
	}
}

// TestLinesPrintOnEnd: a stage's line is on the screen when the stage ends and
// not in one block at the end of the run (D3475). The stage behind it reads
// the screen at its own check — the moment the loop reaches it — and the line
// of the stage before it is already there.
func TestLinesPrintOnEnd(t *testing.T) {
	m := reporterMarks(t)
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	saw := ""
	stages[1].(*fake).onApply = func() { saw = out.String() }
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	// What is on the screen the moment the second stage runs: the first
	// stage's own line, and nothing of the second's — its line goes up when
	// it ends, and not with the account at the end of the run.
	lines := m.steps(saw)
	if len(lines) != 1 || !strings.Contains(lines[0], DisplayName(Preflight)) {
		t.Errorf("the screen at the second stage's start held %v, want only %s's line", lines, Preflight)
	}
	lines = m.steps(out.String())
	if len(lines) != 2 || !strings.Contains(lines[1], DisplayName(Installation)) {
		t.Errorf("the run's account is %v, want one line per stage in order", lines)
	}
}

// A stage that changed something and warned counts in the closing line as
// changed and as warned, not as unchanged.
func TestChangedAndWarnedStageCountsAsChanged(t *testing.T) {
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	stages[1].(*fake).outWarned = true
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	o := opts.Report.Summary()
	if o.Changed != 2 || o.Unchanged != 0 || o.Warned != 1 {
		t.Errorf("Summary is %+v, want 2 changed, 0 unchanged, 1 warned", o)
	}
}

// A stage that warned and changed nothing keeps the warning mark, and shows
// its detail when it has no summary.
func TestWarnedDoneStageIsDrawnWarned(t *testing.T) {
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	f := stages[1].(*fake)
	f.outWarned, f.unchanged, f.outDetail = true, true, "left for another fugaro update"
	opts := yesOpts()
	opts.Out = &out
	opts.SummaryOnly = true
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	if o := opts.Report.Summary(); o.Warned != 1 || !strings.Contains(out.String(), "left for another fugaro update") {
		t.Errorf("Summary is %+v:\n%s", o, out.String())
	}
}
