package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/dimipaun/fugaro/internal/digest"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/stats"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

// The digest step is the report run's own work (task-governance plan T3.2,
// D320). A run-digest recipe's first step is this one (recipe.UsesDigest), and
// the runner -- never a model -- writes the run reports the repository is
// missing into docs/fugaro-reviews/, commits them, and leaves the recipe's one
// senior review to decide the pull request.
//
// What it may read is the launcher's manifest (task.DigestRuns, T3.6): the run
// IDs of this repository's records the job is allowed to read. Every ID is
// checked against a run ID's own shape before it names anything, and every
// read goes through this run's own store, so each object is under
// runs/<this repository's slug>/. On a project job, whose bucket condition
// reaches every repository's runs/ (G2), that check is the only guard there
// is, so it comes first: every ID in the manifest is checked before the first
// record is read, and one ID of any other shape refuses the step with nothing
// read. There is no listing: a list is a bucket-level call the job's
// grant cannot hold (design bucket-iam.md V7).
//
// Nothing here is a model call, and no word a record holds reaches a written
// report: the files are internal/digest's deterministic output (G1, G3), so no
// task text, address or log excerpt can travel into a possibly public
// repository through this step.

// The step's own names. The report layout itself (D321) is internal/digest's,
// which both writers of the same tree call: a report this step commits must be
// the one `fugaro runs digest` regenerates byte for byte.
const (
	// digestStageName is the stage the step records on the run. It is a stage
	// name like "provision": the record's own stage enum carries no digest
	// step, and the stage timings' names are free strings.
	digestStageName = "digest"
	// digestRecipeName is the catalog recipe a report run's record names. A
	// record naming it is a report run's without a further read; a repository's
	// or a project's own report recipe is named something else, and its run is
	// told by the manifest its task carries (digestReportRun).
	digestRecipeName = "run-digest"
)

// The step's bounds, all of them so one report run cannot spend its context on
// another repository's history.
const (
	// digestOpenPRs bounds how many open report runs the step reads the branch
	// of when it looks for one: the fetch and the tree read behind it are the
	// work this bound is for. The launcher refuses a launch while one report
	// run is in flight, so few unmerged reports are in the window at once, and
	// this bound repeats a rule that has already held rather than promising a
	// count. It is spent on open report runs alone (digestOpenBranches): a
	// record whose pull request is merged, or whose run is no report run's,
	// costs the walk an ask and nothing else, so the newer runs of a busy
	// repository cannot spend the bound before the walk reaches a report run's
	// own record.
	digestOpenPRs = 5
	// digestOpenAsks bounds the provider asks the walk makes (digestOpenBranches):
	// one per record of the manifest whose pull request the step cannot rule out
	// for free, and the manifest may name up to 5000 records (T3.6). Generous
	// on purpose -- a repository whose runs use its own recipe pays one ask per
	// such run, and the window is 40 days -- but finite, because a record is
	// untrusted input and the calls are the one thing here that costs money and
	// time. The walk stops at the bound with a warning; a report run behind it
	// is not seen, and the period it holds is written again.
	digestOpenAsks = 500
	// digestMaxPR bounds a pull-request number read from a record: a record is
	// untrusted input, and a number outside this is not one this provider
	// serves (internal/digest caps its own the same way).
	digestMaxPR = 1 << 30
)

// digestStep is the report run's first step: it writes the reports no period
// in the tree holds yet and commits them. It records its own stage on the
// record, so a report run's figures show what the step cost (nothing but the
// reads it made) beside its review's.
func (r *run) digestStep(ctx context.Context) error {
	started := r.d.Now()
	written, err := r.writeDueReports(ctx)
	if err == nil && len(written) > 0 {
		// The commit the step just made carries the verified test run the
		// pull request's readiness is decided on (outcome.go's Decide), made
		// the way the check step's own autofix commit makes one (gate.go's
		// Fixed branch): no stage of this recipe could make it, since the
		// digest step takes implement's place and no model writes a report,
		// and without it every report run's pull request would be a draft
		// whose reason names a test run no step of the recipe was asked for.
		r.verifyOnce(ctx, verify.KindTest, "the digest step's reports", true)
		if err := r.rememberDeterministicStep(ctx); err != nil {
			return err
		}
	}
	r.rec.Stages = append(r.rec.Stages, runstore.StageTiming{
		Name: digestStageName, StartedAt: started.UTC(), DurationS: r.d.Now().Sub(started).Seconds(),
	})
	r.save(ctx)
	if err != nil {
		return err
	}
	if len(written) == 0 {
		// Every period is already in the tree, and another report run has the
		// rest in an open pull request: nothing to write, nothing to review,
		// and no pull request to open. The run ends here, the way a run whose
		// check gate found nothing to fix does.
		r.endWithoutPR(ctx, "every report period is already in the tree: nothing to write")
	}
	return nil
}

// deterministicStep is the run's deterministic first step -- the one the runner
// itself executes and no model writes a byte of -- and the words this file's
// guard uses about it: the digest step of a run-digest recipe (digest.go, T3.2)
// and the commit-reports step of a commit-reports recipe (reports_commit.go,
// periodic-reviews R9, E5, D2750 and D2754).
//
// The two share this guard because they make the same promise about the pull
// request: nothing a stage did reaches the branch, and its diff against its base
// is the files the step wrote, byte for byte. For the digest step those bytes
// are the generator's (T3.3); for the commit-reports step they are the store's,
// the object the task's own sha256 describes (D2754). A run whose recipe begins
// with no such step has none, and this guard is then not that run's at all.
type deterministicStep struct {
	name  string // how the guard's messages name it: "the digest step", "the commit-reports step"
	bytes string // whose bytes the pull request must carry: "the generator's", "the store's"
}

// deterministicStepOf is this run's own deterministic first step, and whether it
// has one at all.
func (r *run) deterministicStepOf() (deterministicStep, bool) {
	switch {
	case r.digest:
		return deterministicStep{name: "the digest step", bytes: "the generator's"}, true
	case r.commitReports:
		return deterministicStep{name: "the commit-reports step", bytes: "the store's"}, true
	}
	return deterministicStep{}, false
}

// deterministicFinalize is the deterministic first step's last word over the
// pull request, called at finalize before the branch is pushed or the pull
// request is marked ready (T3.2's call): the run's diff against its base must be
// the files the step wrote, byte for byte (T3.3 for the digest step, D2750 for
// the commit-reports step).
//
// The step's bytes are its own commit and nowhere else, so the branch is put
// back to it (deterministicStepCommit): a report a review or a fix round edited
// is restored with it, a file a stage added anywhere else -- a CLAUDE.md, a
// skill, whatever a repository would keep -- is gone from the tree, and a file
// a stage deleted is back. Writing the bytes again here would not do, for the
// same reason in both recipes: a digest report's patterns are read over the
// reports the tree already holds (digestRows), which is exactly the tree a stage
// may have edited, and the commit-reports step's bytes come from the store's
// objects, which the launcher read and this run cannot list (D2754).
//
// The reset is also what keeps the rest of finalize out of the pull request:
// what a stage left uncommitted would otherwise be committed by the leftover
// commit at the end of it, and what a stage left untracked would be added by
// that commit's `git add -A`.
//
// A run whose reports cannot be put back is not a run whose pull request may be
// ready: the reason is recorded and the pull request stays a draft, whatever
// the branch holds, for a person to look at.
//
// The step's commit is returned, and "" when this run has no such step or the
// reports could not be put back: finalize reads the branch's tip against it once
// the leftover commit has run (deterministicRefuseChangedBranch), because the
// reset is the runner's own work over a checkout whose .git is the agent's -- a
// filter driver or a replacement object could still leave that commit carrying
// other bytes.
//
// The error is for the call site's shape and is never produced: a run whose
// reports cannot be put back is a run that failed with a reason a person reads
// (r.fail), and returning from here instead would leave finalize before it
// records what happened, so the run would end without the reason the run was
// refused.
func (r *run) deterministicFinalize(ctx context.Context) (string, error) {
	g, ok := r.deterministicStepOf()
	if !ok {
		return "", nil
	}
	defer deterministicStepCommits.Delete(r.d.StateDir)
	step, err := r.deterministicStepCommit(g)
	if err != nil {
		r.d.Log.Warn("the reports the pull request must carry cannot be put back", "step", g.name, "err", r.redact(err.Error()))
		r.fail(r.redact(err.Error()))
		return "", nil
	}
	if changed, err := r.repo.ChangedFiles(ctx, step); err == nil && len(changed) > 0 {
		// What a stage wrote is dropped here rather than shown on the pull
		// request: the run's pull request is the step's own files and nothing
		// else (writeDueReports, writeCommitReports), and the run's log is where
		// a person reads what the reset discarded.
		r.d.Log.Warn("the work after the step is discarded: the reports are put back to the bytes the step committed",
			"step", g.name, "paths", strings.Join(changed, " "))
	}
	if err := r.repo.ResetTo(ctx, step); err != nil {
		r.d.Log.Warn("putting the branch back to the step's commit failed", "step", g.name, "err", r.redact(err.Error()))
		r.fail(fmt.Sprintf("the branch could not be put back to the commit %s made, so the reports in the pull request are not %s", g.name, g.bytes))
		return step, nil
	}
	return step, nil
}

// deterministicRefuseChangedBranch refuses a report run whose branch is no
// longer the deterministic first step's own commit once the leftover commit has
// run, which is the last moment before the push: what finalize commits from here
// on is what the pull request carries, so a commit it made -- or a HEAD that is
// not the step's -- is the agent's bytes in the commit that is pushed.
//
// The reset above cannot be the whole guard, because it is git reading a
// checkout whose .git the agent wrote: a clean filter with the .git/info/
// attributes that switch it on makes `git add -A` stage different bytes than
// the step committed, so whether anything was staged is IsClean's answer --
// read with replacement refs ignored (gitops) -- and whether HEAD is still the
// step's commit is the comparison below. Nothing that leaves HEAD at the step's
// commit and stages nothing can put other bytes in the push, since a push sends
// commits.
//
// step is the commit the step made, "" when this run has no deterministic first
// step or the reports could not be put back -- a run that already failed, and
// one this refuses again for the same reason a person reads.
func (r *run) deterministicRefuseChangedBranch(ctx context.Context, step string, committed bool) {
	g, ok := r.deterministicStepOf()
	if !ok {
		return
	}
	if committed {
		r.fail(fmt.Sprintf("a stage left work that was committed at finalize, after the commit %s made, so the reports in the pull request are not %s", g.name, g.bytes))
		return
	}
	// Reading HEAD resolves the ref and never reads an object, so a
	// replacement ref the agent plants cannot change this read: what the
	// comparison against the step's own commit guards is a HEAD that a stage
	// moved, and the leftover commit above guards staged bytes.
	head, err := r.repo.HeadSHA(ctx)
	switch {
	case err != nil:
		r.d.Log.Warn("reading the branch's tip for the step's own commit failed", "step", g.name, "err", r.redact(err.Error()))
		r.fail(fmt.Sprintf("the branch's tip could not be read, so nothing says the reports in the pull request are %s", g.bytes))
	case step == "" || head != step:
		r.fail(fmt.Sprintf("the branch is not at the commit %s made, so the reports in the pull request are not %s", g.name, g.bytes))
	}
}

// deterministicStepCommits is the commit the deterministic first step made, per
// state directory: the step's word to this process, which no stage's git or
// state-directory writes can change. The branch cannot say it and neither can a
// verify record -- the checkout's history is the agent's while a stage runs, and
// so is the state directory it writes the pull request's text in, so a stage
// that amends the step's commit and rewrites the record naming it leaves both
// looking like the step's own work (deterministicStepCommit). What a stage can
// still reach is this process's memory, the way it reaches anything else the
// runner holds (it runs as the same user and can read /proc; SECURITY.md, "What
// one run's agent can reach"), which is why the commit this holds is checked
// against the record before it is put back.
var deterministicStepCommits sync.Map

// rememberDeterministicStep records the commit the deterministic first step just
// made, before the recipe's first stage runs.
func (r *run) rememberDeterministicStep(ctx context.Context) error {
	sha, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return fmt.Errorf("reading the commit the step just made failed: %w", err)
	}
	deterministicStepCommits.Store(r.d.StateDir, sha)
	return nil
}

// deterministicStepCommit is the commit the deterministic first step made, which
// holds the reports the pull request must carry.
//
// The bytes cannot be written again at finalize (deterministicFinalize), so they
// come from the run's own history -- and that history is the agent's while a
// stage runs, so being on it is not enough to be the step's commit. What is read
// instead is what the step recorded in this process before any stage ran
// (rememberDeterministicStep), which no stage's git or state-directory writes can
// change; the run's oldest test record (verify.Records, oldest first) is then
// checked against it, because the step
// verifies its own commit before any stage runs (digestStep, reportsCommitStep),
// so that record is the one made on the step's commit. A stage that amended the
// commit and rewrote the record's head_sha to name its own leaves a branch that
// still holds a commit, but not one this process made; a commit no test record
// of this run names is not the one the step made either.
//
// The record is the check, never the commit to put back: it is the agent's own
// file, so it is not something to reset a branch to.
func (r *run) deterministicStepCommit(g deterministicStep) (string, error) {
	v, ok := deterministicStepCommits.Load(r.d.StateDir)
	if !ok {
		return "", fmt.Errorf("this process did not make the commit that holds the reports %s wrote, so they cannot be put back", g.name)
	}
	step := v.(string)
	records, err := verify.Records(r.d.StateDir)
	if err != nil {
		return "", fmt.Errorf("reading this run's verify records failed, so the reports the pull request must carry cannot be put back: %w", err)
	}
	for _, rec := range records {
		if rec.Kind != verify.KindTest {
			continue
		}
		if rec.HeadSHA != step {
			return "", errors.New("the commit the reports are in is not the one this run's test run was made on")
		}
		return step, nil
	}
	return "", fmt.Errorf("this run made no test run, so nothing says which commit holds the reports %s wrote", g.name)
}

// writeDueReports writes the due periods' files and the index, and commits
// them, returning the paths it wrote.
func (r *run) writeDueReports(ctx context.Context) ([]string, error) {
	ids := r.spec.DigestRuns
	if len(ids) == 0 {
		return nil, errors.New("this task carries no digest_runs manifest, so the digest step has no record it may read: a report run is launched by `fugaro run --recipe run-digest`, which writes the manifest")
	}
	recs, dropped, err := r.digestRecords(ctx, ids)
	if err != nil {
		return nil, err
	}
	if dropped > 0 {
		// The count is the step's own: which records were left out is never a
		// word of theirs and never a name of theirs in a file (G1).
		r.d.Log.Warn("records the manifest named are not ones the reports count", "dropped", dropped, "read", len(recs))
	}
	rows, err := r.digestRows()
	if err != nil {
		return nil, err
	}
	base := "origin/" + r.diffBase()
	open, err := r.digestOpenBranches(ctx, recs)
	if err != nil {
		return nil, err
	}

	var written, keys []string
	for _, p := range digest.DuePeriods(r.d.Now()) {
		rel := digest.Dir + "/" + digest.PeriodPath(p.Key)
		held, err := r.digestHeld(ctx, base, rel, open)
		if err != nil {
			return nil, err
		}
		if held {
			continue
		}
		body, summary, ok, err := r.digestReport(ctx, p, recs, rows)
		if err != nil {
			return nil, err
		}
		if !ok {
			r.d.Log.Info("a period is due but cannot be reported yet; it is left to the next report run",
				"period", p.Key, "dim", string(p.Dim))
			continue
		}
		if err := r.writeDigestFile(rel, body); err != nil {
			return nil, err
		}
		rows = digest.WithRow(rows, p, summary)
		written, keys = append(written, rel), append(keys, p.Key)
	}
	if len(written) == 0 {
		return nil, nil
	}
	if err := r.writeDigestFile(digest.Dir+"/"+digest.IndexName, []byte(digest.IndexMarkdown(rows))); err != nil {
		return nil, err
	}
	// The runner's own commit, in the runner's voice: the reports are its work
	// and not the model's, and the message names the periods it wrote.
	sort.Strings(keys)
	if _, err := r.repo.CommitAll(ctx, "fugaro: run digest "+strings.Join(keys, ", ")); err != nil {
		return nil, fmt.Errorf("committing the reports: %w", err)
	}
	return written, nil
}

// digestRecords reads every record the manifest names: each one by name, under
// this run's own repository prefix, and never a listing.
//
// Every ID is checked before any record is read, so an ID that is not a run
// ID's shape refuses the step with nothing read, wherever it sits. It
// becomes part of an object name (runstore.Store.Sibling), so an ID carrying a
// path, another repository's slug or a scheme is exactly the read this step
// must not make: on a project job the bucket condition does not isolate
// repositories (G2), and the manifest is the launcher's word rather than a
// guarantee this step can check. A record that is not there, or does not
// decode, is one the reports do not count and the count says how many; a read
// that failed for any other reason fails the step, because a bucket that
// cannot be read is not a repository with no runs (G5).
func (r *run) digestRecords(ctx context.Context, ids []string) ([]runstore.Record, int, error) {
	if r.d.Store == nil {
		return nil, 0, errors.New("this run has no runs bucket, so the digest step cannot read a record")
	}
	for _, id := range ids {
		if !task.ValidRunID(id) {
			return nil, 0, fmt.Errorf("the digest step's manifest names %q, which is not a run ID: a report run reads only the records of its own repository (runs/%s/), so the run is refused before any record is read",
				safetext.OneLine(safetext.Strip(id)), r.d.Store.Slug())
		}
	}
	recs := make([]runstore.Record, 0, len(ids))
	dropped := 0
	for _, id := range ids {
		rec, err := r.d.Store.Sibling(id).ReadRecord(ctx)
		var syntax *json.SyntaxError
		var types *json.UnmarshalTypeError
		switch {
		case errors.Is(err, runstore.ErrNotFound), errors.As(err, &syntax), errors.As(err, &types):
			// A run that never wrote a record, or one whose record is not a
			// record: neither is a figure a report may carry.
			dropped++
			continue
		case err != nil:
			return nil, 0, fmt.Errorf("reading the record of run %s: %w", id, err)
		}
		if !task.ValidRunID(rec.RunID) || rec.FinishedAt == nil {
			// The report's own rule: a record whose run ID is not a run ID,
			// or that has not finished, is not one of any period's runs, so
			// it is counted as one the reports read past rather than handed
			// to them to skip again (internal/digest's Build skips it too).
			dropped++
			continue
		}
		recs = append(recs, *rec)
	}
	return recs, dropped, nil
}

// digestOpenBranches is the branches of this repository's report runs whose
// pull request is still open: what a report already written but not merged
// sits on. A run is one of them when its record names a pull request of its
// own, that pull request is open, and the run is a report run's -- the
// catalog's recipe by name, or the manifest its task carries
// (digestReportRun); the branch is the run's own fugaro/<run-id> and is fetched
// so its tree can be read.
//
// The walk asks in the order of what each answer costs, and the bound is spent
// last. A record whose recipe is the catalog's and is not the report recipe is
// not a report run's, and says so for free. The pull request's state is the
// provider's answer and cannot be read off the record, so it is asked about
// next: one call per record, and what keeps the task read -- a bucket read per
// record, and the one read this walk tolerates -- to the pull requests that are
// still open. digestOpenPRs is spent on the open report runs themselves, never
// on the asks: a repository whose newer runs' pull requests are merged, or
// whose runs are no report runs' at all, has them answered and skipped without
// spending it, so a record that is an open report run's is still reached
// however many newer records the manifest holds. Everything about the record is
// untrusted input, so the number is bounded and the branch name is checked
// against the shape every run branch has before it reaches a refspec.
//
// The asks are bounded of their own (digestOpenAsks), because the manifest may
// name up to 5000 records and every one of them whose recipe is not the
// catalog's costs a call. The walk stops at the bound with a warning: what it
// has not asked about it treats as a run that is no report run's, so a period
// such a run holds is written again rather than left unwritten.
func (r *run) digestOpenBranches(ctx context.Context, recs []runstore.Record) ([]string, error) {
	var out []string
	found, asked := 0, 0
	for i := range recs {
		rec := &recs[i]
		if rec.PR == nil || rec.PR.Number < 1 || rec.PR.Number > digestMaxPR {
			continue
		}
		if rec.Recipe == nil {
			continue
		}
		if name, ok := stats.ShippedName(rec.Recipe.Name, rec.Recipe.Source); ok && name != digestRecipeName {
			continue
		}
		if asked >= digestOpenAsks {
			r.d.Log.Warn("the digest step stopped asking whether a record's pull request is an open report run's: it reached its bound of provider asks, so a period an open report run holds may be written again",
				"asks", digestOpenAsks, "records", len(recs))
			break
		}
		if r.provider == nil {
			return nil, errors.New("this run has no git provider, so the digest step cannot tell an open report from a merged one")
		}
		asked++
		pr, err := r.provider.PullRequest(ctx, rec.PR.Number)
		if err != nil {
			return nil, fmt.Errorf("reading pull request #%d of a report run: %w", rec.PR.Number, err)
		}
		if pr.State != gitprov.PROpen || !task.BranchRE.MatchString(pr.SourceBranch) {
			continue
		}
		report, err := r.digestReportRun(ctx, rec)
		if err != nil {
			return nil, err
		}
		if !report {
			continue
		}
		if found >= digestOpenPRs {
			break
		}
		found++
		if err := r.repo.FetchBase(ctx, pr.SourceBranch); err != nil {
			return nil, fmt.Errorf("fetching the branch of pull request #%d: %w", rec.PR.Number, err)
		}
		out = append(out, "origin/"+pr.SourceBranch)
	}
	return out, nil
}

// digestReportRun reports whether a record is a report run's.
//
// The catalog's own report recipe answers it without a read. A repository's or
// a project's own recipe is named whatever that layer called it, so its record
// says nothing about its first step, and the launcher writes a manifest for
// any recipe whose first step is the digest step: what says such a run is a
// report run is the manifest its task carries, which is the same word the
// launcher reads (internal/cli's refuseReportRunInFlight). Without it a
// repository-sourced report run's open pull request is not seen, and the
// period it already holds is written a second time.
//
// The task is read the way the launcher's own listing reads the same object
// (internal/cli's readRun): a task.json that is not there, or that does not
// parse, leaves the run unrecognised instead of failing the step, because one
// corrupt object must not stop a repository's reports for good. The price is
// that a period such a run's open pull request holds is written again; the run
// that is still going is the launcher's own refusal's to catch, which reads
// the task the same way. A read that fails otherwise is a bucket this run
// cannot read at all, which is not a repository with no report runs (G5), and
// it fails the step.
func (r *run) digestReportRun(ctx context.Context, rec *runstore.Record) (bool, error) {
	if name, ok := stats.ShippedName(rec.Recipe.Name, rec.Recipe.Source); ok {
		return name == digestRecipeName, nil
	}
	raw, err := r.d.Store.Sibling(rec.RunID).ReadFile(ctx, "task.json")
	switch {
	case errors.Is(err, runstore.ErrNotFound):
		r.d.Log.Warn("a run whose pull request is open has no task this step can read, so it is not counted as a report run",
			"run", rec.RunID)
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading the task of run %s, whose recipe %s is not the catalog's, to tell whether its open pull request is a report run's: %w",
			rec.RunID, safetext.OneLine(safetext.Strip(rec.Recipe.Name)), err)
	}
	spec, err := task.Parse(raw)
	if err != nil {
		r.d.Log.Warn("a run whose pull request is open has a task this step cannot parse, so it is not counted as a report run",
			"run", rec.RunID)
		return false, nil
	}
	return len(spec.DigestRuns) > 0, nil
}

// digestHeld reports whether a report file is already somewhere the run must
// not write it over: on the base branch, or on the branch of an open report
// run. An unmerged report is not written twice, which is what keeps two runs
// from opening pull requests that add the same file.
func (r *run) digestHeld(ctx context.Context, base, rel string, open []string) (bool, error) {
	for _, rev := range append([]string{base}, open...) {
		mode, err := r.repo.TreeEntryMode(ctx, rev, rel)
		if err != nil {
			return false, fmt.Errorf("reading the tree of %s: %w", r.redact(rev), err)
		}
		if mode != "" {
			return true, nil
		}
	}
	return false, nil
}

// digestReport is one period's file: its body, the summary block it carries
// and whether the period can be reported at all.
//
// A day, week or month report is built from the records the manifest named. A
// year has no records of its own -- the bucket keeps 90 days of them (F24) --
// so it is its twelve monthly reports added up, and a year whose months are
// not committed yet is left to the next report run rather than written as a
// year of nothing.
func (r *run) digestReport(ctx context.Context, p digest.Period, recs []runstore.Record, rows []digest.Row) ([]byte, digest.Summary, bool, error) {
	if p.Dim == digest.ByYear {
		months := digest.MonthsOf(rows, p.Key)
		if len(months) == 0 {
			return nil, digest.Summary{}, false, nil
		}
		cur := digest.RollUp(p.Key, months)
		if cur.Period == "" {
			return nil, digest.Summary{}, false, nil
		}
		return digest.FileBody(digest.YearMarkdown(p, months, cur), rows, p, cur), cur, true, nil
	}
	d := digest.Build(recs, p)
	// No bucket, no section: a run without one has no tests.json to read.
	if r.d.Bucket != nil {
		var err error
		if d.Tests, err = digest.LoadTests(ctx, r.d.Bucket, r.d.Store.Slug(), recs, p); err != nil {
			return nil, digest.Summary{}, false, err
		}
	}
	cur := d.Summary()
	return digest.FileBody(digest.Markdown(d), rows, p, cur), cur, true, nil
}

// reportTreePath is one of a report step's own paths under the checkout, with
// every component of it checked for a symbolic link first. Both steps that
// write into the report folder walk it through here -- the digest step, under
// digest.Dir and the layout inside it, and the commit-reports step, under the
// project's designated folder and the mirror's layout inside it -- so the two
// share one rule rather than two that drift.
//
// The path is the step's own (a folder the layout or the owner fixed, and a
// name of the step's own shape inside it), but the tree it sits in is the base
// branch's, and anyone who can commit to that branch chooses what the
// components are: a docs/fugaro-reviews that is a link to the repository root,
// or a README.md inside it that is a link to the root README, would make a
// write land outside the report folder -- on a file the pull request then shows
// as changed, and over a file no report run may touch. A component that is a
// link is refused, and the step fails rather than writing anywhere else. The
// last component is what the caller's own open refuses with O_NOFOLLOW
// (writeDigestFile, writeMirrorFile), so a link planted between this check and
// that open is caught too; the components above it are what only this walk
// sees.
func (r *run) reportTreePath(rel string) (string, error) {
	path := r.d.WorkDir
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." {
			continue
		}
		path = filepath.Join(path, part)
		fi, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// What is not there yet is the step's to create.
			return filepath.Join(r.d.WorkDir, filepath.FromSlash(rel)), nil
		case err != nil:
			return "", fmt.Errorf("reading %s: %w", rel, err)
		case fi.Mode()&os.ModeSymlink != 0:
			return "", fmt.Errorf("%s is a symbolic link, and a report step neither reads nor writes through one: the report folder is the repository's to shape, but a link there would put a generated report somewhere no report run may write", rel)
		}
	}
	return filepath.Join(r.d.WorkDir, filepath.FromSlash(rel)), nil
}

// writeDigestFile writes one generated file into the checkout. rel is one of
// this file's own paths, never a name a record or a file chose.
func (r *run) writeDigestFile(rel string, body []byte) error {
	path, err := r.reportTreePath(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(rel), err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|oNoFollow, 0o644)
	if err != nil {
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	return nil
}

// digestRows reads the reports the checkout holds, oldest period first. A
// report is a file a person may edit by hand, so nothing it holds is trusted:
// a file whose block does not decode, is not one of this report's shapes, or
// names another period than its own path does is a row with no summary, and it
// is named on the log by its path -- a path this step checked against its own
// shape, never anything the file holds (G1). A markdown file whose name is not
// D321's is a report renamed out of the layout: no row at all, logged the same
// way, so a report does not leave the index without a word.
func (r *run) digestRows() ([]digest.Row, error) {
	dir, err := r.reportTreePath(digest.Dir)
	if err != nil {
		return nil, err
	}
	years, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", digest.Dir, err)
	}
	skip := func(rel string) {
		r.d.Log.Warn("a file under the report folder is not a report this run wrote; it is left out of the index's figures",
			"path", safetext.OneLine(rel))
	}
	var rows []digest.Row
	var names []string
	for _, y := range years {
		if !y.IsDir() {
			if y.Name() != digest.IndexName {
				names = append(names, y.Name())
			}
			continue
		}
		if !digest.IsYearDir(y.Name()) {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(dir, y.Name()))
		if err != nil {
			return nil, fmt.Errorf("reading %s/%s: %w", digest.Dir, y.Name(), err)
		}
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, y.Name()+"/"+e.Name())
			}
		}
	}
	for _, rel := range names {
		dim, key, ok := digest.ReportName(rel)
		if !ok {
			if strings.HasSuffix(rel, ".md") {
				skip(rel)
			}
			continue
		}
		row := digest.Row{Dim: dim, Key: key, Rel: rel}
		path, err := r.reportTreePath(digest.Dir + "/" + rel)
		if err != nil {
			return nil, err
		}
		s, read := digest.ReadRow(path, key)
		if read {
			row.Summary, row.Read = s, true
		} else {
			skip(rel)
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows, nil
}
