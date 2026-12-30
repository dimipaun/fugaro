package verify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

// shards.go runs a workflow whose test is a list of named shards (test-shards
// spec, reconciliation R3/R4): verify.Run selects them from the pull request's
// change, the launch's variables and the agent's pick, runs each in sequence,
// and records each one's result. Shard is the settings file's own type, so the
// engine starts beside command-lists' version-2 decode without waiting on it.

// Shard is one named test shard as the settings file carries it: a name, the
// lines it runs, the conditions that select it, and its own reports and rerun
// syntax over the workflow's (spec §1). A shard without When always runs; a
// shard without Reports or RerunFailed takes the workflow's.
type Shard struct {
	Name        string              `json:"name"`
	Run         []string            `json:"run"`
	When        ShardWhen           `json:"when,omitempty"`
	Reports     []string            `json:"reports,omitempty"`
	RerunFailed *config.RerunFailed `json:"rerun_failed,omitempty"`
}

// ShardWhen is a shard's conditions: changed globs and variable names. A shard
// runs when any of them matches.
type ShardWhen struct {
	Changed []string `json:"changed,omitempty"`
	Env     []string `json:"env,omitempty"`
}

// ShardResult is one shard's place in a verify record (R5): whether it ran and
// why, and its own counts and failures beside the record's flat Failed list.
type ShardResult struct {
	Name      string   `json:"name"`
	Ran       bool     `json:"ran"`
	Why       string   `json:"why,omitempty"`
	ExitCode  int      `json:"exit_code,omitempty"`
	Passed    bool     `json:"passed,omitempty"`
	Excused   bool     `json:"excused,omitempty"`
	Tests     int      `json:"tests,omitempty"`
	Failures  int      `json:"failures,omitempty"`
	Skipped   int      `json:"skipped,omitempty"`
	Failed    []string `json:"failed,omitempty"`
	Flaky     []string `json:"flaky,omitempty"`
	DurationS float64  `json:"duration_s,omitempty"`
}

// Why a shard ran, or that the selection could not narrow at all.
const (
	whyChanged    = "changed"
	whyEnv        = "env"
	whyAlways     = "always"
	whyPicked     = "picked"
	whyFailed     = "failed"
	whyAll        = "all"
	whyNoBase     = "no base"
	whyUnreadable = "unreadable change"

	selectionNone = "no shard selected"
)

// shardPlan is one shard's place in the verify being run: whether it runs, why,
// the command it runs (its own run, or a rerun command over the IDs it
// retries), those IDs, and whether a rerun runs the shard whole.
type shardPlan struct {
	shard   Shard
	ran     bool
	why     string
	command string
	retried []string
	whole   bool
	// carried is an excused shard's earlier result: not run again, its
	// failures still the record's, so the record cannot claim they passed.
	carried *ShardResult
}

// validatePick refuses an agent's `--shard` where it does not apply: over the
// final verify or a rerun, over a workflow without shards of that kind, or
// naming a shard the workflow does not have (R7).
func validatePick(o Options, s Settings) error {
	if len(o.Pick) == 0 {
		return nil
	}
	shards, kind := s.Shards, "test"
	switch {
	case o.Kind == KindBuild:
		shards, kind = s.BuildShards, "build"
	case o.Kind != KindTest:
		return errors.New("--shard only applies to test or build")
	}
	switch {
	case o.Final:
		return errors.New("--shard does not apply to --final")
	case o.Rerun:
		return errors.New("--shard does not apply to --rerun-failed")
	case len(shards) == 0:
		return fmt.Errorf("this workflow has no %s shards to pick; commands.%s runs as one command", kind, kind)
	}
	names := make([]string, 0, len(shards))
	for _, sh := range shards {
		names = append(names, sh.Name)
	}
	for _, n := range o.Pick {
		if !slices.Contains(names, n) {
			return fmt.Errorf("unknown shard %q; this workflow has: %s", n, strings.Join(names, ", "))
		}
	}
	return nil
}

// runSharded selects and runs a sharded workflow's test, recording each
// shard's result. It mirrors the non-sharded scopes: `run` for the final
// verify, `since` for an in-between one, `retry`/`failed` for a rerun of the
// failures, and a pick for exactly the shards the agent named.
func runSharded(ctx context.Context, o Options, s Settings, repo *gitops.Repo, now func() time.Time, env []string, sha string, clean bool) (Record, error) {
	var prev *Record
	var retried []string
	scope := Scope("")
	base := ""
	selection := ""
	var plans []shardPlan
	var recBase *string

	switch {
	case o.AllShards:
		// The gate checks the repository, not a change: no earlier failure or pick
		// narrows it, and the record keeps a since scope (R10).
		scope = ScopeSince
		b, err := lastPassingHead(ctx, repo, o, sha)
		if err != nil {
			return Record{}, err
		}
		base = b
		selection = sinceSelection(base)
		plans = allPlans(s)
	case o.Rerun:
		p, err := previousTest(o)
		if err != nil {
			return Record{}, err
		}
		if err := rerunPrev(p, s, sha, clean); err != nil {
			return Record{}, err
		}
		prev, retried = p, Unknown(s.Known, p.Failed)
		scope, base = ScopeRetry, p.HeadSHA
		rb := baseOf(p)
		recBase = &rb
		// As in Run: a rerun keeps the scope and the base of the record whose
		// failures it clears rather than claiming the commit it ran on as what
		// it measured (D3503).
		if p.Scope == ScopeFailed || p.Scope == ScopeSince {
			scope, base = p.Scope, baseOf(p)
		}
		selection = selectionFailed
		plans = failedPlans(s, p)
	case len(o.Pick) > 0:
		scope = ScopeSince
		b, err := lastPassingHead(ctx, repo, o, sha)
		if err != nil {
			return Record{}, err
		}
		base = b
		selection = sinceSelection(base)
		plans = pickPlans(s, o.Pick)
	case o.Final:
		p, err := retryAfterFailureSharded(ctx, repo, o, s, sha)
		if err != nil {
			return Record{}, err
		}
		if prev = p; prev == nil {
			prev = firstAttempt(o, sha)
		}
		scope, base = ScopeRun, s.BaseSHA
		selection = selectionWholeChange
		plans, selection = selectPlans(ctx, repo, s, base, selection)
	default:
		p, err := retryAfterFailureSharded(ctx, repo, o, s, sha)
		if err != nil {
			return Record{}, err
		}
		if p != nil {
			plans = failedPlans(s, p)
		}
		// With only known tests left to clear, no shard runs by name.
		if slices.ContainsFunc(plans, func(p shardPlan) bool { return p.ran }) {
			prev, retried = p, Unknown(s.Known, p.Failed)
			scope, base = ScopeFailed, p.HeadSHA
			selection = selectionFailed
		} else {
			scope = ScopeSince
			b, err := lastPassingHead(ctx, repo, o, sha)
			if err != nil {
				return Record{}, err
			}
			base = b
			selection = sinceSelection(base)
			// A shard selects itself by diffing the change since the base it
			// is handed (R3), so one that measured nothing is given the frozen
			// commit rather than the base branch a command would have to
			// resolve for itself.
			plans, selection = selectPlans(ctx, repo, s, commandBase(base, s.BaseSHA), selection)
		}
	}

	if recBase == nil {
		b := commandBase(base, s.BaseSHA)
		recBase = &b
	}
	if o.BeforeShards != nil {
		var names []string
		for _, p := range plans {
			if p.ran {
				names = append(names, p.shard.Name)
			}
		}
		if len(names) > 0 {
			o.BeforeShards(ctx, names)
		}
	}
	return executeShards(ctx, o, s, now, env, sha, clean, scope, *recBase, commandBase(base, s.BaseSHA), selection, prev, retried, plans)
}

// retryAfterFailureSharded is retryAfterFailure for a sharded workflow: the
// failing record a fix round follows, with no requirement that the workflow
// configure rerun_failed, since a shard without one re-runs whole (R3).
func retryAfterFailureSharded(ctx context.Context, repo *gitops.Repo, o Options, s Settings, head string) (*Record, error) {
	prev, err := previousTest(o)
	if err != nil {
		return nil, err
	}
	if prev == nil || prev.Good() || !prev.CleanTree || prev.HeadSHA == "" || prev.HeadSHA == head || len(prev.Failed) == 0 {
		return nil, nil
	}
	on, err := repo.IsAncestor(ctx, prev.HeadSHA, head)
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, nil
	}
	return prev, nil
}

// rerunPrev is the checks the non-sharded rerunCommand makes, for a sharded
// explicit rerun: there is a previous test run, it failed with failures, and
// it ran on the current commit with a clean tree.
func rerunPrev(prev *Record, s Settings, sha string, clean bool) error {
	if prev == nil {
		return errors.New("no previous `fugaro verify test` run to rerun")
	}
	if prev.TimedOut {
		return errRerunTimedOut
	}
	if len(prev.Failed) == 0 || prev.Excused {
		return errors.New("the previous test run has no failed tests to rerun")
	}
	if prev.HeadSHA != sha || !prev.CleanTree || !clean {
		return errors.New("--rerun-failed needs the previous test run to be on the current commit with a clean working tree; run `fugaro verify test` first")
	}
	return nil
}

// pickPlans is the agent's pick: exactly the named shards run, and every other
// shard is recorded as skipped (R3).
func pickPlans(s Settings, pick []string) []shardPlan {
	plans := make([]shardPlan, 0, len(s.Shards))
	for _, sh := range s.Shards {
		if slices.Contains(pick, sh.Name) {
			plans = append(plans, shardPlan{shard: sh, ran: true, why: whyPicked, command: joinRun(sh.Run)})
			continue
		}
		plans = append(plans, shardPlan{shard: sh})
	}
	return plans
}

// selectPlans selects the shards a `run` or `since` verify runs: every shard a
// changed path selects, every shard without when:, and every shard a launch
// variable selects (R3). It fails closed — every shard runs, and selection says
// why — when a shard needs the change and the base is unresolved or the change
// cannot be read.
func selectPlans(ctx context.Context, repo *gitops.Repo, s Settings, base, selection string) ([]shardPlan, string) {
	needChanged := false
	for _, sh := range s.Shards {
		if len(sh.When.Changed) > 0 {
			needChanged = true
			break
		}
	}
	var paths []string
	failWhy := ""
	if needChanged {
		switch {
		case base == "":
			failWhy = whyNoBase
		default:
			p, err := repo.ChangedPaths(ctx, base)
			if err != nil {
				failWhy = whyUnreadable
			} else {
				paths = p
			}
		}
	}
	if failWhy != "" {
		selection = "every shard: " + failReason(failWhy)
	}
	plans := make([]shardPlan, 0, len(s.Shards))
	for _, sh := range s.Shards {
		switch {
		case failWhy != "":
			plans = append(plans, shardPlan{shard: sh, ran: true, why: failWhy, command: joinRun(sh.Run)})
		case len(sh.When.Changed) == 0 && len(sh.When.Env) == 0:
			plans = append(plans, shardPlan{shard: sh, ran: true, why: whyAlways, command: joinRun(sh.Run)})
		case envSelected(sh.When.Env, s.ShardEnv):
			plans = append(plans, shardPlan{shard: sh, ran: true, why: whyEnv, command: joinRun(sh.Run)})
		case globsSelected(sh.When.Changed, paths):
			plans = append(plans, shardPlan{shard: sh, ran: true, why: whyChanged, command: joinRun(sh.Run)})
		default:
			plans = append(plans, shardPlan{shard: sh})
		}
	}
	return plans, selection
}

// failedPlans is the `failed` or `retry` selection: each shard that failed
// re-runs its own failures with its own rerun_failed, else the workflow's, else
// the whole shard (R3, F17). A shard that failed naming no test, or was selected
// and never ran, runs whole too; one that passed or was not selected is skipped.
func failedPlans(s Settings, prev *Record) []shardPlan {
	plans := make([]shardPlan, 0, len(s.Shards))
	for _, sh := range s.Shards {
		ps := prevShardResult(prev, sh.Name)
		if ps == nil {
			ps = &ShardResult{Ran: true} // nothing says it passed, so it runs whole
		}
		if ps.Excused {
			plans = append(plans, shardPlan{shard: sh, carried: ps})
			continue
		}
		if ps.Passed || (!ps.Ran && ps.Why == "") {
			plans = append(plans, shardPlan{shard: sh})
			continue
		}
		rf := sh.RerunFailed
		if rf == nil {
			rf = s.RerunFailed
		}
		failed := Unknown(s.Known, ps.Failed)
		whole := rf == nil || len(failed) == 0
		command := joinRun(sh.Run)
		if !whole {
			command = RerunCommand(*rf, failed)
		}
		plans = append(plans, shardPlan{shard: sh, ran: true, why: whyFailed, command: command, retried: failed, whole: whole})
	}
	return plans
}

// prevShardFailed is one shard's failures in the record a fix round follows.
func prevShardFailed(prev *Record, name string) []string {
	for _, sr := range prev.Shards {
		if sr.Name == name {
			return sr.Failed
		}
	}
	return nil
}

// prevShardResult is one shard's whole result in an earlier record, for the
// counts a failed-only verify keeps from it.
func prevShardResult(prev *Record, name string) *ShardResult {
	for i, sr := range prev.Shards {
		if sr.Name == name {
			return &prev.Shards[i]
		}
	}
	return nil
}

// executeShards runs the planned shards in sequence under one timeout, reading
// each shard's reports fresh since its own start, and builds the record (R4).
// A failing shard does not stop the next. A shard that cannot run because the
// timeout has passed is recorded as skipped. selectBase is what each shard's
// command is handed (commandBase), while the record keeps base, the base the
// verify recorded as its own base (D3503).
func executeShards(ctx context.Context, o Options, s Settings, now func() time.Time, env []string, sha string, clean bool, scope Scope, base, selectBase, selection string, prev *Record, retried []string, plans []shardPlan) (Record, error) {
	start := now()
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if s.TimeoutS > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(s.TimeoutS)*time.Second)
	}
	defer cancel()
	tail := logtail.New(logtail.DefaultLines, storedLineBytes)

	rec := Record{
		Kind: KindTest, Rerun: o.Rerun, Scope: scope, HeadSHA: sha, CleanTree: clean,
		BaseSHA: &base, Retried: retried, Selection: selection, StartedAt: start.UTC(),
		Picked: len(o.Pick) > 0, ShardEnv: ShardEnvPairs(s.ShardEnv),
		ScopeFilter: ScopeFilterText(s.VerifyRun, s.VerifyPackages),
		Runner:      o.Runner,
	}
	if o.Rerun && prev.Picked {
		// The shards the pick left out never ran.
		rec.Picked = true
	}
	if o.Rerun {
		rec.Incomplete = prev.Incomplete
	}
	results := make([]ShardResult, 0, len(plans))
	anyRan, timedOut, casesTotal := false, false, 0
	// A shard is judged by its own reports, never another's.
	anyUnfinished, otherFailure := false, false
	for _, p := range plans {
		sr := ShardResult{Name: p.shard.Name, Why: p.why}
		if p.ran && runCtx.Err() != nil {
			// A selected shard left unrun must fail the verify, as the
			// unsharded path does when procgroup returns the context's error.
			if !errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return Record{}, runCtx.Err()
			}
			timedOut = true
		}
		if !p.ran || runCtx.Err() != nil {
			if c := p.carried; c != nil {
				sr.Excused, sr.Failed, sr.Failures = true, c.Failed, len(c.Failed)
			}
			results = append(results, sr)
			continue
		}
		cmdBase, cmdScope := selectBase, scope
		if p.whole && scope == ScopeRetry {
			// Measured from the current head, a whole shard could select nothing.
			cmdBase, cmdScope = commandBase(base, s.BaseSHA), ScopeRun
		}
		// Shards can share report paths: a report written before this one
		// starts must fall outside the slack, or it is read as its own.
		time.Sleep(mtimeSlack)
		shStart := now()
		var stdout, stderr dockerMatcher
		code, runErr := procgroup.Run(runCtx, procgroup.Cmd{
			Name: "sh", Args: []string{"-c", p.command}, Fence: o.Fence, Dir: s.RepoDir,
			Env:    shardCommandEnv(env, cmdBase, cmdScope, s, p.shard),
			Stdout: io.MultiWriter(&stdout, tee(o.Stdout, tail)), Stderr: io.MultiWriter(&stderr, tee(o.Stderr, tail)), Grace: commandGrace,
		})
		shTimedOut := errors.Is(runErr, context.DeadlineExceeded)
		if runErr != nil && !shTimedOut {
			return Record{}, runErr
		}
		sr.Ran = true
		sr.ExitCode = code
		sr.DurationS = now().Sub(shStart).Seconds()
		cases, err := ReadCases(s.RepoDir, shardReports(p.shard, s), shStart.Add(-mtimeSlack))
		if err != nil {
			return Record{}, err
		}
		switch {
		case prev == nil:
			sr.Tests, sr.Skipped, sr.Failed = summarize(cases)
		case scope == ScopeRun:
			// The final verify ran the whole selection, so its counts are
			// that selection's; flaky and failed still compare against the
			// earlier failure, per shard, so a test that failed before and
			// passes now is recorded flaky (F16).
			sr.Tests, sr.Skipped, _ = summarize(cases)
			sr.Flaky, sr.Failed = compareWhole(prevShardFailed(prev, p.shard.Name), cases, !shTimedOut && finished(p.command, code, cases), true)
		default:
			if p.whole {
				sr.Tests, sr.Skipped, _ = summarize(cases)
			} else if ps := prevShardResult(prev, p.shard.Name); ps != nil {
				sr.Tests, sr.Skipped = ps.Tests, ps.Skipped
			}
			sr.Flaky, sr.Failed = compareRerun(prevShardFailed(prev, p.shard.Name), cases)
		}
		if rec.NoDocker == nil {
			rec.NoDocker = missingDocker(code, shTimedOut, cases, &stdout, &stderr)
		}
		if rec.Incomplete == "" {
			rec.Incomplete = incomplete(p.command, code, cases)
		}
		shUnfinished := unfinished(code, shTimedOut, cases)
		anyUnfinished = anyUnfinished || shUnfinished
		otherFailure = otherFailure || namesFailure(cases) || code != 0 && !shUnfinished
		rec.OwnFailure = rec.OwnFailure || ownFailure(cases)
		rec.Named = append(rec.Named, namedTests(cases)...)
		if rec.Incomplete == "" && (shUnfinished || !o.Rerun && len(sr.Failed) > 0 && !finished(p.command, code, cases)) {
			rec.Incomplete = unnamedFailure
		}
		sr.Failures = len(sr.Failed)
		sr.Passed = code == 0 && !shTimedOut && sr.Failures == 0
		sr.Excused = !sr.Passed && len(p.shard.Run) <= 1 && excused(s.Known, sr.Failed, code, shTimedOut, cases)
		timedOut = timedOut || shTimedOut
		anyRan = true
		casesTotal += len(cases)
		results = append(results, sr)
	}

	rec.Shards = results
	for _, sr := range results {
		if !sr.Ran && !sr.Excused {
			continue
		}
		rec.Tests += sr.Tests
		rec.Skipped += sr.Skipped
		rec.Failed = append(rec.Failed, sr.Failed...)
		rec.Flaky = append(rec.Flaky, sr.Flaky...)
		if sr.Ran && !sr.Passed && rec.ExitCode == 0 {
			if rec.ExitCode = sr.ExitCode; rec.ExitCode == 0 {
				rec.ExitCode = 1
			}
		}
	}
	rec.Failures = len(rec.Failed)
	rec.TimedOut = timedOut
	rec.Unfinished = !timedOut && anyUnfinished && !otherFailure
	rec.Named = namedOrEarlier(rec.Named, o, sha)
	rec.Passed = !timedOut
	// Excused: every shard that did not pass is excused, and no timeout.
	rec.Excused = !timedOut
	for _, sr := range results {
		if (sr.Ran || sr.Excused) && !sr.Passed {
			rec.Passed = false
			rec.Excused = rec.Excused && sr.Excused
		}
	}
	rec.Excused = rec.Excused && !rec.Passed && rec.Incomplete == ""
	if !anyRan {
		rec.Selection = selectionNone
	} else if casesTotal == 0 {
		// A shard that ran and left no report is warned about exactly as the
		// unsharded path warns, sentences spelled out in both because
		// internal/cli's docs test reads them from verify.go and the console's
		// scrub mirrors them.
		if s.ReportsDeclared {
			rec.Warning = "no JUnit reports found under " + strings.Join(s.Reports, ", ")
		} else {
			rec.Warning = "this workflow declares no test report paths, so the record carries no test counts"
		}
	}
	rec.DurationS = now().Sub(start).Seconds()
	if err := writeRecord(o.StateDir, &rec); err != nil {
		return Record{}, err
	}
	if err := writeLog(o.StateDir, rec.N, tail.String()); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// shardCommandEnv is env with the selection variables set and the launch's
// variables beside them, so a shard's command sees both (R3, R6).
func shardCommandEnv(env []string, base string, scope Scope, s Settings, sh Shard) []string {
	out := envWithSelection(env, base, scope, s.VerifyRun, s.VerifyPackages)
	for _, pair := range ShardEnvPairs(s.ShardEnv) {
		name, _, _ := strings.Cut(pair, "=")
		out = append(removeEnv(out, name), pair)
	}
	return out
}

// removeEnv is env without every entry naming name.
func removeEnv(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if n, _, _ := strings.Cut(e, "="); n == name {
			continue
		}
		out = append(out, e)
	}
	return out
}

// shardReports is a shard's report globs, or the workflow's when it named none.
func shardReports(sh Shard, s Settings) []string {
	if len(sh.Reports) > 0 {
		return sh.Reports
	}
	return s.Reports
}

// envSelected is whether a shard's when.env names a variable the launch set
// and no other variable, the job's own environment never counting (F9).
func envSelected(names []string, vars map[string]string) bool {
	for _, n := range names {
		if v, ok := vars[n]; ok && v != "" {
			return true
		}
	}
	return false
}

// globsSelected is whether any changed path matches any of a shard's globs.
func globsSelected(globs, paths []string) bool {
	for _, g := range globs {
		for _, p := range paths {
			if ok, _ := doublestar.Match(g, p); ok {
				return true
			}
		}
	}
	return false
}

// ShardEnvPairs is a launch's variables as sorted NAME=VALUE, the shape a
// record carries them in.
func ShardEnvPairs(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, n+"="+m[n])
	}
	return out
}

// failReason is one line saying why a selection could not narrow, for the
// record's selection text.
func failReason(why string) string {
	if why == whyNoBase {
		return "the base commit could not be resolved"
	}
	return "the changed paths could not be read"
}

// joinRun is command-lists' join (config.joinCommand) for one shard's lines: a
// one-item run is its item verbatim, a longer one puts each item on its own
// line as `eval '<item>'`, every item but the last followed by the return
// check that stops the run at the first failure. It mirrors config's join so a
// shard runs byte for byte as the workflow's fallback string runs it.
func joinRun(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("eval ")
		b.WriteString(shellQuote(item))
		if i < len(items)-1 {
			b.WriteString("\n__fugaro_rc=$?; [ \"$__fugaro_rc\" -eq 0 ] || exit \"$__fugaro_rc\"")
		}
	}
	return b.String()
}

// runBuildShards selects and runs a sharded workflow's build (build-shards R4).
// It selects from the pull request's whole change against the frozen base every
// time, as a build record is never chained; a pick or AllShards overrides that.
// Unlike a test shard, a build shard is handed no selection or launch values,
// reads no reports and never triggers BeforeShards, and the record keeps the
// fields a build has always left empty.
func runBuildShards(ctx context.Context, o Options, s Settings, repo *gitops.Repo, now func() time.Time, env []string, sha string, clean bool) (Record, error) {
	bs := s
	bs.Shards = s.BuildShards
	var plans []shardPlan
	switch {
	case o.AllShards:
		plans = allPlans(bs)
	case len(o.Pick) > 0:
		plans = pickPlans(bs, o.Pick)
	default:
		plans, _ = selectPlans(ctx, repo, bs, s.BaseSHA, "")
		for i := range plans {
			// A selection that failed closed ran every shard; a build says so
			// without the test-only reasons.
			if plans[i].why == whyNoBase || plans[i].why == whyUnreadable {
				plans[i].why = whyAll
			}
		}
	}

	start := now()
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if s.TimeoutS > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(s.TimeoutS)*time.Second)
	}
	defer cancel()
	tail := logtail.New(logtail.DefaultLines, storedLineBytes)
	env = withoutSelection(env)

	rec := Record{Kind: KindBuild, HeadSHA: sha, CleanTree: clean, StartedAt: start.UTC(), Picked: len(o.Pick) > 0, Runner: o.Runner}
	rec.Passed = true
	for _, p := range plans {
		sr := ShardResult{Name: p.shard.Name, Why: p.why}
		if p.ran && runCtx.Err() != nil {
			if !errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return Record{}, runCtx.Err()
			}
			rec.TimedOut = true
		}
		if !p.ran || runCtx.Err() != nil {
			rec.Shards = append(rec.Shards, sr)
			continue
		}
		shStart := now()
		var stdout, stderr dockerMatcher
		code, runErr := procgroup.Run(runCtx, procgroup.Cmd{
			Name: "sh", Args: []string{"-c", p.command}, Fence: o.Fence, Dir: s.RepoDir, Env: env,
			Stdout: io.MultiWriter(&stdout, tee(o.Stdout, tail)), Stderr: io.MultiWriter(&stderr, tee(o.Stderr, tail)), Grace: commandGrace,
		})
		shTimedOut := errors.Is(runErr, context.DeadlineExceeded)
		if runErr != nil && !shTimedOut {
			return Record{}, runErr
		}
		sr.Ran, sr.ExitCode = true, code
		sr.DurationS = now().Sub(shStart).Seconds()
		sr.Passed = code == 0 && !shTimedOut
		if rec.NoDocker == nil {
			rec.NoDocker = missingDocker(code, shTimedOut, nil, &stdout, &stderr)
		}
		rec.TimedOut = rec.TimedOut || shTimedOut
		if !sr.Passed && rec.ExitCode == 0 {
			if rec.ExitCode = code; rec.ExitCode == 0 {
				rec.ExitCode = 1
			}
		}
		rec.Shards = append(rec.Shards, sr)
	}
	for _, sr := range rec.Shards {
		if sr.Ran && !sr.Passed {
			rec.Passed = false
		}
	}
	rec.Passed = rec.Passed && !rec.TimedOut
	rec.DurationS = now().Sub(start).Seconds()
	if err := writeRecord(o.StateDir, &rec); err != nil {
		return Record{}, err
	}
	if err := writeLog(o.StateDir, rec.N, tail.String()); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// allPlans runs every shard, why "all".
func allPlans(s Settings) []shardPlan {
	plans := make([]shardPlan, 0, len(s.Shards))
	for _, sh := range s.Shards {
		plans = append(plans, shardPlan{shard: sh, ran: true, why: whyAll, command: joinRun(sh.Run)})
	}
	return plans
}
