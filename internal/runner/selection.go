package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/verify"
)

const (
	// maxSelectorCalls bounds a run's selector calls; past it a selection is
	// rules 1-3.
	maxSelectorCalls = 20
	// selectorMaxTokens is the reply a call asks for where no craft says.
	selectorMaxTokens = 16000
	selectorTimeout   = 3 * time.Minute
	// maxPreviousResult caps the previous run's tests.json.
	maxPreviousResult = 16 << 20
)

// summaryGrace is how long the end of a run waits for its summaries, which only
// a later run reads. A var so a test does not wait it out.
var summaryGrace = time.Minute

// testSelection is the run's budgeted test selection (docs/test-selector). Its
// mutex is held across a selection, so selector calls are one at a time and
// closing the gateway waits for the one in flight.
type testSelection struct {
	mu     sync.Mutex
	closed bool
	// key is the changed set last was made from, and which of it exists.
	key      string
	last     *testreg.Selection
	registry *testreg.Registry
	// failed is the test files the runs this one continues last failed.
	failed []string
	// failedRead is whether all of them were read; failedUnread is why not.
	failedRead   bool
	failedUnread error
	// unplaced is whether they also failed something no test file is known for.
	unplaced bool
	// misses is what the full CI this run read says no run selected.
	misses []testreg.Miss
	// fullCIErr is why full CI was not fully read, for the run's record.
	fullCIErr string
	// ranked counts the calls that rank, which maxSelectorCalls bounds.
	ranked int
	// summaryMu is apart from mu, which a summary's model call holds: the run's
	// end must be able to stop that call.
	summaryMu sync.Mutex
	// summarized closes when the run's one summary pass ends; nil before it.
	summarized    chan struct{}
	stopSummaries context.CancelFunc
	ending        bool
	// The selector's calls, for its stage row.
	calls         int
	started       time.Time
	took          time.Duration
	usd, notional float64
	peak          *int64
}

// baseTestSelection is test_selection as the base branch's fugaro.yaml writes
// it: the branch a run starts on may not turn it on, off or widen it.
func (r *run) baseTestSelection(ctx context.Context, workflow, base string, branch *config.TestSelection) *config.TestSelection {
	off := func(why string) *config.TestSelection {
		if branch == nil {
			return nil
		}
		r.d.Log.Warn("test selection is off: the base branch's fugaro.yaml cannot be read", "base", base, "err", safetext.OneLine(r.redact(why)))
		return nil
	}
	data, err := r.repo.ShowFugaroYAML(ctx, "origin/"+base)
	if err != nil {
		return off(err.Error())
	}
	out := ResolveConfig(data, r.spec.ProjectLayer, r.d.Project, r.spec.BaseBranch)
	switch {
	case out.LayerErr != nil:
		return off(out.LayerErr.Error())
	case len(out.Problems) > 0:
		return off(problemsText(out.Problems))
	}
	return out.Cfg.Workflows[workflow].TestSelection
}

// selectTests is what one test verify runs: the loop list, or the end list for
// the run's last. It is nil, and the verify runs the whole command, when
// selection is off or the change cannot be read; a model that fails still
// selects (D5007). The model ranks again only when the changed set differs.
func (r *run) selectTests(ctx context.Context, base string, end bool) *verify.TestSelection {
	s := r.verifySettings
	if r.wf.TestSelection == nil || s == nil || s.VerifyRun != "" || len(s.Shards) > 0 {
		return nil
	}
	whole := func(why string) *verify.TestSelection {
		r.d.Log.Warn("no test selection; the verify runs the whole command", "err", safetext.OneLine(r.redact(why)))
		return nil
	}
	if base == "" {
		return whole("the base commit could not be resolved")
	}
	changed, err := r.repo.WorktreePaths(ctx, base)
	if err != nil {
		return whole(err.Error())
	}
	t := &r.tests
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.failedRead {
		t.failed, t.unplaced, t.failedUnread = r.previousFailures(ctx)
		t.failedRead = t.failedUnread == nil
		if t.failedUnread != nil {
			r.d.Log.Warn("an earlier run's test results were not read; this run cannot end ready", "err", safetext.OneLine(r.redact(t.failedUnread.Error())))
		}
	}
	if key := selectionKey(r.d.WorkDir, changed); t.last == nil || t.key != key {
		if t.registry == nil {
			t.registry = r.loadTestRegistry(ctx)
		}
		req := testreg.Request{
			Dir: r.d.WorkDir, Changed: changed, Failed: t.failed, Brief: r.spec.Task, Registry: *t.registry,
			LoopBudget: r.wf.TestSelection.LoopBudget.Duration, FinalBudget: r.wf.TestSelection.FinalBudget.Duration,
		}
		sel := testreg.Budgeted{}
		if !t.closed {
			sel.Model = r.rankAsk
		}
		got, err := sel.Select(ctx, req)
		if err != nil {
			return whole(err.Error())
		}
		t.key, t.last = key, &got
		if len(got.Shown) > 0 {
			r.startSummaries(ctx, *t.registry, got)
		}
	}
	picks := t.last.Loop
	if end {
		picks = t.last.End
	}
	files := map[string]bool{}
	for _, p := range picks {
		files[p.Path] = true
	}
	// A file that failed earlier in this run is in no registry yet, and the
	// last verify counts a failure it did not re-run as still failing.
	for _, f := range r.failedTestFiles() {
		files[f] = true
	}
	// Nor would anything say an earlier run's failure is fixed: neither the
	// budget nor a flaky mark (D5011) drops it, as for this run's own.
	for _, f := range t.failed {
		if testreg.InCheckout(r.d.WorkDir, f) {
			files[f] = true
		}
	}
	return &verify.TestSelection{Files: slices.Sorted(maps.Keys(files)), Total: max(t.last.Total, len(files)), End: end}
}

func (r *run) loadTestRegistry(ctx context.Context) *testreg.Registry {
	reg := testreg.Registry{}
	if r.d.Bucket != nil {
		var err error
		if reg, err = r.testStore().Load(ctx); err != nil {
			r.d.Log.Warn("test registry not read; selecting without history", "err", safetext.OneLine(r.redact(err.Error())))
			reg = testreg.Registry{}
		}
	}
	return &reg
}

// previousFailures is the test files the runs this one continues failed, by the
// newest result of each. The registry may not say so: a later run's failure of
// the same file replaces it. unplaced is whether one ended on a failure no file
// is known for. With an error it is what was read before it.
func (r *run) previousFailures(ctx context.Context) (failed []string, unplaced bool, err error) {
	if r.d.Bucket == nil {
		return nil, false, nil
	}
	newest := map[string]bool{}
	id := r.spec.PreviousRun
	// shortcut: a failure more than publishChainDepth runs back is not seen;
	// carry failures forward in tests.json if chains get that long.
	for n := 0; id != "" && err == nil && n < publishChainDepth; n++ {
		var res *testreg.RunResult
		if res, err = r.testStore().ResultMax(ctx, id, maxPreviousResult); err != nil {
			break
		}
		if res != nil {
			unplaced = unplaced || res.Unplaced
			for _, f := range res.Files {
				if _, ok := newest[f.Path]; !ok {
					newest[f.Path] = f.Failed || slices.Contains(res.Failing, f.Path)
				}
			}
			// The cases of the last verify may not have been kept.
			for _, f := range res.Failing {
				if _, ok := newest[f]; !ok {
					newest[f] = true
				}
			}
		}
		var rec *runstore.Record
		rec, err = r.d.Store.Sibling(id).ReadRecord(ctx)
		id = ""
		switch {
		case errors.Is(err, runstore.ErrNotFound):
			// It had one when it was followed: deleted, its results with it.
			err = nil
		case err == nil:
			passed, whole, ran := lastTestVerify(rec.Verify)
			if passed && whole {
				// Nothing the runs before it failed is still failing. A selected
				// pass does not say so: it may have run none of it.
				break
			}
			if res == nil && ran && !passed {
				unplaced = true
			}
			if rec.FollowUp != nil {
				id = rec.FollowUp.PreviousRun
			}
		}
	}
	maps.DeleteFunc(newest, func(_ string, failed bool) bool { return !failed })
	return slices.Sorted(maps.Keys(newest)), unplaced, err
}

// lastTestVerify says how the last test verify a run's own records hold ended,
// and whether it was of the whole command. A rerun of the failed tests is the
// end of the verify it completes. It reads an earlier run's records, so only
// Passed counts, never Excused (D5409).
func lastTestVerify(records []verify.Record) (passed, whole, ran bool) {
	selected := false
	for _, v := range records {
		if v.Kind != verify.KindTest || !v.Runner {
			continue
		}
		selected = selected || v.TestSelection != nil
		if !v.Rerun {
			// Between rounds the failures alone run again, and a verify since a
			// selected pass measures from a commit that was not whole.
			whole = v.TestSelection == nil && v.ScopeFilter == "" && v.Scope != verify.ScopeFailed &&
				!(v.Scope == verify.ScopeSince && selected)
		}
		// A rerun is no more whole than the test it follows.
		whole = whole && (!v.Passed || v.Incomplete == "")
		passed, ran = v.Passed, true
	}
	return passed, whole, ran
}

// lastFailures is the test files the run's last test verify failed, and whether
// it failed something no test file holds: a build, a timeout, or a report that
// names no file.
func (r *run) lastFailures() (files []string, unplaced bool) {
	byID := map[string]verify.TestCase{}
	// cleared is what passed again since the last verify that ran a selection.
	var cleared []verify.TestCase
	for _, v := range r.runnerVerifyRecords() {
		if v.Kind != verify.KindTest {
			continue
		}
		if !v.Rerun && v.Scope != verify.ScopeFailed {
			cleared = nil
		}
		for _, id := range v.Flaky {
			if c, ok := byID[id]; ok {
				cleared = append(cleared, c)
			}
		}
		for _, c := range v.FailedCases {
			byID[c.ID] = c
		}
		files, unplaced = nil, false
		if v.Passed {
			continue
		}
		// A failure a rerun did not report again is in Failed alone.
		cases := slices.Clone(v.FailedCases)
		for _, id := range v.Failed {
			if !slices.ContainsFunc(cases, func(c verify.TestCase) bool { return c.ID == id }) {
				c, ok := byID[id]
				if !ok {
					c = verify.TestCase{ID: id}
				}
				cases = append(cases, c)
			}
		}
		placed, missing := testreg.MapCases(r.d.WorkDir, placeIncomplete(cases, cleared))
		unplaced = v.TimedOut || missing > 0 || len(cases) == 0
		for _, f := range slices.Sorted(maps.Keys(placed)) {
			if strings.HasSuffix(f, ".go") && !strings.HasSuffix(f, "_test.go") {
				// A report's `file` may name the source under test.
				unplaced = true
				continue
			}
			files = append(files, f)
		}
	}
	return files, unplaced
}

// goTestName starts what follows the package in a Go test's ID.
var goTestName = regexp.MustCompile(`^(Test|Fuzz|Example)`)

// placeIncomplete is the failed cases with each package's [incomplete] replaced
// by the tests of that package that failed too, or else by the cleared ones that
// had: their files stand for it.
func placeIncomplete(cases, cleared []verify.TestCase) []verify.TestCase {
	var out []verify.TestCase
	for _, c := range cases {
		pkg, incomplete := strings.CutSuffix(c.ID, "[incomplete]")
		if !incomplete {
			out = append(out, c)
			continue
		}
		of := func(from []verify.TestCase) (tests []verify.TestCase) {
			for _, o := range from {
				if name, same := strings.CutPrefix(o.ID, pkg); same && goTestName.MatchString(name) {
					tests = append(tests, o)
				}
			}
			return tests
		}
		switch tests := of(cleared); {
		case len(of(cases)) > 0:
		case len(tests) > 0:
			out = append(out, tests...)
		default:
			out = append(out, c)
		}
	}
	return out
}

// applyLostFailures keeps a run a draft when an earlier run's failures could
// not be read or are in no known file: its selection may never have run them.
func (r *run) applyLostFailures(dec Decision) Decision {
	r.tests.mu.Lock()
	defer r.tests.mu.Unlock()
	if !dec.Ready {
		return dec
	}
	if _, whole, _ := lastTestVerify(r.runnerVerifyRecords()); whole {
		return dec
	}
	switch {
	case r.tests.failedUnread != nil:
		return blockedDecision(ReasonUnreadFailures, failure.Unclassified)
	case r.tests.unplaced:
		return blockedDecision(ReasonUnplacedFailures, failure.Unclassified)
	}
	return dec
}

// startSummaries summarizes, once a run and beside its stages, the test files
// the model was shown (D5014). The caller holds r.tests.mu.
func (r *run) startSummaries(ctx context.Context, reg testreg.Registry, sel testreg.Selection) {
	if !r.keepsTestHistory() {
		return
	}
	var files []string
	for _, p := range sel.End {
		if p.Rule == 4 {
			files = append(files, p.Path)
		}
	}
	files = append(files, sel.Shown...)
	// The stage whose verify asked may end first; the run's own end stops it.
	ctx = context.WithoutCancel(ctx)
	if r.runCtx != nil {
		ctx = r.runCtx
	}
	t := &r.tests
	t.summaryMu.Lock()
	defer t.summaryMu.Unlock()
	if t.summarized != nil || t.ending {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	t.summarized, t.stopSummaries = done, cancel
	go func() {
		defer close(done)
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				r.d.Log.Warn("test summaries failed", "err", safetext.OneLine(r.redact(fmt.Sprint(p))))
			}
		}()
		sums, err := testreg.Summarize(ctx, func(ctx context.Context, system, prompt string) (testreg.Answer, error) {
			// One call at a time, and a selection waits for one at most.
			t.mu.Lock()
			defer t.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return testreg.Answer{}, err
			}
			return r.selectorAsk(ctx, system, prompt)
		}, r.d.WorkDir, reg, files)
		if err != nil {
			r.d.Log.Warn("not every test file was summarized", "err", safetext.OneLine(r.redact(err.Error())))
		}
		wctx, stop := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
		defer stop()
		if _, err := r.testStore().Fold(wctx, sums.Apply); err != nil {
			r.d.Log.Warn("the test registry was not fully updated", "err", safetext.OneLine(r.redact(err.Error())))
		}
	}()
}

// selectionKey is the changed paths, each marked when it is a regular file: a
// deleted test file that comes back changes no path, only what can be picked.
func selectionKey(dir string, changed []string) string {
	var b strings.Builder
	for _, p := range changed {
		b.WriteString(p)
		if fi, err := os.Lstat(filepath.Join(dir, p)); err == nil && fi.Mode().IsRegular() {
			b.WriteByte('+')
		}
		b.WriteByte(0)
	}
	return b.String()
}

// failedTestFiles are the test files of the cases this run's verifies failed,
// from the records in memory: the agent can write the cases files. A failure
// that no case places in a file, a build's say, keeps all its verify selected.
func (r *run) failedTestFiles() []string {
	var out []string
	for _, rec := range r.runnerVerifyRecords() {
		if rec.Kind != verify.KindTest || rec.Good() {
			continue
		}
		files, unmapped := testreg.MapCases(r.d.WorkDir, rec.FailedCases)
		out = slices.AppendSeq(out, maps.Keys(files))
		if (rec.TimedOut || unmapped > 0 || len(rec.FailedCases) == 0) && rec.TestSelection != nil {
			out = append(out, rec.TestSelection.Files...)
		}
	}
	return out
}

// rankAsk is selectorAsk within the bound on a run's ranking calls.
func (r *run) rankAsk(ctx context.Context, system, prompt string) (testreg.Answer, error) {
	if r.tests.ranked >= maxSelectorCalls {
		r.d.Log.Warn("the run's selector calls are used up; selecting by rules 1-3")
		return testreg.Answer{}, errSelector
	}
	r.tests.ranked++
	return r.selectorAsk(ctx, system, prompt)
}

// selectorAsk is the selector's testreg.Model. The caller holds r.tests.mu.
func (r *run) selectorAsk(ctx context.Context, system, prompt string) (testreg.Answer, error) {
	refused := func(why string) (testreg.Answer, error) {
		r.d.Log.Warn("the test selector's model call did not run", "err", safetext.OneLine(r.redact(why)))
		return testreg.Answer{}, errSelector
	}
	t := &r.tests
	if r.haltValue() != nil {
		return refused("the run is halted")
	}
	if _, reason := r.checkStagePool(ctx, selectorStage); reason != "" {
		return refused(reason)
	}
	// Never into the finalize reserve.
	deadline, _ := r.budget.StepDeadline(selectorTimeout)
	if !r.budget.Now().Before(deadline) {
		return refused("only the finalize reserve is left")
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	start := r.d.Now()
	answer, err := r.DirectCall(ctx, selectorStage, StepCall{
		Model: r.stageModel(selectorStage), System: system, Prompt: prompt, MaxTokens: selectorMaxTokens,
	})
	if t.calls == 0 {
		t.started = start
	}
	t.calls++
	t.took += r.d.Now().Sub(start)
	t.usd += answer.USD
	t.notional += answer.NotionalUSD
	// Read here: at the gateway's close it would hold a later stage's rise.
	t.peak = peakMemory()
	if errors.Is(err, errNoAnswer) {
		return testreg.Answer{CostUSD: answer.USD}, fmt.Errorf("%w: %w", testreg.ErrUnusableAnswer, err)
	}
	if err != nil {
		return refused(err.Error())
	}
	return testreg.Answer{Text: answer.Text, CostUSD: answer.USD}, nil
}

// closeTestSelection joins a selector call in flight, ends further ones and
// adds the selector's stage row. The gateway is closed once, so it runs once.
func (r *run) closeTestSelection() {
	t := &r.tests
	t.summaryMu.Lock()
	t.ending = true
	done, stop := t.summarized, t.stopSummaries
	t.summaryMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(summaryGrace):
			stop()
			<-done
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.usd == 0 && t.calls == 0 {
		return
	}
	calls := t.calls
	r.rec.Stages = append(r.rec.Stages, runstore.StageTiming{
		Name: selectorStage, StartedAt: t.started.UTC(), DurationS: t.took.Seconds(),
		Model: r.stageModel(selectorStage), Calls: &calls, ModelUSD: t.usd, ModelNotionalUSD: t.notional,
		PeakMemoryBytes: t.peak,
	})
}

// testSelectionResult is what the run's history says of its selections: the
// last one, what the selector cost, and the registry it was made from.
func (r *run) testSelectionResult() (*testreg.Selection, float64, testreg.Registry) {
	t := &r.tests
	t.mu.Lock()
	defer t.mu.Unlock()
	var reg testreg.Registry
	if t.registry != nil {
		reg = *t.registry
	}
	if t.last == nil {
		return nil, t.usd, reg
	}
	sel := *t.last
	sel.Loop, sel.End = slices.Clone(sel.Loop), slices.Clone(sel.End)
	return &sel, t.usd, reg
}

// selectedPass says whether v ran the files it was handed on head and they
// passed: the one reading of a record whose files need not run there again.
func selectedPass(v verify.Record, head string) bool {
	return v.Kind == verify.KindTest && v.HeadSHA == head && v.Good() && v.TestSelection != nil &&
		v.CleanTree && !v.Picked && !v.Rerun && v.Incomplete == "" && v.Scope != verify.ScopeFailed
}

// passedFiles is the test files that already passed on a clean HEAD, by this
// run's records and the inherited ones, and the newest record that says so. A
// test that failed on HEAD, on a clean tree or not, ends what passed before it.
// It trusts the test command to have run the files it was handed.
func (r *run) passedFiles(ctx context.Context) (files map[string]bool, newest *verify.Record) {
	at, ok := r.treeState(ctx)
	if !ok || !at.clean {
		return nil, nil
	}
	files = map[string]bool{}
	for _, v := range r.trustedVerifyRecords() {
		switch {
		case v.Kind == verify.KindTest && v.HeadSHA == at.head && !v.Good():
			files, newest = map[string]bool{}, nil
		case selectedPass(v, at.head):
			for _, f := range v.TestSelection.Files {
				files[f] = true
			}
			// The answer that names the newest speaks for all of them.
			v.Excused = v.Excused || newest != nil && newest.Excused
			newest = &v
		}
	}
	return files, newest
}

// leaveOutPassed is tests without the files that already passed on HEAD
// (D5144). covering is set when none is left to run: the newest of the records
// that passed them.
func (r *run) leaveOutPassed(ctx context.Context, tests *verify.TestSelection) (left *verify.TestSelection, covering *verify.Record) {
	passed, newest := r.passedFiles(ctx)
	if newest == nil {
		return tests, nil
	}
	short := *tests
	short.Files = slices.DeleteFunc(slices.Clone(tests.Files), func(f string) bool { return passed[f] })
	short.PassedBefore, short.PassedOn, short.Whole = len(tests.Files)-len(short.Files), newest.HeadSHA, tests.Files
	if len(short.Files) == 0 {
		return &short, newest
	}
	return &short, nil
}

// coveredEnd is D5006: covering, and the records before it on HEAD, passed every
// file of the last verify's list, so that verify is skipped and covering stands
// for it.
func (r *run) coveredEnd(covering verify.Record, files int) {
	mark := func(records []verify.Record) {
		for i := range records {
			if v := &records[i]; v.N == covering.N && v.FromRun == covering.FromRun {
				sel := *v.TestSelection
				sel.Covered, sel.Selected, sel.PassedBefore = true, files, 0
				v.TestSelection = &sel
			}
		}
	}
	r.verifiesMu.Lock()
	mark(r.runnerVerifies)
	mark(r.inherited)
	r.verifiesMu.Unlock()
	r.d.Log.Info("skipping the run's last verify: its selection already passed on this commit",
		"record", covering.N, "from_run", covering.FromRun, "files", files)
	if covering.FromRun == "" {
		r.rec.FinalVerifyReused = covering.N
	} else {
		// An empty list keeps the record's own count: 0 would read as a whole pass.
		r.mu.Lock()
		r.rec.InheritedVerify.Selected = cmp.Or(files, r.rec.InheritedVerify.Selected)
		r.mu.Unlock()
	}
	r.finalVerifyRan = true
}
