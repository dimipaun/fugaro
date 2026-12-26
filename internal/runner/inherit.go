package runner

import (
	"context"
	"slices"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// inheritVerifies gives a follow-up the passed test an earlier run of its chain
// left on the commit it starts on (D5140, docs/reuse-passed-tests). It walks the
// runs newest first and takes one whole chain of passing records. With none, a
// run that selects its tests takes the files the selections it read passed on
// that commit (D5144). Any doubt ends the walk, and the run's own tests decide.
func (r *run) inheritVerifies(ctx context.Context) {
	base := r.frozenBase()
	// A pair is scored from its own records alone, and a release bump changes
	// the inputs while the run goes.
	if r.follow == nil || !r.spec.PreviousRunNewest || r.review || r.evaluate || r.spec.AB != nil || len(r.spec.ReleaseBump) > 0 ||
		base == "" || r.rec.ConfigSHA256 == "" {
		return
	}
	filter := verify.ScopeFilterText(r.verifySettings.VerifyRun, r.verifySettings.VerifyPackages)
	env := verify.ShardEnvPairs(r.verifySettings.ShardEnv)
	// The stored values are redacted, so one redaction changes cannot be compared.
	if r.redact(filter) != filter || !slices.Equal(r.redactAll(env), env) {
		return
	}
	head := r.follow.startSHA
	var records []verify.Record
	// Wherever the walk ends, what it had taken is newer than the reason it ended.
	defer func() { r.inheritSelections(records, head) }()
	id := r.spec.PreviousRun
	for range publishChainDepth {
		store := r.d.Store.Sibling(id)
		rec, err := store.ReadRecord(ctx)
		if err != nil {
			r.d.Log.Warn("reading a previous run's record failed; no test is inherited", "previous_run", id, "err", r.redact(err.Error()))
			return
		}
		spec, err := store.ReadTask(ctx)
		if err != nil {
			r.d.Log.Warn("reading a previous run's task failed; no test is inherited", "previous_run", id, "err", r.redact(err.Error()))
			return
		}
		if rec.Workflow != r.rec.Workflow || rec.ConfigSHA256 != r.rec.ConfigSHA256 ||
			len(spec.ReleaseBump) > 0 || !slices.Equal(spec.PublicationInputs, r.spec.PublicationInputs) {
			return
		}
		tested := false
		var kept []verify.Record
		for _, v := range rec.Verify {
			// Across runs only Passed counts (D5409).
			v.Excused = false
			switch {
			case v.Kind != verify.KindTest:
				continue
			case !v.Passed && v.HeadSHA == head:
				// Marked or not, clean or not: a red gate's test carries no mark,
				// and one that dirtied the tree may have started on the commit.
				return
			case v.Rerun && v.Passed:
				// A runner of an earlier release may have rerun less than its
				// record says. Left out, the failure it cleared is the newest.
				continue
			case v.Runner:
				if v.ScopeFilter != filter || !slices.Equal(v.ShardEnv, env) {
					return
				}
				tested = true
			case !failedTest(v):
				continue
			}
			if v.TestSelection != nil {
				// Another run's list, whole or not: only this run's own check of
				// its list makes the commit ready.
				sel := *v.TestSelection
				sel.End, sel.Covered = false, false
				v.TestSelection = &sel
			}
			v.FromRun = id
			kept = append(kept, v)
		}
		if !tested && rec.Outcome != runstore.OutcomeReady && rec.Outcome != runstore.OutcomeDraft {
			// It was paused, crashed or red at its gate, and may hide a failure.
			return
		}
		records = append(kept, records...)
		if chain := verifiedChainOn(records, head, base); chain != nil {
			if from := chain[len(chain)-1].BaseSHA; from != nil && *from == base {
				r.inherit(chain)
			}
			records = nil
			return
		}
		if rec.InheritedVerify == nil {
			// It inherited nothing, or dropped it: no older run stands behind it.
			return
		}
		if !spec.PreviousRunNewest {
			// A run between the two may have failed and pushed nothing.
			return
		}
		id = spec.PreviousRun
	}
}

// inheritSelections inherits the selected passes on head among records, oldest
// first, for the files each lists.
func (r *run) inheritSelections(records []verify.Record, head string) {
	if r.wf.TestSelection == nil {
		return
	}
	var passes []verify.Record
	for _, v := range slices.Backward(records) {
		if v.Runner && selectedPass(v, head) && len(v.TestSelection.Files) > 0 {
			passes = append(passes, v)
		}
	}
	if len(passes) > 0 {
		r.inherit(passes)
	}
}

// inherit holds chain, newest first, as records this run trusts.
func (r *run) inherit(chain []verify.Record) {
	r.d.Log.Info("an earlier run's tests already passed on the starting commit", "records", chainText(chain))
	newest := chain[0]
	iv := &runstore.InheritedVerify{
		RunID: newest.FromRun, N: newest.N, HeadSHA: newest.HeadSHA, Tests: newest.Tests, Flaky: r.redactAll(newest.Flaky),
	}
	if sel := newest.TestSelection; sel != nil {
		iv.Selected, iv.Total = sel.Selected, sel.Total
	}
	r.rec.InheritedVerify = iv
	oldestFirst := slices.Clone(chain)
	slices.Reverse(oldestFirst)
	r.verifiesMu.Lock()
	defer r.verifiesMu.Unlock()
	r.inherited = oldestFirst
}

// trustedVerifyRecords is what readiness and the files already passed read: the
// inherited records, then this run's own. An inherited one is in no list of
// this run's records, whose numbers it does not share.
func (r *run) trustedVerifyRecords() []verify.Record {
	own := r.runnerVerifyRecords()
	r.verifiesMu.Lock()
	defer r.verifiesMu.Unlock()
	return append(slices.Clone(r.inherited), own...)
}

// heldVerifyRecords is trustedVerifyRecords without the inherited selections: a
// later commit's test never measures from a commit only some files passed on.
func (r *run) heldVerifyRecords() []verify.Record {
	return slices.DeleteFunc(r.trustedVerifyRecords(), func(v verify.Record) bool {
		return v.FromRun != "" && v.TestSelection != nil
	})
}

// dropInherited forgets what was inherited, for the rest of the run. The verify
// server calls it off the run's goroutine, so the record is written under mu.
func (r *run) dropInherited() {
	r.verifiesMu.Lock()
	r.inherited = nil
	r.verifiesMu.Unlock()
	r.mu.Lock()
	r.rec.InheritedVerify = nil
	r.mu.Unlock()
}

// dropContradicted drops what was inherited when a test the agent ran in its own
// process failed on one of its commits: readiness reads no such record. Clean or
// not, as the walk reads them; the run's last verify then decides.
func (r *run) dropContradicted() {
	inherited := map[string]bool{}
	for _, v := range r.trustedVerifyRecords() {
		if v.FromRun != "" {
			inherited[v.HeadSHA] = true
		}
	}
	if len(inherited) == 0 {
		return
	}
	records, err := r.verifyRecords()
	if err != nil || slices.ContainsFunc(records, func(v verify.Record) bool {
		return !v.Runner && v.Kind == verify.KindTest && !v.Passed && inherited[v.HeadSHA]
	}) {
		r.dropInherited()
	}
}
