// Package testreg is the test registry and the budgeted selector
// (docs/test-selector/contract.md).
//
// Its documents are written and read by runs of different releases, so they
// are decoded with plain encoding/json: an unknown field is skipped, and a
// field never changes meaning.
package testreg

import (
	"context"
	"errors"
	"time"
)

// FlakyWindow is how many of a file's latest results keep their flaky mark
// (D5011): one set mark makes the file known flaky.
const FlakyWindow = 20

// RunResult is what one run leaves: runs/<repo>/<run>/tests.json, and the
// pending copy a later run folds into the Registry (D5008).
type RunResult struct {
	Run string    `json:"run"`
	At  time.Time `json:"at"`
	// PR is how a miss finds the runs merged in a commit range (D5010).
	PR int `json:"pr,omitempty"`
	// Changed is the source files the run changed, which rule 3 learns from.
	Changed []string `json:"changed,omitempty"`
	// Files has one row per path, however many verifies ran the file.
	Files []FileResult `json:"files,omitempty"`
	// Failing is the test files its last test verify failed, a flaky one too,
	// and Unplaced whether that verify failed something no test file holds.
	Failing  []string `json:"failing,omitempty"`
	Unplaced bool     `json:"unplaced,omitempty"`
	// Selection is the run's last one; nil when the run selected nothing
	// because selection is off.
	Selection *Selection `json:"selection,omitempty"`
	Loop      Split      `json:"loop"`
	End       Split      `json:"end"`
	// CostUSD is every selector call of the run.
	CostUSD float64 `json:"cost_usd,omitempty"`
	Misses  []Miss  `json:"misses,omitempty"`
}

// FileResult is one test file's outcome in a run.
type FileResult struct {
	Path string `json:"path"`
	// Seconds is one execution of the file, never a sum over verifies.
	Seconds float64 `json:"seconds,omitempty"`
	// Failed is true if any verify really failed; a failure that passed on
	// rerun is Flaky only.
	Failed bool `json:"failed,omitempty"`
	Flaky  bool `json:"flaky,omitempty"`
}

// Split is the loop's or the end verify's share of a run (A2).
type Split struct {
	// Seconds is test time; compile time is outside the budget and apart.
	Seconds        float64 `json:"seconds,omitempty"`
	CompileSeconds float64 `json:"compile_seconds,omitempty"`
	// SavedSeconds is estimated from the registry's durations.
	SavedSeconds float64 `json:"saved_seconds,omitempty"`
	// Caught is the selected test files that failed.
	Caught []string `json:"caught,omitempty"`
}

// Miss is a test that passed in the previous full run, fails in this one, and
// no run merged in between selected (D5010).
type Miss struct {
	Test string `json:"test"`
	// File is empty when the case maps to no file.
	File string `json:"file,omitempty"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Registry is a repository's history, under cache2/<repo>/_tests/ (D5002).
type Registry struct {
	// Files is keyed by the test file's path in the checkout.
	Files map[string]Entry `json:"files,omitempty"`
	// Dirs is keyed by directory; a top-level one is an area (D5014).
	Dirs map[string]Summary `json:"dirs,omitempty"`
	// Selected is the test files the runs of each PR selected, until a full
	// run has accounted for the PR.
	Selected map[int][]string `json:"selected,omitempty"`
	// LastFull is the previous full CI run, which the next one's misses are
	// judged against.
	LastFull *FullRun `json:"last_full,omitempty"`
	// Ingested is the full CI runs already counted.
	Ingested []int64 `json:"ingested,omitempty"`
	// Folded is the runs already counted, so a pending file that outlived its
	// fold is not counted twice.
	Folded []string `json:"folded,omitempty"`
}

// Summary is a model's one line about the content that hashes to Hash.
type Summary struct {
	Hash string `json:"hash"`
	Text string `json:"text"`
}

// Entry is one test file.
type Entry struct {
	Hash  string   `json:"hash,omitempty"`
	Names []string `json:"names,omitempty"`
	// Summary is stale when its hash is not the entry's.
	Summary *Summary `json:"summary,omitempty"`
	// Durations is recent run times in seconds, oldest first; the file costs
	// their median.
	Durations []float64 `json:"durations,omitempty"`
	Runs      int       `json:"runs,omitempty"`
	Failures  int       `json:"failures,omitempty"`
	Flaky     int       `json:"flaky,omitempty"`
	// FlakyMarks is the last FlakyWindow results, oldest first, true where
	// flaky.
	FlakyMarks  []bool   `json:"flaky_marks,omitempty"`
	LastFailure *Failure `json:"last_failure,omitempty"`
}

// Failure is a file's last real failure and the source files changed with it.
type Failure struct {
	At      time.Time `json:"at"`
	Changed []string  `json:"changed,omitempty"`
}

// FullRun is one full CI run's per-test results.
type FullRun struct {
	ID  int64  `json:"id"`
	SHA string `json:"sha"`
	// Passed is keyed by the JUnit case ID (verify.TestCase.ID); a skipped
	// case is absent.
	Passed map[string]bool `json:"passed,omitempty"`
}

// Selection is what to run: two lists from one ranking (D5005).
type Selection struct {
	Loop []Pick `json:"loop,omitempty"`
	// End is Loop plus further fill to the larger budget.
	End []Pick `json:"end,omitempty"`
	// Total is how many test files the checkout has.
	Total int `json:"total"`
	// CostUSD is the selector calls of this selection alone.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// Shown is the files the model ranked, in the order it opened their
	// directories: what a summary would help it with next.
	Shown []string `json:"-"`
}

// Pick is one selected test file.
type Pick struct {
	Path string `json:"path"`
	// Rule is which of the spec's rules 1-4 picked it.
	Rule   int    `json:"rule"`
	Reason string `json:"reason,omitempty"`
	// Seconds is the estimated test time.
	Seconds float64 `json:"seconds,omitempty"`
}

// Request is what a Selector ranks.
type Request struct {
	// Dir is the checkout: a path not in it is never picked.
	Dir string
	// Changed is every changed file, tests included, relative to Dir.
	Changed []string
	// Failed is the test files the previous run of the same pull request
	// failed; rule 3 takes them first.
	Failed      []string
	Brief       string
	Registry    Registry
	LoopBudget  time.Duration
	FinalBudget time.Duration
}

// Selector ranks test files. A model failure is not an error: it yields rules
// 1-3, never the whole suite.
type Selector interface {
	Select(ctx context.Context, req Request) (Selection, error)
}

// ErrUnusableAnswer marks a model call that answered with nothing to read.
// Only that call is lost: the next one may answer well.
var ErrUnusableAnswer = errors.New("the model's answer is unusable")

// Model is one tool-less model call. A budget refusal is an error, and ends the
// calls that would follow it.
type Model func(ctx context.Context, system, prompt string) (Answer, error)

// Answer is a Model's reply.
type Answer struct {
	Text    string
	CostUSD float64
}

// Store keeps one repository's history.
type Store interface {
	// Load returns the registry, empty when there is none.
	Load(ctx context.Context) (Registry, error)
	// Record writes the run's tests.json and its pending copy.
	Record(ctx context.Context, res RunResult) error
	// Fold merges the pending files into the registry, applies edit (nil for
	// none), writes it, then deletes the files that write included. A
	// concurrent write makes it start over, so edit may be called again on a
	// fresh registry.
	Fold(ctx context.Context, edit func(*Registry)) (Registry, error)
}

// CIRuns reads the repository's full CI.
type CIRuns interface {
	// Runs lists a workflow's runs on a branch. The caller decides which
	// count (D5009).
	// Completed runs only, failed included and cancelled excluded.
	Runs(ctx context.Context, workflow, branch string) ([]CIRun, error)
	// Artifacts returns the run's artifacts whose name starts with prefix.
	Artifacts(ctx context.Context, run int64, prefix string) ([]Artifact, error)
	// MergedPRs lists the PR numbers merged after from, up to and including
	// to, answered from the run's clone.
	MergedPRs(ctx context.Context, from, to string) ([]int, error)
	// ChangedFiles lists the files changed from from to to, which a full
	// run's failures put in Failure.Changed. Answered from the run's clone.
	ChangedFiles(ctx context.Context, from, to string) ([]string, error)
}

// CIRun is one CI run.
type CIRun struct {
	ID  int64
	SHA string
	// HeadRepo is owner/name; a fork's differs from the repository's.
	HeadRepo string
	Event    string
	At       time.Time
}

// Artifact is one downloaded artifact. Its files carry no names: nothing
// writes a path an archive chose.
type Artifact struct {
	Name  string
	Files [][]byte
}
