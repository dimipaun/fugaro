package runner

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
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
)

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
	// The selector's calls, for its stage row.
	calls         int
	started       time.Time
	took          time.Duration
	usd, notional float64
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
	if key := selectionKey(r.d.WorkDir, changed); t.last == nil || t.key != key {
		if t.registry == nil {
			t.registry = r.loadTestRegistry(ctx)
		}
		req := testreg.Request{
			Dir: r.d.WorkDir, Changed: changed, Brief: r.spec.Task, Registry: *t.registry,
			LoopBudget: r.wf.TestSelection.LoopBudget.Duration, FinalBudget: r.wf.TestSelection.FinalBudget.Duration,
		}
		sel := testreg.Budgeted{}
		if !t.closed {
			sel.Model = r.selectorAsk
		}
		got, err := sel.Select(ctx, req)
		if err != nil {
			return whole(err.Error())
		}
		t.key, t.last = key, &got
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
	return &verify.TestSelection{Files: slices.Sorted(maps.Keys(files)), Total: max(t.last.Total, len(files)), End: end}
}

func (r *run) loadTestRegistry(ctx context.Context) *testreg.Registry {
	reg := testreg.Registry{}
	if r.d.Bucket != nil {
		var err error
		if reg, err = (testreg.BucketStore{Bucket: r.d.Bucket, Slug: r.d.Store.Slug()}).Load(ctx); err != nil {
			r.d.Log.Warn("test registry not read; selecting without history", "err", safetext.OneLine(r.redact(err.Error())))
			reg = testreg.Registry{}
		}
	}
	return &reg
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
		if rec.Kind != verify.KindTest || rec.Passed {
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

// selectorAsk is the selector's testreg.Model. The caller holds r.tests.mu.
func (r *run) selectorAsk(ctx context.Context, system, prompt string) (testreg.Answer, error) {
	refused := func(why string) (testreg.Answer, error) {
		r.d.Log.Warn("the test selector's model call did not run; selecting by rules 1-3", "err", safetext.OneLine(r.redact(why)))
		return testreg.Answer{}, errSelector
	}
	t := &r.tests
	if t.calls >= maxSelectorCalls {
		return refused("the run's selector calls are used up")
	}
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
	if err != nil {
		return refused(err.Error())
	}
	return testreg.Answer{Text: answer.Text, CostUSD: answer.USD}, nil
}

// closeTestSelection joins a selector call in flight, ends further ones and
// adds the selector's stage row. The gateway is closed once, so it runs once.
func (r *run) closeTestSelection() {
	t := &r.tests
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

// coveredEnd is D5006: the last verify is skipped when this run's own selected
// verifies on a clean HEAD already passed every file of the end list, with no
// failure on it since. The newest of them then stands for the last verify.
// It trusts the test command to have run the files it was handed.
func (r *run) coveredEnd(ctx context.Context, files []string) bool {
	head, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return false
	}
	if clean, err := r.repo.IsClean(ctx); err != nil || !clean {
		return false
	}
	passed := map[string]bool{}
	n := 0
	for _, v := range r.runnerVerifyRecords() {
		if v.Kind != verify.KindTest || v.HeadSHA != head {
			continue
		}
		if !v.Passed {
			passed, n = map[string]bool{}, 0
			continue
		}
		if v.TestSelection == nil || !v.CleanTree || v.Picked || v.Rerun || v.Scope == verify.ScopeFailed {
			continue
		}
		for _, f := range v.TestSelection.Files {
			passed[f] = true
		}
		n = v.N
	}
	if n == 0 || slices.ContainsFunc(files, func(f string) bool { return !passed[f] }) {
		return false
	}
	r.verifiesMu.Lock()
	for i := range r.runnerVerifies {
		if v := &r.runnerVerifies[i]; v.N == n {
			sel := *v.TestSelection
			sel.Covered, sel.Selected = true, len(files)
			v.TestSelection = &sel
		}
	}
	r.verifiesMu.Unlock()
	r.d.Log.Info("skipping the run's last verify: its selection already passed on this commit", "record", n, "files", len(files))
	r.rec.FinalVerifyReused = n
	r.finalVerifyRan = true
	return true
}
