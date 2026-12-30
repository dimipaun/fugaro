// Package verify runs a repository's build and test commands on behalf of the
// agent and records each result in the run's state directory (design §4.3).
package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

const (
	settingsFile = "workflow.json"
	recordsDir   = "verify"
	logsDir      = "verify-logs" // output tails, kept apart so recordsDir holds only records
	casesDir     = "verify-cases"
	// selectionPath is the file EnvTestSelection names.
	selectionPath = "test-selection"

	// commandGrace is how long a timed-out or cancelled verify command's
	// group gets between SIGTERM and SIGKILL. It is shorter than the agent
	// group's 10s, so when the agent's stage is killed, `fugaro verify`
	// (which lives in the agent's group) still has time to SIGKILL its own
	// test group before it is itself SIGKILLed and orphans that group.
	commandGrace = 5 * time.Second
)

// Settings is what the runner tells `fugaro verify` about the workflow.
type Settings struct {
	RepoDir string `json:"repo_dir"`
	Build   string `json:"build"`
	Test    string `json:"test"`
	// Lint is the check step's gate command (design generic-tool.md §1,
	// G10); "" means the recipe may not name a check step over lint.
	Lint        string              `json:"lint,omitempty"`
	RerunFailed *config.RerunFailed `json:"rerun_failed,omitempty"`
	Reports     []string            `json:"reports"`
	// ReportsDeclared is whether the workflow set `commands.reports` itself.
	// Reports carries config.DefaultReports when it did not, and by then the
	// two are indistinguishable: a test run that found no report of a workflow
	// that declared none has no globs to name, and warning about default paths
	// describes a repository that never wrote them.
	ReportsDeclared bool `json:"reports_declared,omitempty"`
	TimeoutS        int  `json:"timeout_s"`
	// VerifyRun and VerifyPackages are the launch's verify scope
	// (docs/test-level-selection/verify-scope.md): the -run filter and the
	// packages it applies to, from the task's verify_run/verify_packages. A
	// test verify hands them to the command as EnvRun/EnvPackages beside
	// EnvBase and EnvScope; both empty (the common case, and every settings
	// file written before the fields) is no scope, and a command that reads
	// neither behaves as it always has. A build and a lint are handed neither,
	// as they are handed no selection at all.
	VerifyRun      string `json:"verify_run,omitempty"`
	VerifyPackages string `json:"verify_packages,omitempty"`
	// Shards is the workflow's test as a list of named shards (test-shards
	// R1). Empty for the list form, which Settings.Test carries whole. When it
	// is set, Test is the fallback string a reader that never learns shards
	// runs, and Run selects and runs the shards instead.
	Shards []Shard `json:"shards,omitempty"`
	// BuildShards is the workflow's build as named shards (build-shards R3).
	// Build is then their joined string, which a reader that never learns
	// shards runs, and Run selects and runs the shards instead.
	BuildShards []Shard `json:"build_shards,omitempty"`
	// BaseSHA is the base branch commit the runner froze at bootstrap (R3):
	// bootstrap resolves the merge base of the base branch's commit and the
	// run's starting head before the agent starts, so the change a shard's
	// when.changed matches is measured from a SHA no ref the agent writes can
	// move. Empty when bootstrap could not resolve one, which fails closed.
	BaseSHA string `json:"base_sha,omitempty"`
	// ShardEnv is the launch's variables (the task's shard_env, `fugaro run
	// --env`): a shard's when.env matches against these and only these (F9,
	// D3973), and every shard's command is handed them (R6). Never the job's
	// own environment, where a workflow secret's variable would make a shard
	// always run.
	ShardEnv map[string]string `json:"shard_env,omitempty"`
	// TestHistory keeps each test verify's cases for the run's test history
	// (the workflow's test_selection).
	TestHistory bool `json:"test_history,omitempty"`
	// Known is the tests failing in CI that the run excuses (D5408). Held in
	// memory alone: the agent can write the settings file.
	Known []string `json:"-"`
}

// WriteSettings stores settings in stateDir and prepares the records directory.
func WriteSettings(stateDir string, s Settings) error {
	if err := os.MkdirAll(filepath.Join(stateDir, recordsDir), 0o755); err != nil {
		return fmt.Errorf("creating verify state dir: %w", err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding verify settings: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, settingsFile), data, 0o644); err != nil {
		return fmt.Errorf("writing verify settings: %w", err)
	}
	return nil
}

// mtimeSlack is how far before the command's start a report's mtime may fall
// and still count as fresh. Linux stamps file times from a coarse kernel
// clock that lags time.Now() by up to a few milliseconds, so a report a fast
// command writes at once can look older than the start; a report from an
// earlier run is older than this by far.
const mtimeSlack = 100 * time.Millisecond

// ClearState removes the settings and records an earlier run left in
// stateDir, and nothing else there.
func ClearState(stateDir string) error {
	for _, name := range []string{settingsFile, recordsDir, logsDir, casesDir, selectionPath} {
		if err := os.RemoveAll(filepath.Join(stateDir, name)); err != nil {
			return fmt.Errorf("removing stale %s: %w", name, err)
		}
	}
	return nil
}

// LoadSettings reads the settings the runner wrote.
func LoadSettings(stateDir string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(filepath.Join(stateDir, settingsFile))
	if err != nil {
		return s, fmt.Errorf("reading verify settings: %w", err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("decoding verify settings: %w", err)
	}
	return s, nil
}

// settingsFor is the settings a verify runs under: Options.Settings when the
// runner hands them from memory (R8), the state directory's file otherwise.
func settingsFor(o Options) (Settings, error) {
	if o.Settings != nil {
		return *o.Settings, nil
	}
	return LoadSettings(o.StateDir)
}

// Kind is what a verify run executes.
type Kind string

const (
	KindBuild Kind = "build"
	KindTest  Kind = "test"
	// KindLint runs Settings.Lint: the check gate's command (design
	// generic-tool.md §1, G10), also callable directly as `fugaro verify
	// lint`.
	KindLint Kind = "lint"
)

// Scope is how far back a test verify measures the change it runs, and is what
// the engine tells the command through EnvScope (D3501).
type Scope string

const (
	// ScopeSince is an in-between verify: the change since the last passing
	// test record on a commit this HEAD still contains, which EnvBase names.
	ScopeSince Scope = "since"
	// ScopeRun is the run's final verify, before it decides its outcome: the
	// whole change against the base branch, which is the selection a run that
	// knows nothing of scopes has always made.
	ScopeRun Scope = "run"
	// ScopeRetry is an explicit `fugaro verify test --rerun-failed`: the tests
	// that failed, re-run on the commit that recorded them, which a rerun
	// requires to be the current one with a clean tree. It stands for the whole
	// change the way a pending failure always did — the failures are exactly the
	// tests the last verification did not clear, and a rerun on that same commit
	// has nothing committed since it — but it does not run the failing step's
	// selection a second time. A rerun of a `failed` or `since` record keeps
	// that record's scope: its failures are not the whole change's, so clearing
	// them does not stand for it either.
	ScopeRetry Scope = "retry"
	// ScopeFailed is a test verify between fix rounds that follows a failed one
	// on an earlier head: it re-runs only the tests that failed, and nothing
	// else. It does not stand for the whole change — the change since the failing
	// record was never run, so a test it reaches that never ran is unaccounted
	// for — and latestVerifiedTest skips it as it skips `since`. The run's final
	// verify runs the whole scope (`run`) instead.
	ScopeFailed Scope = "failed"
)

// EnvBase and EnvScope carry the selection to the repository's own test
// command: the commit to measure the change from, and how far back that
// measurement reaches. A command that reads neither behaves as it did before
// they existed, and a build and a lint are handed neither.
//
// EnvRun and EnvPackages carry the launch's verify scope beside them: the -run
// filter and the packages it applies to, empty unless the task named a scope
// (docs/test-level-selection/verify-scope.md). A command that reads neither
// runs its whole selection, and a build and a lint are handed neither.
const (
	EnvBase     = "FUGARO_VERIFY_BASE"
	EnvScope    = "FUGARO_VERIFY_SCOPE"
	EnvRun      = "FUGARO_VERIFY_RUN"
	EnvPackages = "FUGARO_VERIFY_PACKAGES"
	// EnvTestSelection names a file of the test files to run, one path per
	// line (docs/test-selector D5013). Set only by the runner's verifies.
	EnvTestSelection = "FUGARO_TEST_SELECTION"
)

// TestSelection is the test files the runner selected for one test verify.
type TestSelection struct {
	Files []string
	// Total is how many test files the checkout has.
	Total int
	// End is the run's last verify.
	End bool
	// PassedBefore is how many files were left out of Files because they had
	// already passed on the commit PassedOn.
	PassedBefore int
	PassedOn     string
	// Whole is the list before that: a verify that finds HEAD elsewhere runs it.
	Whole []string
}

// RecordSelection is what a record says of its selection. A record that has
// one never stands for the whole change beyond the files it selected.
type RecordSelection struct {
	Selected int  `json:"selected"`
	Total    int  `json:"total"`
	End      bool `json:"end,omitempty"`
	// Covered is set by the runner: this record and those before it on its
	// commit passed every file of the last verify's selection (D5006).
	Covered bool `json:"covered,omitempty"`
	// Files is what the command was handed: a later verify of the commit leaves
	// them out once they passed (D5144). Empty in a record written before the
	// field existed, and in one past the cap on a run's stored lists.
	Files []string `json:"files,omitempty"`
	// PassedBefore is how many files of the list were left out because they had
	// already passed on the commit.
	PassedBefore int `json:"passed_before,omitempty"`
}

// Record is the result of one `fugaro verify` invocation.
type Record struct {
	N     int   `json:"n"`
	Kind  Kind  `json:"kind"`
	Rerun bool  `json:"rerun,omitempty"`
	Scope Scope `json:"scope,omitempty"`
	// BaseSHA is the commit this verify measured its change against: the base
	// branch commit for the run's last verify, the last passing head for a
	// `since` one, and whatever the record it clears the failures of was handed
	// for a rerun. A `since` verify with no passing head is handed the frozen
	// base, and a record from before that says empty, which the command read as
	// the whole change — so the field is a pointer: absent means
	// the record was written before it existed and says nothing about what it measured, which breaks the chain of
	// passing records a commit's verification is read from (D3503,
	// latestVerifiedTest, internal/runner). Nil on a build, sharded or not, and a
	// lint, which select nothing of their own.
	BaseSHA   *string `json:"base_sha,omitempty"`
	HeadSHA   string  `json:"head_sha"`
	CleanTree bool    `json:"clean_tree"`
	ExitCode  int     `json:"exit_code"`
	TimedOut  bool    `json:"timed_out,omitempty"`
	Passed    bool    `json:"passed"`
	// Excused is a test record that did not pass but failed only known tests
	// (D5408). Passed keeps its meaning.
	Excused   bool      `json:"excused,omitempty"`
	Tests     int       `json:"tests"`
	Failures  int       `json:"failures"`
	Skipped   int       `json:"skipped"`
	Failed    []string  `json:"failed,omitempty"`
	Flaky     []string  `json:"flaky,omitempty"`
	Warning   string    `json:"warning,omitempty"`
	StartedAt time.Time `json:"started_at"`
	DurationS float64   `json:"duration_s"`

	// Retried is what a retry re-ran first: the failed test IDs of the record
	// it followed. Empty on every other run.
	Retried []string `json:"retried,omitempty"`
	// Selection says in words how far the test verify measured the change it
	// ran. The counts do not carry it: a retry counts a whole earlier
	// selection's tests while running a few of them. Empty on a build, sharded
	// or not.
	Selection string `json:"selection,omitempty"`
	// ScopeFilter is the launch's verify scope, in one line: the -run
	// expression and the packages it applies to
	// (docs/test-level-selection/verify-scope.md), so a reader of the record
	// can say a run's tests were scoped and by what. Empty on a build and a
	// lint, which select nothing, and on a test verify whose task named no
	// scope — every record written before the field existed.
	ScopeFilter string `json:"scope_filter,omitempty"`
	// FailedCases is held in memory alone: what the runner selects again.
	FailedCases []TestCase `json:"-"`
	// NoDocker is set when a command of this verify failed because no Docker
	// daemon could be reached: the failed test's ID, or "" when the command
	// wrote no test result and its output says so.
	NoDocker *string `json:"-"`
	// TestSelection is nil for a verify handed no selection.
	TestSelection *RecordSelection `json:"test_selection,omitempty"`

	// Shards is the workflow's shards at this verify: each one, whether it ran
	// and why (changed, env, always, picked, failed, all), and its own result
	// (test-shards R5). A sharded build's record holds its build shards, with
	// why changed, env, always, picked or all. Empty for a workflow without
	// shards, and every record written before the field existed.
	Shards []ShardResult `json:"shards,omitempty"`
	// Picked is whether the agent narrowed this verify with `--shard`, or it
	// reran the failures of one so narrowed. Such a
	// record ran only the shards it named, so it is never the final commit's
	// verified test (latestVerifiedTest, F5) and is no base for a later since
	// verify (lastPassingHead, F15).
	Picked bool `json:"picked,omitempty"`
	// Incomplete is why a failed test did not finish, or why the one a rerun
	// follows did not. A rerun counts when the test it follows finished, so a
	// record with it is skipped wherever a picked one is. Empty on every record
	// written before the field existed.
	Incomplete string `json:"incomplete,omitempty"`
	// Unfinished is a failed test whose own reports name no failure, though
	// they hold results or a signal ended it: what failure.ClassForVerify reads.
	Unfinished bool `json:"-"`
	// OwnFailure is a test this verify's own reports fail by its own name: not a
	// package's whole result, nor a test cut off beside its "[incomplete]".
	OwnFailure bool `json:"-"`
	// Named is the tests this verify's own reports fail by name or, when they
	// name none, those of the attempt it follows on the same commit
	// (Options.Prev). For the runner's reason alone.
	Named []string `json:"-"`
	// ShardEnv is the launch's variables this verify ran under, as sorted
	// NAME=VALUE (R5): what a shard's when.env matched and what every shard's
	// command was handed. Empty when the launch set none, and on a build: a
	// build shard is handed no launch values.
	ShardEnv []string `json:"shard_env,omitempty"`
	// Runner is set by the runner, and only by the runner, on a record its own
	// verify returned in this process (R8): readiness counts those records and
	// never one the agent's own `fugaro verify` wrote to the state directory.
	// verify.Run writes it only for the runner's own run (Options.Runner), so
	// the agent's `fugaro verify` never marks a record, whatever a file it read
	// says.
	Runner bool `json:"runner,omitempty"`
	// FromRun is the earlier run a record was inherited from, set in memory by
	// the runner; empty for a record of this run.
	FromRun string `json:"-"`
}

// ScopeFilterText names a launch's verify scope in one line for the record:
// the -run expression and the packages it applies to. Empty when the task
// named no scope, which is every unscoped launch.
func ScopeFilterText(verifyRun, verifyPackages string) string {
	if verifyRun == "" && verifyPackages == "" {
		return ""
	}
	return "-run " + verifyRun + " on " + verifyPackages
}

// Summary is the one-line result printed for the agent.
func (r Record) Summary() string {
	kind := string(r.Kind)
	if r.Rerun {
		kind += " --rerun-failed"
	}
	status := "passed"
	switch {
	case r.Excused:
		status = "excused"
	case !r.Passed:
		status = "FAILED"
	}
	s := fmt.Sprintf("fugaro verify %s #%d: %s (exit %d", kind, r.N, status, r.ExitCode)
	if r.Kind == KindTest {
		s += fmt.Sprintf(", %d tests, %d failures", r.Tests, r.Failures)
	}
	if len(r.Failed) > 0 {
		s += ": " + strings.Join(r.Failed, ", ")
	}
	if len(r.Flaky) > 0 {
		s += "; flaky: " + strings.Join(r.Flaky, ", ")
	}
	if r.TimedOut {
		s += "; timed out"
	}
	if r.Warning != "" {
		s += "; warning: " + r.Warning
	}
	if r.Rerun && (r.Passed || len(r.Flaky) > 0) && r.Incomplete != "" {
		s += "; a test did not finish, so this rerun does not count for the commit"
	}
	if !r.CleanTree {
		s += "; working tree not clean, so this run cannot mark the PR ready: commit first"
	}
	return s + ")"
}

// Options configure one verify run.
type Options struct {
	StateDir string
	Kind     Kind
	Rerun    bool
	// Final is the run's last test verify: it measures the whole change
	// against the base branch (ScopeRun) rather than the change since the
	// last passing verify.
	Final bool
	Env   []string // nil means the current process environment
	// Fence, when set, is the argv prefix the command runs under: the
	// repository's own build and test commands execute repository-controlled
	// code, so the runner runs them where they cannot reach the job's
	// identity (internal/fence). nil is a caller inside a fence already (the
	// agent's own `fugaro verify`, whose process the fence already covers)
	// and a run that is not isolated.
	Fence  []string
	Stdout io.Writer
	Stderr io.Writer
	Now    func() time.Time
	// Pick is the agent's `fugaro verify test --shard` selection: exactly the
	// named shards run, and the record says it was picked. Set on an
	// intermediate verify only; a pick over --final or --rerun-failed, or over
	// a workflow without shards, or naming a shard the workflow does not have,
	// is refused.
	Pick []string
	// BeforeShards, when set, is called once by a sharded verify with the names
	// of the shards about to run, before the verify clock starts, so work that
	// must precede them (a lazy cache restore) is charged to no verify timeout.
	// It is not called when no shard runs.
	BeforeShards func(ctx context.Context, names []string)
	// Settings, when set, replaces the settings file: the runner hands its
	// final verify the settings it resolved at bootstrap from memory, so a
	// workflow.json the agent rewrote reaches neither the test command nor the
	// selection (R8). nil reads the file as before.
	Settings *Settings
	// Prev, when set, replaces the previous record the state directory holds:
	// the runner hands its final verify and its rerun the previous record from
	// memory, so a record file the agent wrote cannot decide what is re-run
	// (R8). nil reads the newest test record as before.
	Prev *Record
	// AllShards runs every build or test shard whatever the change, why "all": the check
	// gate checks the repository, not a change (build-shards R4). Only the
	// runner sets it; neither Request nor a flag carries it.
	AllShards bool
	// Tests, when set, is written to a file the test command is handed
	// (EnvTestSelection). A rerun of failures and a launch's own --verify-run
	// scope take none.
	Tests *TestSelection
	// Held is the runner's own records. With Runner set, a verify reads its
	// previous record and its last passing head from Held, even when it is
	// empty, and never from the record files the agent can write (F19).
	Held []Record
	// Runner marks the record as the runner's own verify (R8). The agent's
	// `fugaro verify` never sets it, so a record it wrote to the state
	// directory can never stand in for the runner's (F26): the report's
	// "Tests:" line and the branch's "verified" mark count only marked records.
	Runner bool
}

// Run executes the configured command, parses fresh reports and records the result.
// The stored log tail interleaves stdout and stderr as they are copied from
// their separate pipes, so a stderr line may land a few lines from where the
// command wrote it.
func Run(ctx context.Context, o Options) (Record, error) {
	s, err := settingsFor(o)
	if err != nil {
		return Record{}, err
	}
	repo, err := gitops.Open(s.RepoDir, nil)
	if err != nil {
		return Record{}, err
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	env := o.Env
	if env == nil {
		env = os.Environ()
	}
	sha, err := repo.HeadSHA(ctx)
	if err != nil {
		return Record{}, err
	}
	clean, err := repo.IsClean(ctx)
	if err != nil {
		return Record{}, err
	}
	if o.Final {
		switch {
		case o.Kind != KindTest:
			return Record{}, errors.New("--final only applies to test")
		case o.Rerun:
			return Record{}, errors.New("--final does not apply to --rerun-failed")
		}
	}
	if err := validatePick(o, s); err != nil {
		return Record{}, err
	}
	if err := validateBuild(o, s); err != nil {
		return Record{}, err
	}
	if o.Kind == KindTest && len(s.Shards) > 0 {
		return runSharded(ctx, o, s, repo, now, env, sha, clean)
	}
	if o.Kind == KindBuild && len(s.BuildShards) > 0 {
		if o.Rerun {
			return Record{}, errors.New("--rerun-failed only applies to test")
		}
		return runBuildShards(ctx, o, s, repo, now, env, sha, clean)
	}
	// What the command is told to measure (D3501), and what the record says it
	// ran. A build and a lint make no selection of their own: they are handed
	// neither variable and record no scope. A test verify makes one of four.
	// `run` is the run's last verify, the whole change against the base branch,
	// which it makes even after a failure so that "tests passed on the final
	// commit" stays a statement about the whole selection. `since` is the change
	// since the newest passing record, empty when there is none, which the
	// command reads as the whole change. `retry` is an explicit rerun of a
	// failure on the current commit, and `failed` follows a record that failed
	// on an earlier head: a fix round re-runs only the tests that failed, so the
	// record measures the failures alone and never stands for the whole change.
	// A failure on this very commit has nothing committed since it and makes no
	// `failed` verify: the verify runs the selection it would have run before a
	// failing step could hand it anything.
	scope := Scope("")
	base := ""
	selection := ""
	var command string
	var prev *Record
	var retried []string
	var cases []TestCase
	// recBase is what the record says it measured: the commit its command was
	// handed, or for a rerun the base of the record it clears the failures of.
	var recBase *string
	var selected *RecordSelection
	switch o.Kind {
	case KindBuild:
		if o.Rerun {
			return Record{}, errors.New("--rerun-failed only applies to test")
		}
		command = s.Build
		env = withoutSelection(env)
	case KindTest:
		command = s.Test
		switch {
		case o.Rerun:
			if prev, command, err = rerunCommand(o, s, sha, clean); err != nil {
				return Record{}, err
			}
			scope, base, retried, selection = ScopeRetry, prev.HeadSHA, Unknown(s.Known, prev.Failed), selectionFailed
			b := baseOf(prev)
			recBase = &b
			// A retry stands for the whole change only when the verify whose
			// failures it clears does: re-running a `failed` or `since`
			// record's failures leaves the rest of the change unaccounted
			// for, so the rerun keeps that scope and never certifies the
			// commit (latestVerifiedTest, internal/runner). It measures what
			// that record measured, so it is handed the base that record was
			// handed rather than the commit it ran on: clear the failures of a
			// `since` verify and the change since the record's own base is
			// accounted for by the pair, which is the link the chain of
			// passing records a commit's verification reads (D3503).
			if prev.Scope == ScopeFailed || prev.Scope == ScopeSince {
				scope, base = prev.Scope, baseOf(prev)
			}
		default:
			if prev, retried, err = retryAfterFailure(ctx, repo, o, s, sha); err != nil {
				return Record{}, err
			}
			switch {
			case o.Final:
				// The run's last verify runs the whole change even after an
				// earlier failure: "tests passed on the final commit" is only
				// ever answered by a record that ran the whole selection
				// (latestVerifiedTest). prev is still read below, so a test
				// that failed earlier and passes now is recorded flaky rather
				// than dropped as fixed, but nothing was re-run by name. It is
				// handed the base SHA bootstrap froze (D3981), so a command
				// that reads FUGARO_VERIFY_BASE measures from a commit no ref
				// the agent writes can move.
				scope, base, retried = ScopeRun, s.BaseSHA, nil
				selection = selectionWholeChange
				if prev == nil {
					prev = firstAttempt(o, sha)
				}
			case prev != nil && len(retried) > 0:
				// Between rounds, a fix round re-runs only the failures: the
				// change since the failing record was never run, so the record
				// must not stand for the whole change.
				scope, base = ScopeFailed, prev.HeadSHA
				command = RerunCommand(*s.RerunFailed, retried)
				selection = selectionFailed
			default:
				// Only known tests failed: nothing to re-run by name.
				prev, scope = nil, ScopeSince
				if base, err = lastPassingHead(ctx, repo, o, sha); err != nil {
					return Record{}, err
				}
				selection = sinceSelection(base)
			}
		}
		env = envWithSelection(env, commandBase(base, s.BaseSHA), scope, s.VerifyRun, s.VerifyPackages)
		switch {
		case o.Rerun || scope == ScopeFailed:
			// The failures alone, by name; a retry of a selected verify is
			// no more whole than it was.
			if o.Rerun && prev.TestSelection != nil {
				selected = &RecordSelection{Selected: prev.TestSelection.Selected, Total: prev.TestSelection.Total, End: prev.TestSelection.End, PassedBefore: prev.TestSelection.PassedBefore}
			}
		case o.Tests != nil && s.VerifyRun == "":
			files, before := o.Tests.Files, o.Tests.PassedBefore
			if before > 0 && o.Tests.PassedOn != sha {
				files, before = o.Tests.Whole, 0
			}
			path, err := writeSelection(o.StateDir, files)
			if err != nil {
				return Record{}, err
			}
			env = append(env, EnvTestSelection+"="+path)
			selected = &RecordSelection{Selected: len(files), Total: o.Tests.Total, End: o.Tests.End, Files: slices.Clone(files), PassedBefore: before}
		}
	case KindLint:
		if o.Rerun {
			return Record{}, errors.New("--rerun-failed only applies to test")
		}
		if strings.TrimSpace(s.Lint) == "" {
			// Unlike build and test, commands.lint is optional
			// (config.Validate never requires it): most repositories have
			// none configured. Running "" through sh -c would exit 0 and
			// record a bogus pass instead of refusing outright, the same
			// failure mode gate.go's runAutofix already fails closed
			// against for an empty commands.fix.
			return Record{}, errors.New("this repository does not configure commands.lint")
		}
		command = s.Lint
		env = withoutSelection(env)
	default:
		return Record{}, fmt.Errorf("unknown verify kind %q (want build, test or lint)", o.Kind)
	}

	if o.Kind == KindTest {
		// An earlier verify's report must fall outside the slack (executeShards).
		time.Sleep(mtimeSlack)
	}
	start := now()
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if s.TimeoutS > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(s.TimeoutS)*time.Second)
	}
	defer cancel()
	tail := logtail.New(logtail.DefaultLines, storedLineBytes)
	var stdout, stderr dockerMatcher
	code, runErr := procgroup.Run(runCtx, procgroup.Cmd{
		Name: "sh", Args: []string{"-c", command}, Fence: o.Fence, Dir: s.RepoDir, Env: env,
		Stdout: io.MultiWriter(&stdout, tee(o.Stdout, tail)), Stderr: io.MultiWriter(&stderr, tee(o.Stderr, tail)), Grace: commandGrace,
	})
	timedOut := errors.Is(runErr, context.DeadlineExceeded)
	if runErr != nil && !timedOut {
		return Record{}, runErr
	}

	rec := Record{
		Kind: o.Kind, Rerun: o.Rerun, Scope: scope, HeadSHA: sha, CleanTree: clean, ExitCode: code,
		TimedOut: timedOut, Retried: retried, Selection: selection,
		StartedAt: start.UTC(), DurationS: now().Sub(start).Seconds(),
		Runner: o.Runner,
	}
	if o.Kind == KindTest {
		rec.ScopeFilter = ScopeFilterText(s.VerifyRun, s.VerifyPackages)
		if recBase == nil {
			b := commandBase(base, s.BaseSHA)
			recBase = &b
		}
		rec.BaseSHA = recBase
		cases, err = ReadCases(s.RepoDir, s.Reports, start.Add(-mtimeSlack))
		if err != nil {
			return Record{}, err
		}
		if len(cases) == 0 {
			if s.ReportsDeclared {
				rec.Warning = "no JUnit reports found under " + strings.Join(s.Reports, ", ")
			} else {
				rec.Warning = "this workflow declares no test report paths, so the record carries no test counts"
			}
		}
		switch {
		case prev == nil:
			rec.Tests, rec.Skipped, rec.Failed = summarize(cases)
		case o.Final:
			// The final verify ran the whole selection, so its counts are that
			// selection's, not the earlier failing record's. Flaky/Failed still
			// compare against the earlier failure, so a test that failed before
			// and passes now is recorded flaky, never dropped as fixed.
			rec.Tests, rec.Skipped, _ = summarize(cases)
			// A selection made for another commit may leave the package out.
			here := selected == nil || prev.HeadSHA == sha
			rec.Flaky, rec.Failed = compareWhole(prev.Failed, cases, !timedOut && finished(command, code, cases), here)
		default:
			rec.Tests, rec.Skipped = prev.Tests, prev.Skipped
			rec.Flaky, rec.Failed = compareRerun(prev.Failed, cases)
		}
		rec.Failures = len(rec.Failed)
		if o.Rerun {
			rec.Incomplete = prev.Incomplete
		}
		if rec.Incomplete == "" {
			rec.Incomplete = incomplete(command, code, cases)
		}
		rec.Unfinished, rec.OwnFailure = unfinished(code, timedOut, cases), ownFailure(cases)
		rec.Named = namedOrEarlier(namedTests(cases), o, sha)
		if rec.Incomplete == "" && (rec.Unfinished || !o.Rerun && len(rec.Failed) > 0 && !finished(command, code, cases)) {
			rec.Incomplete = unnamedFailure
		}
		for _, c := range cases {
			if c.Failed {
				rec.FailedCases = append(rec.FailedCases, c)
			}
		}
		if rec.TestSelection = selected; selected != nil && selected.Selected == 0 {
			rec.Warning = "no tests selected"
		}
	}
	rec.Passed = code == 0 && !timedOut && rec.Failures == 0
	// An excuse is for a test that finished.
	rec.Excused = !rec.Passed && rec.Incomplete == "" && !stopsEarly(s.Test) && excused(s.Known, rec.Failed, code, timedOut, cases)
	rec.NoDocker = missingDocker(code, timedOut, cases, &stdout, &stderr)
	if err := writeRecord(o.StateDir, &rec); err != nil {
		return Record{}, err
	}
	if err := writeLog(o.StateDir, rec.N, tail.String()); err != nil {
		return Record{}, err
	}
	if s.TestHistory && len(cases) > 0 {
		// History is a by-product: losing it never changes the verify.
		if err := writeCases(o.StateDir, rec.N, cases); err != nil && o.Stderr != nil {
			fmt.Fprintf(o.Stderr, "warning: test history not kept: %v\n", err)
		}
	}
	return rec, nil
}

// writeSelection writes the selection file afresh from the runner's memory:
// the agent can write the state directory, so whatever is there, a link
// included, is removed and never written through.
func writeSelection(stateDir string, files []string) (string, error) {
	path := filepath.Join(stateDir, selectionPath)
	if err := os.RemoveAll(path); err != nil {
		return "", fmt.Errorf("replacing the test selection: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", fmt.Errorf("writing the test selection: %w", err)
	}
	var b strings.Builder
	for _, file := range files {
		if !strings.ContainsAny(file, "\n\r") {
			b.WriteString(file + "\n")
		}
	}
	_, werr := f.WriteString(b.String())
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", fmt.Errorf("writing the test selection: %w", err)
	}
	return path, nil
}

func casesPath(stateDir string, n int) string {
	return filepath.Join(stateDir, casesDir, fmt.Sprintf("%04d.json", n))
}

func writeCases(stateDir string, n int, cases []TestCase) error {
	data, err := json.Marshal(cases)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(stateDir, casesDir), 0o755); err != nil {
		return err
	}
	return os.WriteFile(casesPath(stateDir, n), data, 0o644)
}

// ErrCasesTooBig is Cases' refusal of a file over its limit.
var ErrCasesTooBig = errors.New("test cases file is over the size limit")

// Cases returns the test cases verify record n kept (Settings.TestHistory),
// nil when it kept none, and the bytes it read. The agent can write the file:
// it reads at most limit bytes, and nothing may trust what it says.
func Cases(stateDir string, n int, limit int64) ([]TestCase, int64, error) {
	path := casesPath(stateDir, n)
	// No symlink followed and no wait on a FIFO; judged on the open handle.
	f, err := blobx.OpenSource(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(data)) > limit {
		return nil, 0, ErrCasesTooBig
	}
	var cases []TestCase
	if err := json.Unmarshal(data, &cases); err != nil {
		return nil, int64(len(data)), fmt.Errorf("%s: %w", path, err)
	}
	return cases, int64(len(data)), nil
}

// tee returns a writer that copies to w (which may be nil) and to tail.
func tee(w io.Writer, tail *logtail.Writer) io.Writer {
	if w == nil {
		return tail
	}
	return io.MultiWriter(w, tail)
}

// storedLineBytes bounds each stored log line. It is well above the
// published width (logtail.DefaultLineBytes) because the runner redacts a
// line before clipping it to that width: clipping first could cut a secret
// in two and leak its first part.
const storedLineBytes = 4 << 10

func logPath(stateDir string, n int) string {
	return filepath.Join(stateDir, logsDir, fmt.Sprintf("%04d.log", n))
}

// writeLog stores the tail of verify record n's command output. It is the
// raw output: the runner redacts it before publishing it.
func writeLog(stateDir string, n int, tail string) error {
	if err := os.MkdirAll(filepath.Join(stateDir, logsDir), 0o755); err != nil {
		return fmt.Errorf("creating verify log directory: %w", err)
	}
	if err := os.WriteFile(logPath(stateDir, n), []byte(tail), 0o644); err != nil {
		return fmt.Errorf("writing verify log %d: %w", n, err)
	}
	return nil
}

// LogTail returns the last lines of verify record n's command output
// (at most logtail.DefaultLines lines of 4 KiB each), unredacted and not
// yet clipped to the published width: a caller redacts each line, then
// clips it with logtail.Clip. A record without a stored tail yields "".
func LogTail(stateDir string, n int) (string, error) {
	data, err := os.ReadFile(logPath(stateDir, n))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// errRerunTimedOut: the tests a timeout cut off are in no Failed list, so a
// rerun of the failures would never run them.
var errRerunTimedOut = errors.New("the previous test run timed out before it finished; run `fugaro verify test` first")

func rerunCommand(o Options, s Settings, sha string, clean bool) (*Record, string, error) {
	if s.RerunFailed == nil {
		return nil, "", errors.New("this repository does not configure commands.rerun_failed")
	}
	prev, err := previousTest(o)
	if err != nil {
		return nil, "", err
	}
	if prev == nil {
		return nil, "", errors.New("no previous `fugaro verify test` run to rerun")
	}
	if prev.TimedOut {
		return nil, "", errRerunTimedOut
	}
	failed := Unknown(s.Known, prev.Failed)
	if len(failed) == 0 {
		return nil, "", errors.New("the previous test run has no failed tests to rerun")
	}
	if prev.HeadSHA != sha || !prev.CleanTree || !clean {
		return nil, "", errors.New("--rerun-failed needs the previous test run to be on the current commit with a clean working tree; run `fugaro verify test` first")
	}
	return prev, RerunCommand(*s.RerunFailed, failed), nil
}

// baseOf is what a record measured against: the base it recorded, or, for one
// written before the field existed, the commit it ran on, which is all such a
// record left to go by.
func baseOf(r *Record) string {
	if r.BaseSHA != nil {
		return *r.BaseSHA
	}
	return r.HeadSHA
}

// retryAfterFailure is the failed record a between-rounds test verify follows:
// the newest test record, when it failed and left failures, ran on a clean tree
// and on a commit this HEAD has moved past. A record that passed, a tree that
// carried uncommitted changes when it ran -- nothing it passed then vouches for
// its commit --, a record on this very commit (a failure there has nothing
// committed since it, so the verify runs the selection it always would) and a
// repository without commands.rerun_failed (which cannot re-run a failure) are
// all no such record.
func retryAfterFailure(ctx context.Context, repo *gitops.Repo, o Options, s Settings, head string) (*Record, []string, error) {
	if s.RerunFailed == nil {
		return nil, nil, nil
	}
	prev, err := previousTest(o)
	if err != nil {
		return nil, nil, err
	}
	if prev == nil || prev.Good() || !prev.CleanTree || prev.HeadSHA == "" || prev.HeadSHA == head || len(prev.Failed) == 0 {
		return nil, nil, nil
	}
	on, err := repo.IsAncestor(ctx, prev.HeadSHA, head)
	if err != nil {
		return nil, nil, err
	}
	if !on {
		return nil, nil, nil
	}
	return prev, Unknown(s.Known, prev.Failed), nil
}

// The words a record uses to say what a test verify measured.
const (
	selectionWholeChange = "the whole change against the base branch"
	selectionFailed      = "the tests that failed"
)

// sinceSelection names what a `since` verify measured: the change since the
// commit it was handed, or the whole change when it was handed none.
func sinceSelection(base string) string {
	if base == "" {
		return "the change against the base branch"
	}
	return "the change since " + shortSHA(base)
}

// shortSHA is a commit as a selection line names one: enough to tell two
// apart, short enough to read.
func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// RerunCommand builds rf.Command followed by rf.Each for every test ID. The ID
// goes as the record holds it, in the gotestjunit shape a report writes it:
// commands.rerun_failed is handed the raw ID, and its own command knows how to
// re-run what it names — including a package-level ID ("[build failed]", "[no
// test results]"), which is that package's build again, or "[incomplete]",
// which it reports failed again.
func RerunCommand(rf config.RerunFailed, ids []string) string {
	parts := []string{rf.Command}
	for _, id := range ids {
		parts = append(parts, strings.ReplaceAll(rf.Each, "{id}", shellQuote(id)))
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func summarize(cases []TestCase) (tests, skipped int, failed []string) {
	for _, c := range cases {
		tests++
		if c.Skipped {
			skipped++
		}
		if c.Failed {
			failed = append(failed, c.ID)
		}
	}
	return tests, skipped, failed
}

// compareRerun splits the previously failed tests into those that now pass
// (flaky) and those that still fail or did not run. Only a fresh, non-skipped
// result proves a test re-ran, so a test that was skipped or is missing from
// the rerun's reports (including a rerun that left no reports at all,
// whatever its exit code) stays failed. A package-level result is the
// exception: a run that produces no case at all for a package writes one
// named "[build failed]" or "[no test results]" (gotestjunit, gotestsum), and
// that ID can never reappear in a later report -- so it stands only while its
// package's own cases say so, and a fresh case of that package clears it. A
// package whose test binary ended early is "[incomplete]" beside its cases, so
// the rerun command writes that ID again to keep it failed.
func compareRerun(prevFailed []string, cases []TestCase) (flaky, failed []string) {
	ran, failedNow := map[string]bool{}, map[string]bool{}
	for _, c := range cases {
		if !c.Skipped {
			ran[c.ID] = true
		}
		if c.Failed {
			failedNow[c.ID] = true
		}
	}
	for _, id := range prevFailed {
		switch {
		case failedNow[id]:
			failed = append(failed, id)
		case packageResult(id) && packageRan(cases, packageOf(id)):
			flaky = append(flaky, id)
		case ran[id]:
			flaky = append(flaky, id)
		default:
			failed = append(failed, id)
		}
	}
	for _, c := range cases {
		if c.Failed && !slices.Contains(prevFailed, c.ID) {
			failed = append(failed, c.ID)
		}
	}
	return flaky, failed
}

// compareWhole is compareRerun for a verify that ran the whole selection. When
// that finished and reported tests, a package's whole result it did not report
// again is cleared: a package with no test never writes a case of its own. When
// the selection may leave packages out (all is false), only the whole command's
// result is.
func compareWhole(prevFailed []string, cases []TestCase, finished, all bool) (flaky, failed []string) {
	flaky, failed = compareRerun(prevFailed, cases)
	if !finished || len(cases) == 0 {
		return flaky, failed
	}
	failed = slices.DeleteFunc(failed, func(id string) bool {
		cleared := (all || id == CommandIncomplete) && unfinishedPackage(id) && !slices.ContainsFunc(cases, func(c TestCase) bool { return c.ID == id })
		if cleared {
			flaky = append(flaky, id)
		}
		return cleared
	})
	return flaky, failed
}

// firstAttempt is the record the second attempt of the run's last verify
// follows on the same commit, so that what passes now is recorded flaky. One
// that timed out is not compared with: what it named may be the clock's doing.
func firstAttempt(o Options, head string) *Record {
	if p := o.Prev; p != nil && !p.Passed && !p.TimedOut && p.HeadSHA == head {
		return p
	}
	return nil
}

// incomplete is why a test command, which exited with code and reported cases,
// did not finish; "" when nothing says so.
func incomplete(command string, code int, cases []TestCase) string {
	switch {
	case slices.ContainsFunc(cases, func(c TestCase) bool { return c.Failed && unfinishedPackage(c.ID) }):
		return "a package did not finish"
	case stopsEarly(command) && code != 0:
		return "the command list did not finish"
	case killed(code):
		return "the command was killed"
	}
	return ""
}

// unfinished is whether one command failed, named no failure in its own
// reports, and either wrote results or was killed.
func unfinished(code int, timedOut bool, cases []TestCase) bool {
	return !timedOut && code != 0 && (len(cases) > 0 || killed(code)) && !namesFailure(cases)
}

func namesFailure(cases []TestCase) bool {
	return slices.ContainsFunc(cases, func(c TestCase) bool { return c.Failed })
}

// namedTests are the tests cases fail, without a package's whole result.
func namedTests(cases []TestCase) []string {
	_, _, failed := summarize(cases)
	return slices.DeleteFunc(failed, unfinishedPackage)
}

// namedOrEarlier is Record.Named for a verify of head whose own reports named
// these tests.
func namedOrEarlier(named []string, o Options, head string) []string {
	if p := firstAttempt(o, head); len(named) == 0 && p != nil {
		return p.Named
	}
	return named
}

// ownFailure is whether cases fail a test by its own name.
func ownFailure(cases []TestCase) bool {
	return slices.ContainsFunc(cases, func(c TestCase) bool {
		return c.Failed && !unfinishedPackage(c.ID) &&
			!slices.ContainsFunc(cases, func(p TestCase) bool { return p.ID == packageOf(c.ID)+".[incomplete]" })
	})
}

// unnamedFailure is Incomplete for a whole test that failed and named no failure
// of its own: the failures on its record are an earlier one's.
const unnamedFailure = "the command named no failed test"

// finished is whether the command ran to its end: it exited well, or its own
// reports name the failure it exited on.
func finished(command string, code int, cases []TestCase) bool {
	return incomplete(command, code, cases) == "" &&
		(code == 0 || slices.ContainsFunc(cases, func(c TestCase) bool { return c.Failed }))
}

// CommandIncomplete is the case gotestjunit writes for a test command that ended
// before it named a package.
const CommandIncomplete = "command.[incomplete]"

// unfinishedPackage is whether id is one of the cases gotestjunit and gotestsum
// write for a package that did not finish.
func unfinishedPackage(id string) bool {
	return strings.HasSuffix(id, ".[build failed]") || strings.HasSuffix(id, ".[no test results]") || strings.HasSuffix(id, ".[incomplete]")
}

// packageResult is whether id names a package's whole result rather than one
// test: a run with no case at all for a package writes a bracketed name.
func packageResult(id string) bool {
	name := id[strings.LastIndex(id, ".")+1:]
	return strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]")
}

// packageOf is the package an ID belongs to: everything before its own name.
func packageOf(id string) string {
	if i := strings.LastIndex(id, "."); i >= 0 {
		return id[:i]
	}
	return id
}

// packageRan is whether the report wrote a case of that package now, which is
// what a package that built this time looks like.
func packageRan(cases []TestCase, pkg string) bool {
	for _, c := range cases {
		if strings.HasPrefix(c.ID, pkg+".") {
			return true
		}
	}
	return false
}

func writeRecord(stateDir string, rec *Record) error {
	dir := filepath.Join(stateDir, recordsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("listing verify records: %w", err)
	}
	for n := len(entries) + 1; ; n++ {
		rec.N = n
		data, err := json.MarshalIndent(rec, "", "  ")
		if err != nil {
			return fmt.Errorf("encoding verify record %d: %w", n, err)
		}
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%04d.json", n)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue // a concurrent verify took this number
		}
		if err != nil {
			return fmt.Errorf("writing verify record %d: %w", n, err)
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return fmt.Errorf("writing verify record %d: %w", n, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("writing verify record %d: %w", n, err)
		}
		return nil
	}
}

// Records returns every verify record in stateDir, oldest first.
func Records(stateDir string) ([]Record, error) {
	dir := filepath.Join(stateDir, recordsDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading verify records: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	recs := make([]Record, 0, len(names))
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("reading verify record %s: %w", name, err)
		}
		var r Record
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		recs = append(recs, r)
	}
	return recs, nil
}

// lastPassingHead is the commit an in-between verify measures from: the head
// of the newest passing test record on a commit head still contains, so a
// record an amend or a rebase left off the branch is skipped rather than
// measured from. An excused record is no passing one: it failed tests it only
// left alone, so a verify that measured from it would skip them and record
// passed: true, dropping the excuse for a later reader (D5409). A record of
// scope failed is skipped too: it re-ran only the
// failures of the record it followed, not the change since that record's head,
// so its own tree is not certified and a later verify based on it would be
// short by the fix committed after the failure. A picked record is skipped for
// the same reason (F15): it ran only the shards the agent named, so shards it
// left out would be skipped from every later verify that measured from it. An
// incomplete one is skipped too (Record.Incomplete). No such record yields "", which the command reads the way it reads an unset
// variable.
func lastPassingHead(ctx context.Context, repo *gitops.Repo, o Options, head string) (string, error) {
	recs, err := o.records()
	if err != nil {
		return "", err
	}
	for i := len(recs) - 1; i >= 0; i-- {
		r := recs[i]
		if r.Kind != KindTest || !r.Passed || r.Scope == ScopeFailed || r.Picked || r.Incomplete != "" || r.HeadSHA == "" {
			continue
		}
		on, err := repo.IsAncestor(ctx, r.HeadSHA, head)
		if err != nil {
			return "", err
		}
		if on {
			return r.HeadSHA, nil
		}
	}
	return "", nil
}

// commandBase is the base a verify hands its command as FUGARO_VERIFY_BASE:
// the base it measured from, or — when it measured nothing, its handed base
// being empty — the commit bootstrap froze, so that the command never falls
// back to a ref the agent writes (test-shards F14, D3981) and measures what
// that ref says instead of the change. frozen is empty for a verify no run
// started, which leaves the command its own answer, as before.
func commandBase(base, frozen string) string {
	if base == "" {
		return frozen
	}
	return base
}

// envWithSelection is env with EnvBase and EnvScope set — base may be empty,
// which says the command measures from the base branch — and, when the launch
// scoped its verify, EnvRun and EnvPackages beside them. An entry the
// environment already carries is replaced rather than left beside the new one:
// a command must see the value this verify computed, never one an outer verify
// left behind. Nothing is written through to env.
func envWithSelection(env []string, base string, scope Scope, verifyRun, verifyPackages string) []string {
	out := append(withoutSelection(env), EnvBase+"="+base, EnvScope+"="+string(scope))
	if verifyRun != "" || verifyPackages != "" {
		out = append(out, EnvRun+"="+verifyRun, EnvPackages+"="+verifyPackages)
	}
	return out
}

// withoutSelection is env with EnvBase, EnvScope, EnvRun and EnvPackages
// removed: a command that makes no selection of its own is handed none of them,
// never the pair an outer verify left in this process's environment. Nothing is
// written through to env.
func withoutSelection(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		switch name {
		case EnvBase, EnvScope, EnvRun, EnvPackages, EnvTestSelection:
			continue
		}
		out = append(out, e)
	}
	return out
}

// previousTest is the newest test record a verify follows: Options.Prev when
// the runner hands it from memory (R8), the state directory's newest otherwise.
func previousTest(o Options) (*Record, error) {
	if o.Prev != nil {
		return o.Prev, nil
	}
	recs, err := o.records()
	if err != nil {
		return nil, err
	}
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Kind == KindTest {
			return &recs[i], nil
		}
	}
	return nil, nil
}

// records is the records a verify follows: the runner's own when it is the
// runner's verify, the state directory's otherwise.
func (o Options) records() ([]Record, error) {
	if o.Runner {
		return o.Held, nil
	}
	return Records(o.StateDir)
}

// validateBuild refuses a build verify of a workflow with no build: sh -c ""
// exits 0 and would record a bogus pass.
func validateBuild(o Options, s Settings) error {
	if o.Kind == KindBuild && strings.TrimSpace(s.Build) == "" {
		return errors.New("this repository does not configure commands.build")
	}
	return nil
}
