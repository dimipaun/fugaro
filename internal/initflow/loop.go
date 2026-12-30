package initflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// Options is how one run behaves; the CLI fills it from the flags.
type Options struct {
	// Yes confirms the stages --yes covers (not project creation, billing
	// or a secret: see YesCovers).
	Yes bool
	// NonInteractive means no prompt is ever shown: a missing input is one
	// error naming every missing flag, and an apply needs Yes (else the run
	// only plans).
	NonInteractive bool
	// PlanOnly checks and plans every stage and changes nothing.
	PlanOnly bool
	// Terminal is whether stdin is a terminal, where a confirmation can be
	// typed.
	Terminal bool
	// JSON is --json: it never prompts for what --yes does not cover.
	JSON bool
	// Now is the clock a stage's turn is measured against, for the duration
	// the result carries (DurationMS). A nil Now is time.Now; a test hands in
	// its own so a stage's measured time is the test's to set rather than the
	// machine's.
	Now func() time.Time
	// Agent is the environment marker of a coding agent's session (CLAUDECODE
	// and the like), "" for none. With one set nothing is applied, --yes or
	// not: every applying stage is needs-you ("run this in your own terminal
	// window"); checks and plans still run. A mitigation, not a barrier.
	Agent string
	// ManagedGate is the managed project's gate (D1016), when the caller has
	// one, asked per stage: true means the project is managed and this stage
	// is one the gate judges, so the loop applies it here and the stage's own
	// steps judge their own documents at the point of each write — a step the
	// gate refuses comes back as this stage's needs-you, in the gate's own
	// words (GatedError) and not in the session's.
	//
	// It is asked in a coding agent's session and in the owner's own terminal
	// (the ruling of 2026-11-01: a managed project converges with no prompt),
	// and never in a run nobody is at: a pipe, `--json` and `--non-interactive`
	// keep the refusal they always had, because what the gate stands in for is
	// a document a person reads.
	//
	// It is a bool and not an error because every way it can go wrong is the
	// same answer: a mark that is absent, unreadable or of another project is
	// "not managed", which is today's refusal word for word, and a caller that
	// could not tell would otherwise have to invent a third sentence for it.
	// The gate is never a widening — a nil field is every caller that is not a
	// command in the managed set, and this field can only ever hand a stage to
	// the loop's own apply path, which is the same path LocalUnderAgent takes.
	ManagedGate func(stage string) bool
	// StageGate, when set, is asked before each stage's own check, and an
	// error it returns fails that stage and stops everything after it: it is
	// the run's own "may I still do this", where a stage's check asks the
	// cloud what it finds. `fugaro update` installs one that refuses to begin
	// a stage once the project's update lease is another run's: the command in
	// hand finishes, nothing new starts and no fingerprint is written (UP1b,
	// D3478). Nil is every other caller, and a nil one changes nothing.
	//
	// It is asked after the stage's line goes up and before its check, so a
	// run that stops here reports the stage it did not begin rather than one
	// it failed in the middle of.
	StageGate func(ctx context.Context, stage string) error
	// OnPreview, when set, receives the read-only preview's stages before the
	// first apply of an applying run (the one confirmation's review screen
	// says what is left to do, and what asks separately, from it).
	OnPreview func([]StageResult)
	// OnChecking, when set, has the preview draw a "Checking: <stage>" line on
	// Report while each stage is checked, and is called before the line goes
	// up. The line leaves nothing behind.
	OnChecking func()
	// Out receives the human-readable account (the plan view and the
	// closing lines); with --json the CLI points it at stderr.
	Out io.Writer
	// Detail, when the caller has one, is where an applying run's plan view
	// goes instead of Out: the run's reporter stream, which is the log always
	// and the terminal under -v (D1352, D1354). The table is the run's own
	// account of what it is about to do, and the run's steps are the default
	// view; a plan-only run keeps the table on screen, because there it IS the
	// output and changes nothing (the loop asks PlanOnly below), and so does a
	// caller with no reporter at all, which has nowhere else to put it.
	Detail io.Writer
	// Report, when the caller has one, is the reporter the run's account is
	// printed through: one step per stage, with the marker its state earns,
	// and the closing line. The plan view is not a run and keeps its own
	// shape (a run that reported no step prints no closing line), and the
	// left-for-you block and the stopped-at line print as they always have.
	//
	// A nil reporter is the loop's own account, word for word: a caller that
	// has not moved onto the reporter prints exactly what it printed before.
	// The caller points the reporter and Out at the same writer, so the two
	// are one view.
	Report *report.Reporter
	// ReportBorrowed says the reporter is the caller's and not this run's, so
	// the loop prints its steps and the blocks it owes and leaves the closing
	// line to whoever opened the reporter. A run whose steps do not end with
	// the loop — `accounts add` accounts for eight of them and runs three
	// through the loop, with the read-back after it — would otherwise be
	// accounted "Done" in the middle of itself, and a step that failed after
	// that line exits 1 behind an account that says the run finished (G3).
	//
	// False is a run whose reporter is its own: the converge (init.go) opens
	// it, the loop is the whole of the run, and the closing line is its last
	// word.
	ReportBorrowed bool
	// DeferClosingLine leaves the closing line to the caller, which prints it
	// where its own run really ends. The converge needs it (D3474): its tail
	// steps run after the loop returns, each printing a step line of its own,
	// and a closing line that counted only the stages would both say the run
	// was over before its last steps and leave a count of what changed above
	// the lines it does not include. The loop still sets what the closing line
	// resumes at; it just does not print it.
	//
	// It is not ReportBorrowed: this reporter is the run's own, the caller is
	// the same command, and no step runs outside the loop that the line must
	// wait for — only the blocks the run owes.
	DeferClosingLine bool
	// SummaryOnly draws a stage that changed or did nothing as its Summary, or
	// its name when it has none, never a cut of Detail (D4445); the log keeps
	// the whole of Detail.
	SummaryOnly bool
	// SharedState says the caller's stages drive one machine's state — one
	// engine, one writer, one workdir — and so may not run together even
	// where the graph leaves them free of each other. A wave's stages are
	// then run one at a time, in the canonical order, except that a stage
	// which waived a need of another stage of the same wave goes ahead of the
	// one it waived: not waiting for that stage is the whole of what its
	// Early answer said, and a serial run says it as the order rather than as
	// a race. `fugaro update` sets it.
	//
	// The gate is positional for such a caller and the declared needs for a
	// caller whose stages stand apart (converge): the order a shared machine
	// needs is the canonical order itself, and a hand-off the sequential loop
	// enforced by position alone is one the sparse needs table does not name.
	// What a caller gets either way is the same account and the same lines;
	// what it gives up is the wall clock. It is a caller's statement about its
	// own stages and not a switch on the scheduler: a caller whose stages are
	// independent leaves it false.
	SharedState bool
	// Program is the command the run's own lines name: the front door the
	// caller is running ("fugaro setup", "fugaro update"). The loop is
	// behind both and cannot know which one it is, so it never names a
	// command of its own. Empty names the program alone ("fugaro"), which
	// is all a caller that does not name itself gets.
	Program string
	// Project, GCPProject and Region head the plan view.
	Project, GCPProject, Region string
	// Redact lists values (a secret the process holds) that must never
	// appear in any output, error or JSON; they are replaced before
	// anything is recorded or printed.
	Redact []string
	// OnStep, OnStage and OnLeft, when set, are the run as it happens,
	// handed to a caller that renders it while it goes rather than reading
	// its result afterwards: the console's setup wizard spawns `fugaro
	// setup --events` and draws each line as it arrives
	// (docs/console-improvements ST2, D2904).
	//
	// OnStep is a stage the run has reached and is about to work on — the
	// moment a line goes up for it — and it is the one fact the results
	// cannot give a reader, because a stage's check is seconds and the
	// apply behind it is minutes. OnStage is a stage the run settled, once
	// per stage, with the state, the detail and the wait it settled in.
	// OnLeft is a thing only the user can do, recorded where the run
	// records it, with the step's own one line to run: a surface with no
	// terminal hands it back rather than waiting for one.
	//
	// They are nil in every caller but that one, and a nil one changes
	// nothing at all: what is handed out is what the run already records
	// for --json, and no hook here is a step, a confirmation or a word the
	// run would not otherwise take.
	// OnRepos is the per-repository lines a settled stage reported (C1's
	// RepoLine), handed over where the run's own account is built: a caller
	// prints them under the stage's header, in the order it keeps for a person
	// reading it. The loop calls it once per stage — the pass the run keeps,
	// never the review screen an applying run throws away — and never reorders
	// what it is handed.
	OnStep  func(stage string)
	OnStage func(StageResult)
	OnLeft  func(Left)
	OnRepos func([]RepoLine)
}

// StageResult is one stage's line in the result.
type StageResult struct {
	Name   string `json:"name"`
	State  State  `json:"state"`
	Detail string `json:"detail,omitempty"`
	// Summary is the line the screen shows for the step, or its name when it
	// has none; Todo are lines for the To do list. Detail keeps its meaning.
	Summary string   `json:"summary,omitempty"`
	Todo    []string `json:"todo,omitempty"`
	// After names the stage a will-do stage waits for: the plan cannot be
	// complete up front (the Firebase root needs the installation's
	// outputs), and the view says so.
	After string `json:"after,omitempty"`
	// Undone is the check's own Undone (Status): a stage that skipped without
	// doing its work rather than one that found nothing to do. State is one
	// word for the two, and this is what tells them apart — a caller settling
	// a record of the steps a machine still owes reads it, and so does a
	// reader of the document. Written only when it is true, so a run with no
	// such stage reports what it always did.
	Undone bool `json:"undone,omitempty"`
	// Idle is the check's own Idle (Status); it is for the CLI's account only
	// and is not part of the document.
	Idle bool `json:"-"`
	// Warned is the stage's Outcome.Warned: drawn with the warning mark.
	Warned bool `json:"warned,omitempty"`
	// Repos are the lines the stage reported about the repositories it read,
	// in canonical order (a stage that implements RepoReporter: C1, U13), and
	// Detail above is the summary built from them rather than the stage's own
	// reason — a reason that named the run's working directory would be a
	// different line from every directory, and the stream is the same one from
	// all of them. Absent for a stage that reports none, which is a stage that
	// does no per-repository work at all.
	Repos []RepoLine `json:"repos,omitempty"`
	// Held is the repositories the stage held (HeldReporter, D3644): the ones
	// it could not finish and left for the owner, which every later stage
	// leaves alone (Held). It is not on the wire — a held repository already
	// reaches the document and the screen through its own needs-you line
	// (Repos), so the output contract is unchanged — and it is what the loop's
	// own account reads (heldLines) and what it hands on.
	Held []string `json:"-"`
	// DurationMS is how long the stage's turn took, the gate and the check
	// and the plan and the apply together: the wall clock of the one unit of
	// work the line is about. Added, never renamed, so a reader that ignores
	// it reads the document it always did. Absent for a stage that never ran
	// (a wait, a stop) and for the plan view, which runs nothing.
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// Failure is the stage a run stopped at, in one line each.
type Failure struct {
	Stage string `json:"stage"`
	Error string `json:"error"`
	Fix   string `json:"fix"`
}

// Notice is one line a run reports outside its stages: the step that said it
// (the fold, the notices, a step after the stage loop), the repository or the
// admit pattern it is about, how it was left, and one line a person reads. It
// is a stage's RepoLine with the step's own name on it, because a step after
// the loop has no stage to report under (C1, R12, R19).
//
// The loop does not make these: the CLI fills them where the step reports its
// lines (reportRepos), and what carries them out is the document's `notices`
// member and the stream's `notice` event.
type Notice struct {
	Step   string    `json:"step"`
	Repo   string    `json:"repo,omitempty"`
	State  RepoState `json:"state,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// Result is what a run reports, as the human view and as data.
type Result struct {
	Project    string        `json:"project"`
	GCPProject string        `json:"gcp_project"`
	Region     string        `json:"region"`
	PlanOnly   bool          `json:"plan_only"`
	Stages     []StageResult `json:"stages"`
	Left       []Left        `json:"left_for_you"`
	Failed     *Failure      `json:"failed,omitempty"`
	Note       string        `json:"note,omitempty"`
	// Notices are the lines the run reported outside its stages: the steps
	// after the stage loop and the admit patterns the reader could not list
	// (R12, R19). Absent for a run that reported none.
	Notices []Notice `json:"notices,omitempty"`

	// Cause is the failed stage's own error, for a caller that keeps its
	// exit code and type.
	Cause error `json:"-"`
}

// ExitCode is 2 for a failed stage, 1 when the user has to do something
// before the converge can finish (a script must not read that as done),
// else 0.
func (r *Result) ExitCode() int {
	switch {
	case r.Failed != nil:
		return 2
	case len(r.Left) > 0 || r.held():
		return 1
	}
	return 0
}

// held is whether any stage held a repository (HeldReporter, D3644): the run
// did not finish its work for it, every later stage ran and left it as it was,
// and a script must not read the update as done. A held repository carries a
// needs-you line, which is what the account prints (heldLines); a run that
// held none is the run it always was.
func (r *Result) held() bool {
	for _, s := range r.Stages {
		if len(s.Held) > 0 {
			return true
		}
	}
	return false
}

// JSON is the result as stable, indented JSON: fixed field order, and
// left_for_you an array even when empty.
func (r *Result) JSON() ([]byte, error) {
	c := *r
	if c.Left == nil {
		c.Left = []Left{}
	}
	if c.Stages == nil {
		c.Stages = []StageResult{}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Run converges the stages (in the canonical order, whatever order they
// are passed in). It returns an error only for a refusal before any stage
// changed anything: an unknown stage, missing flags under --non-interactive,
// or a confirmation that cannot be had without a terminal. Everything else,
// a failed stage included, is in the Result.
func Run(ctx context.Context, stages []Stage, o Options) (*Result, error) {
	stages, err := Validate(stages)
	if err != nil {
		return nil, err
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	l := &loop{o: o, res: &Result{Project: o.Project, GCPProject: o.GCPProject, Region: o.Region, Left: []Left{}}}

	if o.NonInteractive {
		var missing []string
		for _, s := range stages {
			if in, ok := s.(InputStage); ok {
				missing = append(missing, in.Missing()...)
			}
		}
		if len(missing) > 0 {
			return nil, &MissingInputsError{Flags: l.redactAll(missing)}
		}
		if !o.Yes && !o.PlanOnly {
			// A run nobody answers applies nothing: it is --plan-only.
			l.o.PlanOnly = true
			l.res.Note = "a run that never prompts and carries no answer of its own only plans; the owner's own run is what applies"
		}
	}
	l.res.PlanOnly = l.o.PlanOnly
	l.interactive = o.Terminal && !o.NonInteractive

	if err := l.preview(ctx, stages); err != nil {
		return nil, err
	}
	if l.o.PlanOnly {
		l.finish()
		return l.res, nil
	}
	err = l.converge(ctx, stages)
	l.finish()
	// A refusal comes with the partial result: nothing was applied before
	// it, and a caller printing JSON still has the account to print.
	return l.res, err
}

type loop struct {
	o           Options
	res         *Result
	interactive bool
	// refused is set when converge stopped on a refusal rather than on a
	// stage's own result: the error is the caller's, and the exit code that
	// goes with it is not the account's, so the reporter has no outcome to
	// close the run with and prints no closing line.
	refused bool
	// executing is the execution pass (converge): the results it records are
	// the run's account and print as the stages happen. The plan view's own
	// rows (preview) are the review screen, and print as the one block they
	// always were.
	executing bool
	// open is the line in flight of every stage the run is on, by stage name:
	// opened when the wave the stage is in starts (openStep) and ended by the
	// result it records. A wave runs every ready stage at once (D3475), so
	// there is more than one of these at a time and the screen shows them all
	// with their own elapsed time; a run with no reporter draws none.
	open map[string]*report.Step
	// waits holds the stages that wait for a stop, in the order the loop
	// reached them: the run's end prints one line per thing waited for, with
	// the count (flushWaits). A run that stopped at a stage leaves every stage
	// behind it saying the same thing, and the account is not eleven copies of
	// it (the owner's feedback of 2026-11-09). They are all buffered to the
	// end rather than flushed as the loop passes them, so a run that stopped
	// early counts every step it never reached once, in one place.
	waits []StageResult
	// ranPast is the stop the stage being recorded ran past, and it is set for
	// that stage alone: the loop holds no reporter's state, and what the line
	// has to say is one fact about one stage (ranPastStop, MachineLocal). The
	// plan view does not read it: it runs nothing, so nothing runs past a stop
	// there, and what a reader of the plan sees is what the run would do.
	ranPast *stop
	// stageFix is the way out the failed stage itself gave (StageError.Fix),
	// or "" when it gave none. It is the failure block's own line under the
	// message (endStep): what a person does next is the stage's sentence where
	// there is one, and where there is none the closing line's rerun is the
	// whole of it — the generic fix the record carries (Failure.Fix) is that
	// same sentence and not a second one to print beside it.
	stageFix string
	// settling is the stage whose result the loop is recording: the lines a
	// stage reported about the repositories it read are read off it where its
	// result is made (reposOf), and every result is made through record or
	// through the helpers that call it, which carry the stage's name alone.
	// Both passes set it as they reach a stage.
	settling Stage
	// dur is the settling stage's own turn, set in settle beside settling and
	// read by record where the result is made. It is the plan view's zero: the
	// view runs nothing, so there is no turn to time.
	dur time.Duration
}

// defaultProgram is what the run's lines name when the caller names no
// program: the binary, because the loop cannot know the verb.
const defaultProgram = "fugaro"

// now is the clock a stage's turn is measured against: the caller's own where
// it gave one (a test, so the duration is deterministic), and the wall clock
// otherwise.
func (l *loop) now() time.Time {
	if l.o.Now != nil {
		return l.o.Now()
	}
	return time.Now()
}

// program is the name the run's own lines use: the caller's Program, or the
// program alone when it did not name one. It goes through the same redaction
// as every other line the loop prints: the name reaches a header, a fix text
// and --json, and a caller's string is not trusted to be free of a value the
// process holds.
func (l *loop) program() string {
	if l.o.Program == "" {
		return defaultProgram
	}
	return l.redact(l.o.Program)
}

func (l *loop) redact(s string) string {
	for _, v := range l.o.Redact {
		if v != "" {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return s
}

func (l *loop) redactAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = l.redact(s)
	}
	return out
}

// oneLine keeps text to its first non-blank line, with no continuation
// backslash and no control character (an escape sequence in an error from a
// remote service must not reach the terminal): a stage's one-line
// instruction is one line wherever it is printed.
func oneLine(s string) string {
	s = strings.TrimLeft(s, "\r\n \t")
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "\\"))
}

// left is one step a stage leaves for the person, as the run records it: the
// stage's name, a kind and a first line that are always there, and the reason
// the step was not done — the detail the caller passes, when the step carries
// none of its own (a stage that only said "run this in your own terminal" has
// said what it owes and not why).
//
// The callers that read a stage's check pass that check's detail: the stop a
// needs-you check makes, and the pause a billing-pending one makes. The
// applying path passes none, because the detail of a stage that applied work
// is its success line — "No changes", "installed v0.26.0" — and a success
// line is not why the step beside it was left; a step on that path carries a
// reason only where the stage set one itself.
func (l *loop) left(stage string, lf Left, why string) Left {
	lf.Stage = stage
	if lf.Kind == "" {
		lf.Kind = LeftCommand
	}
	if len(lf.Why) == 0 {
		lf.Why = why
	}
	lf.one(l.redact, l.redactAll)
	l.emitLeft(lf)
	return lf
}

// stepUp tells the caller's OnStep that the run has reached a stage and is
// about to work on it: the moment a line goes up for it, and the one fact a
// reader of the results cannot place afterwards, because a stage's check and
// plan are seconds and the apply behind them is minutes.
func (l *loop) stepUp(stage string) {
	if l.o.OnStep != nil {
		l.o.OnStep(stage)
	}
}

// emitStage hands a settled stage to the caller's OnStage. It is called where
// the run's own result is built — the execution pass (record, which a failure
// enters through fail), and the preview of a plan-only run, which is that
// run's whole account — so what a caller rendering the run sees is the run,
// and never the review screen an applying run throws away.
//
// The guard is the one emitLeft carries and it is load-bearing: an applying
// run's preview records the stage a failed check stopped at (fail), and the
// execution pass behind it resets that result and records the stage again, so
// without it a caller is handed the same stage twice — a `stage ... failed`
// line from the throwaway pass, ahead of the step line of the run's own pass,
// and then that stage again where converge records it.
func (l *loop) emitStage(r StageResult) {
	if l.o.OnStage == nil || !(l.executing || l.o.PlanOnly) {
		return
	}
	l.o.OnStage(r)
}

// emitLeft hands a step only the user can do to the caller's OnLeft, and it is
// the same rule as emitStage's: the preview of an applying run records lefts
// for the review screen and drops them when the execution pass starts, so a
// caller is handed the ones the run keeps and not the ones the screen showed.
func (l *loop) emitLeft(lf Left) {
	if l.o.OnLeft == nil || !(l.executing || l.o.PlanOnly) {
		return
	}
	l.o.OnLeft(lf)
}

// emitRepos hands a settled stage's per-repository lines to the caller's
// OnRepos, under the rule emitStage and emitLeft carry: they belong to the
// run's own account, so a stage that reported them during its Check — the
// check runs in both passes — has them printed once, in the pass the run
// keeps, and the review screen an applying run throws away prints none.
//
// The lines are the caller's to read and never to reorder: they are the same
// slice the result carries, which is in canonical order whatever order a
// person's own output puts them in (spec §Output).
func (l *loop) emitRepos(r StageResult) {
	if l.o.OnRepos == nil || len(r.Repos) == 0 || !(l.executing || l.o.PlanOnly) {
		return
	}
	l.o.OnRepos(r.Repos)
}

// reposOf is a settled stage's result with the lines it reported about the
// repositories it read (RepoReporter, C1): the lines themselves, the summary
// built from them as the stage's own detail — what a reader of the document
// and of the feed gets is then the same from every directory, which the
// stage's own reason, naming the run's working directory, would not be — and
// the one line the stage has of its own where it has one (StageNote). It also
// carries the repositories the stage held (HeldReporter, Held), beside the
// lines rather than on the wire.
//
// The lines and the held slugs are redacted like every other line that reaches
// the document or the screen (F6), and a stage that reported neither — one
// that does no per-repository work — is the result as it stands.
func (l *loop) reposOf(s Stage, r StageResult) StageResult {
	if waitingState(r.State) {
		// The stage was not run in this pass — it waits for the stage before
		// it — so the lines it reported are not this run's account of it (the
		// preview behind a stop is where they were read), and the account
		// prints no row of its own for them to sit under (flushWaits).
		return r
	}
	if h, ok := s.(HeldReporter); ok {
		if held := h.Holds(); len(held) > 0 {
			r.Held = l.redactAll(held)
		}
	}
	rep, ok := s.(RepoReporter)
	if !ok {
		return r
	}
	lines := rep.RepoLines()
	if len(lines) == 0 {
		return r
	}
	r.Repos = make([]RepoLine, len(lines))
	for i, ln := range lines {
		ln.Repo, ln.Detail = l.redact(ln.Repo), l.redact(ln.Detail)
		r.Repos[i] = ln
	}
	if r.State != Failed {
		// A stage that reported lines says what the lines make of them, which
		// is the same sentence from every directory. A failure is the loop's
		// own sentence about the stage — what the schema promises on a failed
		// stage, and what the account prints under the cross — and the lines,
		// which the result still carries beside it, do not replace it (U13).
		r.Detail = repoSummary(r.Repos)
		if n, ok := s.(StageNote); ok {
			// The stage's own line about the step it did not run here, after the
			// lines' summary: the summary counts how the repositories were left
			// and never says which step was dropped for one of them, and a stage
			// that dropped a step for every repository of the project would
			// otherwise report it nowhere at all.
			if note := oneLine(l.redact(n.Note())); note != "" {
				r.Detail += "; " + note
			}
		}
	}
	return r
}

// repoSummary is what a stage that reported lines says about itself: how many
// repositories it read and how it left each of them, in the order of the four
// states — "3 repositories: 1 done, 1 needs you, 1 unread". It is the stage's
// detail in the document and in the feed, and it is built from the lines
// alone, so the same run says the same sentence wherever it is run from.
func repoSummary(lines []RepoLine) string {
	states := []RepoState{RepoDone, RepoNeedsYou, RepoUnread, RepoSkipped}
	counts := make([]int, len(states))
	for _, ln := range lines {
		i := slices.Index(states, ln.State)
		if i < 0 {
			// A state the contract does not have is the stage's own, and it is
			// counted as the last one rather than dropped: the numbers still
			// add up to the lines the stage reported.
			i = len(states) - 1
		}
		counts[i]++
	}
	parts := make([]string, 0, len(states))
	for i, st := range states {
		if counts[i] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[i], st))
		}
	}
	noun := "repositories"
	if len(lines) == 1 {
		noun = "repository"
	}
	return fmt.Sprintf("%d %s: %s", len(lines), noun, strings.Join(parts, ", "))
}

// preview checks every stage (read-only) and, in a plan-only run, plans the
// first one with something to do. A stage that waits for one with something
// to do is shown as will-do with the stage it waits for, and the wait is
// converge's own: a stop holds everything after it that does not run past it,
// while a project paused for billing holds only what needs billing
// (NeedsBilling). It prints the view first in an applying run, and the whole
// result in a plan-only one.
func (l *loop) preview(ctx context.Context, stages []Stage) error {
	var waiting string // the first stage with something to do or someone to wait for
	var paused string  // the stage that paused for billing: what needs billing waits for it
	var stops []stop   // the stops the stages after them wait for, and those they run past
	for _, s := range stages {
		name := s.Name()
		l.settling = s
		if l.cancelled(ctx, name) {
			return nil
		}
		l.heldTo(s, heldSlugs(l.res.Stages))
		l.pastStops(s, name, stops)
		checked := l.checkingLine(name)
		st, err := checkStage(ctx, s)
		if err != nil {
			checked()
			l.fail(name, err)
			return nil
		}
		r := StageResult{Name: name, State: st.State, Detail: l.redact(oneLine(st.Detail)), Undone: st.Undone}
		switch st.State {
		case Done, Skipped:
		case Blocked:
			if waiting == "" {
				waiting = name
			}
			stops = append(stops, l.stopAt(name, false))
		case NeedsYou, BillingPending:
			lf := s.Left()
			if st.Left != nil {
				lf = *st.Left
			}
			l.res.Left = append(l.res.Left, l.left(name, lf, st.Detail))
			if st.State == BillingPending {
				// Not a stop, and not what the stages after it wait for:
				// converge pauses there and lets the stages billing does not
				// gate run on (NeedsBilling), so the wait is said below, at
				// the stages that have it.
				paused = name
				break
			}
			if waiting == "" {
				waiting = name
			}
			stops = append(stops, l.heldStop(name, s))
		default:
			r.State = Todo
			if b := blocker(name, stops); b != nil {
				r.After = b.name
			} else if paused != "" && NeedsBilling(name) {
				r.After = paused
			} else {
				if waiting != "" && stoppedYours(waiting, stops) {
					// The stage the view was waiting for is a stop this one
					// does not read: it is not what this stage waits for, so
					// the stages after it are not waiting for it either. Only
					// a stop is cleared this way: a stage with something to do
					// is one the run applies first, and this stage waits for
					// it like every other stage behind it.
					waiting = ""
				}
				if waiting != "" {
					r.After = waiting
				} else {
					waiting = name
					if l.o.PlanOnly {
						p, err := planStage(ctx, s, l.env(name))
						if err != nil {
							checked()
							l.fail(name, err)
							return nil
						}
						if d := oneLine(p.Detail); d != "" {
							r.Detail = l.redact(d)
						}
						if p.NothingToDo {
							// The real plan is empty: nothing waits for this stage.
							r.State, waiting = Done, ""
							if r.Detail == "" {
								r.Detail = "No changes"
							}
						}
					}
				}
			}
		}
		checked()
		r = l.reposOf(s, r)
		l.res.Stages = append(l.res.Stages, r)
		if l.o.PlanOnly {
			// A plan-only run's preview IS the run: it applies nothing, so
			// the stages settled here are the ones it reports, and a caller
			// rendering it as it goes sees each one as its check comes back.
			// An applying run's rows are the review screen instead, and the
			// execution pass behind them owns the account (see below).
			l.emitStage(r)
		}
	}
	if !l.o.PlanOnly {
		l.view(l.res.Stages)
		if l.o.OnPreview != nil {
			l.o.OnPreview(slices.Clone(l.res.Stages))
		}
		// The execution pass owns the final account.
		l.res.Stages, l.res.Left = nil, []Left{}
	}
	return nil
}

// checkingLine draws the preview's line for a stage, where OnChecking asks for
// one, and returns what takes it down.
func (l *loop) checkingLine(name string) (done func()) {
	if l.o.OnChecking == nil || l.o.Report == nil {
		return func() {}
	}
	l.o.OnChecking()
	return l.o.Report.Step("Checking: " + DisplayName(name)).Abandon
}

// env is what a stage is told. A plan-only run never has --yes: it creates
// nothing, so a stage's plan that needs a prerequisite made (the state bucket,
// an API) takes the typed confirmation or stops needs-you.
func (l *loop) env(stage string) Env {
	return Env{Yes: l.o.Yes && !l.o.PlanOnly && YesCovers(stage), Interactive: l.interactive}
}

// googleOutage is whether Google, or the budget database it hosts, answered err
// with a 5xx. Not a 429: a quota keeps its own words, since waiting may not
// lift it.
func googleOutage(err error) bool {
	var ge *googleapi.Error
	var de *rtdb.Error
	code := 0
	if errors.As(err, &ge) {
		code = ge.Code
	} else if errors.As(err, &de) {
		code = de.Status
	}
	return code >= 500 && gcp.Unavailable(code)
}

// OutageFix is the line for a Google outage; program is the command to repeat.
func OutageFix(program string) string {
	return "Google's service is unavailable and your login is fine: run " + program + " again in a few minutes"
}

// fail records a failed stage and blocks what follows it.
func (l *loop) fail(stage string, err error) {
	f := &Failure{Stage: stage, Error: l.redact(oneLine(err.Error())), Fix: "fix what the error says and rerun " + l.program() + ": it resumes at " + stage}
	var se *StageError
	if errors.As(err, &se) && se.Fix != "" {
		f.Fix = l.redact(oneLine(se.Fix))
		l.stageFix = f.Fix
	} else if googleOutage(err) {
		f.Fix = OutageFix(l.program())
		l.stageFix = f.Fix
	} else {
		l.stageFix = ""
	}
	l.res.Failed, l.res.Cause = f, l.redactedCause(err)
	l.record(StageResult{Name: stage, State: Failed, Detail: f.Error})
}

// stop is a stage the run stopped at, and whether what stopped it is the
// user's to clear.
type stop struct {
	name string
	// yours is whether the stop is a step only the user can give (NeedsYou),
	// which is the one stop a later stage may run past (RunsPastStop). A
	// failure and a block a stage's own Check reported are the user's to fix
	// too, and are still not: nothing is known about the state they left.
	yours bool
	// held is whether the stage stopped over held repositories alone
	// (HeldReporter, heldOnly): one repository it could not finish, and not the
	// project (D3644). Such a stop blocks nothing — every later stage runs and
	// leaves the held repository alone (Held) — so it is not a stop at all.
	held bool
}

// stopAt is the stop a stage that just settled makes: yours is whether the step
// is the user's to give (NeedsYou).
func (l *loop) stopAt(name string, yours bool) stop {
	return stop{name: name, yours: yours}
}

// heldStop is the stop a stage's own check leaves when the only reason it
// stopped is the repositories it held (HeldReporter, heldOnly): one repository
// rather than the project, so it is not a stop at all and every later stage
// runs past it (D3644). It is read at the check alone — a stage that held a
// repository and then failed, blocked, or needed the user for a reason of its
// own is the stop it always was, however many held lines its result carries.
func (l *loop) heldStop(name string, s Stage) stop {
	return stop{name: name, yours: true, held: heldOnly(s)}
}

// heldOnly is whether a stage stopped over held repositories alone: it held at
// least one repository, and every repository it left short is one of them
// (HeldReporter, D3644). A held repository is left in the needs-you state, so
// this is read for the stop a stage's own check leaves alone, and blocker reads
// such a stop as no stop.
func heldOnly(s Stage) bool {
	h, ok := s.(HeldReporter)
	if !ok {
		return false
	}
	held := h.Holds()
	if len(held) == 0 {
		return false
	}
	rep, ok := s.(RepoReporter)
	if !ok {
		return false
	}
	short := 0
	for _, ln := range rep.RepoLines() {
		if ln.State == RepoDone || ln.State == RepoSkipped {
			continue
		}
		short++
		if !slices.Contains(held, ln.Repo) {
			return false
		}
	}
	return short > 0
}

// blocker is the first stop before name that name may not run past, nil when
// it runs past every one of them. It is the whole of the gating rule: the
// stages are linear, and the tolerance is the stopped stage's own
// (RunsPastStop) — beside the one exception a stage carries itself, a stage
// that is only this machine's (MachineLocal), which the cloud stopping in
// front of it does not touch. A stop over held repositories alone is not one
// of them: one held repository holds only itself, and everything after it runs
// (HeldReporter, D3644).
func blocker(name string, stops []stop) *stop {
	if MachineLocal(name) {
		return nil
	}
	for i := range stops {
		if stops[i].held {
			continue
		}
		if !stops[i].yours || !RunsPastStop(name, stops[i].name) {
			return &stops[i]
		}
	}
	return nil
}

// ranPastStop is the stop a machine-local stage is running past, nil when it
// is running past none. It is the same exception blocker makes, read the other
// way round, and it is what the stage's own line says: a stage that ran while
// the run was stopped is a stage a reader would otherwise believe had waited
// (MachineLocal). A held stop is not one of them — it stops nothing, so a
// machine-local stage that ran while one stood ran past no stop.
func ranPastStop(name string, stops []stop) *stop {
	if !MachineLocal(name) {
		return nil
	}
	for i := range stops {
		if stops[i].held {
			continue
		}
		return &stops[i]
	}
	return nil
}

// ranPastText is what a machine-local stage's line says about the stop it ran
// past, in the words the rest of the run uses for that stage's own row: the
// step the user still owes ("waits for you"), or a stage that stopped for
// another reason — a failure, a stage whose own check reported it blocked —
// which is not the reader's to clear.
func ranPastText(s *stop) string {
	if s.yours {
		return "machine-local: ran although " + s.name + " waits for you"
	}
	return "machine-local: ran although " + s.name + " stopped"
}

// stoppedYours is whether name is one of the stops of stops that is the user's
// to clear: the only kind a later stage's row runs past (RunsPastStop). A
// stage with something to do is not one of them, however close the row's
// tolerance comes to it.
func stoppedYours(name string, stops []stop) bool {
	for _, s := range stops {
		if s.name == name && s.yours {
			return true
		}
	}
	return false
}

// pastStops tells a stage the stops it is running past (PastStops), before the
// loop reads anything of it. They are the run's own, and a stage whose own
// steps are not all alike about a stop has no other way to them: the world
// records what the stopped stage left behind, never that the run stopped.
func (l *loop) pastStops(s Stage, name string, stops []stop) {
	x, ok := s.(PastStops)
	if !ok {
		return
	}
	var out []string
	for _, st := range stops {
		if st.yours && !st.held && RunsPastStop(name, st.name) {
			out = append(out, st.name)
		}
	}
	x.PastStops(out)
}

// heldSlugs is the repositories the stages recorded so far held, in the order
// they were held and each once: what the loop hands the next stage (Held).
func heldSlugs(rs []StageResult) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range rs {
		for _, slug := range r.Held {
			if seen[slug] {
				continue
			}
			seen[slug] = true
			out = append(out, slug)
		}
	}
	return out
}

// heldTo tells a stage the repositories the run held before it (Held), before
// the loop reads anything of it — beside the stops it is running past
// (pastStops). It is how a later stage leaves a held repository as it was
// without adding a field of its own to the engine (D3644).
func (l *loop) heldTo(s Stage, held []string) {
	if x, ok := s.(Held); ok {
		x.Held(held)
	}
}

// converge runs the graph: every stage the stages it is given say it needs
// have settled is ready, every ready stage runs at once, and each wave's
// outcome is settled in the canonical order. It stops the run at a stage that
// needs the user or fails — nothing that needs it runs, except the stages that
// run past that stop (RunsPastStop) — and a stage that paused for billing
// holds back what needs billing (NeedsBilling).
//
// The order is the loop's own and not the scheduler's: a wave's results are
// recorded, printed and counted in the canonical order whatever order the
// stages finished in, so one run's account reads as the next one's.
func (l *loop) converge(ctx context.Context, stages []Stage) error {
	l.res.Stages, l.res.Left, l.res.Failed, l.res.Cause = nil, []Left{}, nil, nil
	l.stageFix = ""
	l.executing = true
	registered := map[string]bool{}
	for _, s := range stages {
		registered[s.Name()] = true
	}
	needs := make([][]string, len(stages))
	for i, s := range stages {
		if l.o.SharedState {
			// The stages share one machine's state, so they run in the
			// canonical order and a stage waits for every stage this run
			// registered ahead of it — not only for the needs its row declares.
			// The declared table says why a stage waits and is the whole of the
			// gate for a caller whose stages stand apart; here it is not
			// enough, because a hand-off the sequential loop enforced by
			// position alone (the workspace record after the workspace
			// project, say) is one no row names, and a stage that ran without
			// it would settle on state the stage it follows had not written
			// yet. Every stage is in the order already (Validate), so position
			// is the whole relation, and the Early waiver is the one edge that
			// still lets a stage go first (D3475).
			for _, p := range stages[:i] {
				needs[i] = append(needs[i], p.Name())
			}
			continue
		}
		needs[i] = requires(s.Name(), registered)
	}
	settled := map[string]bool{}
	var stops []stop // the stages the run stopped at: what everything needing them waits for
	paused := ""     // the stage that paused for billing: what needs billing waits for it
	for {
		// The graph has already decided what may not run at all: a stage
		// behind a stop, and one waiting for the billing pause. They are
		// settled before the wave and in the canonical order, so a stopped run
		// counts the stages it never reached the same way every time.
		for i, s := range stages {
			name := s.Name()
			if settled[name] {
				continue
			}
			if b := l.stopBefore(name, needs[i], stops); b != nil {
				l.settle(s, stops, turn{kind: turnState, state: Blocked, detail: "waits for " + b.name})
				settled[name] = true
				continue
			}
			if paused != "" && NeedsBilling(name) {
				l.settle(s, stops, turn{kind: turnState, state: WaitingForBilling, detail: "waiting for billing"})
				settled[name] = true
				continue
			}
			if l.o.SharedState {
				// The stages share one machine's state and run one at a time in
				// the canonical order, so the sweep stops at the stage about to
				// run rather than settling everything behind it first: settling
				// them now would put their lines ahead of a stage that still
				// runs — plugin, this machine's own, runs past a stop — and the
				// account would read out of order. The stages behind it wait for
				// their own pass, once it has settled and their needs (every
				// stage ahead of them) are met.
				break
			}
		}
		var wave []Stage
		for i, s := range stages {
			if !settled[s.Name()] && l.ready(ctx, s, needs[i], settled) {
				wave = append(wave, s)
			}
		}
		if len(wave) == 0 {
			break
		}
		if l.o.SharedState {
			// One stage at a time, and the waiving stage first: see
			// Options.SharedState. Everything else about the wave — the lines
			// that go up, the stops it reads, the order its turns settle in —
			// is the concurrent run's.
			sortWave(ctx, wave, needs, stages)
		}
		turns := make([]turn, len(wave))
		var wg sync.WaitGroup
		for i, s := range wave {
			// The line in flight goes up before the stage is looked at — its
			// check and its plan are seconds, and the apply behind them is
			// minutes — and it goes up here rather than in the stage's own
			// goroutine: what a caller is told about the run (OnStep) and the
			// order the screen opens its lines in are the loop's, and neither
			// may depend on which stage the scheduler reached first.
			l.heldTo(s, heldSlugs(l.res.Stages))
			l.stepUp(s.Name())
			l.openStep(s.Name())
			if l.o.SharedState {
				turns[i] = l.turnOf(ctx, s, stops)
				continue
			}
			// The stops are the wave's own reading: a stage in flight cannot
			// stop another one in flight, because none of them needs it.
			wg.Add(1)
			go func(i int, s Stage) {
				defer wg.Done()
				turns[i] = l.turnOf(ctx, s, stops)
			}(i, s)
		}
		wg.Wait()
		var refusal error
		for i, s := range wave {
			name, t := s.Name(), turns[i]
			l.settle(s, stops, t)
			settled[name] = true
			switch {
			case t.kind == turnFailed, t.kind == turnState && t.state == Blocked:
				stops = append(stops, stop{name: name})
			case t.kind == turnNeedsYou && t.heldOK:
				stops = append(stops, l.heldStop(name, s))
			case t.kind == turnNeedsYou:
				stops = append(stops, l.stopAt(name, true))
			case t.kind == turnBillingPending:
				paused = name
			case t.kind == turnRefused && refusal == nil:
				refusal = t.err
			}
		}
		if refusal != nil {
			// Nothing more settles: the run may not apply a stage at all, and
			// its own exit code is the caller's rather than the account's.
			l.refused = true
			return refusal
		}
	}
	return nil
}

// stopBefore is the first stop of stops that name may not run past, nil when it
// runs past every one of them. It is blocker's rule read off the graph instead
// of off the order: the stops that hold name back are the ones on the stages it
// needs — a stop on a branch beside it is not its business (D3475) — save for
// the two exceptions a stage carries itself, the tolerance pastStops states
// (RunsPastStop) and a stage that is only this machine's (MachineLocal). A stop
// over held repositories alone is not one of them (HeldReporter, D3644).
func (l *loop) stopBefore(name string, needs []string, stops []stop) *stop {
	if MachineLocal(name) {
		return nil
	}
	for i := range stops {
		if !slices.Contains(needs, stops[i].name) || stops[i].held {
			continue
		}
		if !stops[i].yours || !RunsPastStop(name, stops[i].name) {
			return &stops[i]
		}
	}
	return nil
}

// ready is whether every stage name needs has settled, or the stage itself can
// answer that the need is met (Early): the image builds read the installation's
// outputs off a record a converged run left, so on a repeat update they start
// beside the root rather than after it (D3475).
func (l *loop) ready(ctx context.Context, s Stage, needs []string, settled map[string]bool) bool {
	e, early := s.(Early)
	for _, need := range needs {
		if settled[need] {
			continue
		}
		if !early || !e.RunsBefore(ctx, need) {
			return false
		}
	}
	return true
}

// sortWave puts a wave of a serial run in the order it runs: the canonical
// order it was built in, except that a stage which answered its own Early
// question about another stage of the same wave goes ahead of it. The answer
// is asked here and not in ready, because here it is the two of them that are
// both ready and what it decides is which goes first. A stable sort, so
// everything the waiver says nothing about keeps the order it came in.
func sortWave(ctx context.Context, wave []Stage, needs [][]string, stages []Stage) {
	needsOf := make(map[string][]string, len(stages))
	for i, s := range stages {
		needsOf[s.Name()] = needs[i]
	}
	ahead := make([][]bool, len(wave))
	for i, a := range wave {
		ahead[i] = make([]bool, len(wave))
		e, ok := a.(Early)
		if !ok {
			continue
		}
		for j, b := range wave {
			if i != j && slices.Contains(needsOf[a.Name()], b.Name()) && e.RunsBefore(ctx, b.Name()) {
				ahead[i][j] = true
			}
		}
	}
	at := make([]int, len(wave))
	for i := range at {
		at[i] = i
	}
	slices.SortStableFunc(at, func(x, y int) int {
		switch {
		case ahead[x][y]:
			return -1
		case ahead[y][x]:
			return 1
		}
		return 0
	})
	sorted := make([]Stage, len(wave))
	for i, k := range at {
		sorted[i] = wave[k]
	}
	copy(wave, sorted)
}

// turn is what one stage's own goroutine did, made where it ran and settled by
// the loop afterwards: a wave runs its stages at once, so what the run records
// — the result, the lefts, the failure, the step line — is built from these in
// the canonical order, and what a person reads does not depend on which stage
// the scheduler finished first.
type turn struct {
	kind turnKind
	// state, detail and undone are a stage's own result where it reached one
	// without applying anything (done, skipped, blocked).
	state  State
	detail string
	undone bool
	idle   bool
	// warned and summary are the answer's Warned and Summary.
	warned  bool
	summary string
	// out is an apply's own outcome.
	out *Outcome
	// left is the step the user still owes, with detail as the line above it.
	left *Left
	// heldOK is whether a needs-you turn may be a stop over held repositories
	// alone (heldStop, D3644): the stage's own check and its needs-you error
	// say so, and an agent's or a gate's refusal never does.
	heldOK bool
	// err is the stage's failure, or the refusal that stops the run before the
	// stage is applied at all.
	err error
	// rec is a result the stage's own path built rather than the loop: a coding
	// agent's session, whose stage plans read-only and says "No changes".
	rec *StageResult
	// duration is how long the stage's turn took — the gate, the check, the
	// plan, the apply and the verify together — and it is the wall clock the
	// line is about, carried to the result as DurationMS.
	duration time.Duration
}

type turnKind int

const (
	turnRecorded turnKind = iota
	turnState
	turnApplied
	turnNeedsYou
	turnBillingPending
	turnFailed
	turnRefused
)

// turnOf is one stage's whole turn: the gate, the check, the plan, the apply
// and the verify, and nothing of the run's own state — what it answers is a
// value the loop settles. Everything here touches the stage and the world, so
// two of them run at once.
func (l *loop) turnOf(ctx context.Context, s Stage, stops []stop) (t turn) {
	start := l.now()
	defer func() { t.duration = l.now().Sub(start) }()
	name := s.Name()
	l.pastStops(s, name, stops)
	if l.o.StageGate != nil {
		if err := l.o.StageGate(ctx, name); err != nil {
			return turn{kind: turnFailed, err: err}
		}
	}
	if err := ctx.Err(); err != nil {
		return turn{kind: turnFailed,
			err: &StageError{Err: fmt.Errorf("cancelled: %w", err), Fix: "rerun " + l.program() + ": it resumes at " + name}}
	}
	st, err := checkStage(ctx, s)
	if err != nil {
		return turn{kind: turnFailed, err: err}
	}
	detail := l.redact(oneLine(st.Detail))
	switch st.State {
	case Done, Skipped:
		return turn{kind: turnState, state: st.State, detail: detail, undone: st.Undone, idle: st.Idle,
			warned: st.Warned, summary: l.redact(oneLine(st.Summary))}
	case Blocked:
		return turn{kind: turnState, state: Blocked, detail: detail}
	case NeedsYou, BillingPending:
		lf := s.Left()
		if st.Left != nil {
			lf = *st.Left
		}
		kind := turnNeedsYou
		if st.State == BillingPending {
			kind = turnBillingPending
		}
		return turn{kind: kind, detail: detail, left: &lf, heldOK: kind == turnNeedsYou}
	}

	if l.o.Agent != "" {
		return l.agentStage(ctx, s)
	}
	// The managed project's gate, for the owner at their own terminal:
	// the same path the agent's session takes below, and the reason it is
	// asked here and not only there is the owner's ruling of 2026-11-01 —
	// a managed project is one Fugaro converges on their behalf, with no
	// prompt, whoever started the run. The stage's own steps judge their
	// own documents at the point of each write, so what this opens is the
	// run, not the write; a step the gate did not admit comes back as a
	// GatedError and stops the stage in the gate's own sentence.
	//
	// A run nobody is at is not this case: interactive is a real terminal
	// with no --non-interactive, and --json is asked for here because a
	// document a person reads is what the gate stands in for. A pipe
	// without --yes keeps its refusal (NoTerminalError below), which is
	// the one thing a managed project must never lose: an unattended run
	// that applies because a mark is present.
	if l.interactive && !l.o.JSON && l.o.ManagedGate != nil && l.o.ManagedGate(name) {
		return l.gatedStage(ctx, s)
	}
	if !YesCovers(name) && (!l.interactive || l.o.JSON) {
		// Never auto-confirmed, never prompted: left for the user.
		lf := s.Left()
		return turn{kind: turnNeedsYou, detail: "needs your own confirmation, which no flag gives", left: &lf}
	}
	if _, self := s.(SelfConfirming); !l.o.Yes && !l.interactive && !(self && YesCovers(name)) {
		return turn{kind: turnRefused, err: &NoTerminalError{Stage: name, Agent: l.o.Agent}}
	}
	out, err := applyStage(ctx, s, l.env(name))
	var ny *NeedsYouError
	var ag *AgentError
	var bp *BillingPausedError
	switch {
	case errors.As(err, &bp):
		return turn{kind: turnBillingPending, detail: bp.Detail, left: &bp.Left}
	case errors.As(err, &ag):
		lf := s.Left()
		return turn{kind: turnNeedsYou, detail: ag.Error(), left: &lf}
	case errors.As(err, &ny):
		return turn{kind: turnNeedsYou, left: &ny.Left, heldOK: true}
	}
	if err == nil {
		err = verifyStage(ctx, s)
	}
	if err != nil {
		return turn{kind: turnFailed, err: err}
	}
	return turn{kind: turnApplied, out: &out}
}

// settle records one stage's turn, in the canonical order and with the run's
// own state under it: this is the one place a wave's outcomes become the run's
// account.
func (l *loop) settle(s Stage, stops []stop, t turn) {
	name := s.Name()
	l.settling = s
	l.dur = t.duration
	// The stop the stage ran past is read here and not where it ran: a wave
	// settles in the canonical order, and a stage only this machine's
	// (MachineLocal) may have run beside the stage that stopped rather than
	// after it — what its line says is that it ran although the run stopped,
	// which is the same fact either way.
	l.ranPast = ranPastStop(s.Name(), stops)
	switch t.kind {
	case turnRecorded:
		l.record(*t.rec)
	case turnState:
		l.record(StageResult{Name: name, State: t.state, Detail: t.detail, Undone: t.undone, Idle: t.idle, Warned: t.warned, Summary: t.summary})
	case turnApplied:
		l.applied(name, *t.out)
	case turnNeedsYou:
		l.needsYou(name, t.detail, stageLeft(s, t.left))
	case turnBillingPending:
		l.billingPending(name, t.detail, stageLeft(s, t.left))
	case turnFailed:
		l.fail(name, t.err)
	case turnRefused:
	}
}

// stageLeft is the left-for-you a turn recorded, or the stage's own where the
// turn had none (a coding agent's session leaves what the stage says it owes).
func stageLeft(s Stage, lf *Left) Left {
	if lf != nil {
		return *lf
	}
	return s.Left()
}

// applied records a stage's line after its apply, and the Left beside it when
// the stage applied what it could and left a step for the user (Outcome.Left):
// the stage is done with what this session may do, and the run still has
// something only the user can do, which is what the exit code has to say.
func (l *loop) applied(stage string, out Outcome) {
	r := StageResult{Name: stage, State: Changed, Detail: l.redact(oneLine(out.Detail)), Warned: out.Warned,
		Summary: l.redact(oneLine(out.Summary))}
	for _, t := range out.Todo {
		r.Todo = append(r.Todo, l.redact(oneLine(t)))
	}
	if !out.Changed {
		r.State = Done
	}
	// The Left first: the stage's own line is a left-for-you marker when the
	// stage applied what this session may do and left the rest (G3), and the
	// line prints the moment it is recorded.
	//
	// No reason is taken from the detail here, and that is the rule rather
	// than an omission: a stage that applied work says a success line in it
	// ("No changes", "installed v0.26.0 for this machine"), which is not why
	// the step was left. A step on this path carries a reason only where the
	// stage set one itself — the images stage's catalog half does, where what
	// it left is a stale image and not a success.
	if out.Left != nil {
		l.res.Left = append(l.res.Left, l.left(stage, *out.Left, ""))
	}
	l.record(r)
}

// agentStage is a stage's turn in a coding agent's session, which applies
// nothing. A stage that can only say what it would do by planning (an engine)
// plans, read-only: an empty plan is done, anything else is the user's. done
// is true when the stage needs nothing and the loop goes on.
func (l *loop) agentStage(ctx context.Context, s Stage) turn {
	name := s.Name()
	if _, local := s.(LocalUnderAgent); local {
		return l.localStage(ctx, s)
	}
	// The managed project's gate comes before the read-only plan below: a
	// gated stage is applied here, which is the one case in which a coding
	// agent's session writes anything (D1016), and the stage's own steps are
	// what judge it. Which stages those are is the caller's predicate and not
	// the loop's: a managed `update` opens every stage of its door but the two
	// that never stage (D3425).
	if l.o.ManagedGate != nil && l.o.ManagedGate(name) {
		return l.gatedStage(ctx, s)
	}
	if _, self := s.(SelfConfirming); self {
		p, perr := planStage(ctx, s, l.env(name))
		var ag *AgentError
		var ny *NeedsYouError
		switch {
		case errors.As(perr, &ag):
		case errors.As(perr, &ny):
			return turn{kind: turnNeedsYou, left: &ny.Left, heldOK: true}
		case perr != nil:
			return turn{kind: turnFailed, err: perr}
		case p.NothingToDo:
			d := oneLine(p.Detail)
			if d == "" {
				d = "No changes"
			}
			r := StageResult{Name: name, State: Done, Detail: l.redact(d)}
			return turn{kind: turnRecorded, rec: &r}
		}
	}
	lf := s.Left()
	return turn{kind: turnNeedsYou, detail: AgentRefusal(l.o.Agent), left: &lf}
}

// localStage is a LocalUnderAgent stage's turn in a coding agent's session.
// Every write of the stage's own is on this machine (see LocalUnderAgent), so
// the loop applies it and leaves the confirmations to the stage: an AgentError
// it returns is the same needs-you it is in the ordinary path, and it is what
// keeps whatever the stage would have done outside the machine undone.
func (l *loop) localStage(ctx context.Context, s Stage) turn {
	return l.agentApplied(ctx, s)
}

// gatedStage is a stage the managed project's gate opened in a coding agent's
// session (D1016): the loop applies it, exactly as it applies a
// LocalUnderAgent stage, because the gate's admission is per step and it is
// the stage's own steps that judge their own documents before they write. The
// difference between the two is only why the stage runs — a write that is
// this machine's own, or a plan the gate admitted — so the handling of what
// comes back is one function: a step the gate refused is a GatedError, and it
// is the user's to do in the gate's own sentence, which names the document
// rather than the session.
func (l *loop) gatedStage(ctx context.Context, s Stage) turn {
	return l.agentApplied(ctx, s)
}

// agentApplied applies a stage in a coding agent's session and sorts what it
// returned by who the step is for: the session's own refusal, a step left to
// the user, and the gate's refusal are all the user's (needs-you, and the
// stage stops without failing the run), and anything else is a failure.
func (l *loop) agentApplied(ctx context.Context, s Stage) turn {
	name := s.Name()
	out, err := applyStage(ctx, s, l.env(name))
	var ag *AgentError
	var ny *NeedsYouError
	var ge *GatedError
	switch {
	case errors.As(err, &ag):
		lf := s.Left()
		return turn{kind: turnNeedsYou, detail: ag.Error(), left: &lf}
	case errors.As(err, &ge):
		// The gate's sentence is the detail, and what stands beside it is the
		// refusal's own answer about who this step is for: the stage's Left
		// only when the step IS the owner's (no plan gate may judge it, D1026), and a
		// commandless refusal otherwise — a plan the cover would not admit is
		// nobody's to type past (CV1), and the stage's own prompt asks this
		// reader to do the one thing the gate exists to make impossible.
		lf := ge.Left(s.Left())
		return turn{kind: turnNeedsYou, detail: ge.Error(), left: &lf}
	case errors.As(err, &ny):
		return turn{kind: turnNeedsYou, left: &ny.Left, heldOK: true}
	case err != nil:
		return turn{kind: turnFailed, err: err}
	}
	if err := verifyStage(ctx, s); err != nil {
		return turn{kind: turnFailed, err: err}
	}
	return turn{kind: turnApplied, out: &out}
}

// billingPending records a stage that paused for billing: its Left is the
// step left for you, and it is not a failure.
func (l *loop) billingPending(stage, detail string, lf Left) {
	l.res.Left = append(l.res.Left, l.left(stage, lf, detail))
	l.record(StageResult{Name: stage, State: BillingPending, Detail: l.redact(oneLine(detail))})
}

func (l *loop) needsYou(stage, detail string, lf Left) {
	l.res.Left = append(l.res.Left, l.left(stage, lf, detail))
	l.record(StageResult{Name: stage, State: NeedsYou, Detail: detail})
}

// record adds a stage's result to the run and, in the execution pass, prints
// its line as the stage ends rather than in one block at the end of the run:
// a stage that takes minutes — a Terraform apply, an image build — leaves a
// terminal nobody is drawing on, and a person who reads that as a hang stops
// the run in the middle of an apply. A run with no reporter records exactly
// what it recorded before, and the plan view's rows are not a run at all.
func (l *loop) record(r StageResult) {
	r.DurationMS = l.dur.Milliseconds()
	r = l.reposOf(l.settling, r)
	shown := r.Detail
	if (r.Summary != "" || l.o.SummaryOnly) && (r.State == Changed || r.State == Done) && l.leftFor(r.Name) == nil {
		// A summary is written for people; where it is missing the door that
		// asked (SummaryOnly) draws the name alone (D4445).
		shown = r.Summary
		if r.Detail != "" && l.o.Report.KeepsLog() {
			l.logRow(r)
		}
	}
	if l.ranPast != nil && !waitingState(r.State) {
		// The stage ran although the run was stopped: the result says so
		// before whatever the stage has to say about itself, because that is
		// the fact a reader of the run record cannot get anywhere else —
		// every stage behind a stop says it waited, and this one did not.
		// The screen's own line says only what the stage did — the stop it ran
		// past is the line above it — which is what shown carries.
		if r.Detail == "" {
			r.Detail = ranPastText(l.ranPast)
		} else {
			r.Detail = ranPastText(l.ranPast) + "; " + r.Detail
		}
	}
	l.res.Stages = append(l.res.Stages, r)
	l.emitStage(r)
	if l.o.Report == nil || !l.executing {
		// No step is printed here: the rows of this run are printed at the end
		// (finish, view), and the per-repository lines go under their own row
		// there rather than above it here (U13, spec §Output).
		return
	}
	if waitingState(r.State) {
		l.waits = append(l.waits, r)
		return
	}
	l.endStep(r, shown)
	// The stage's own line is drawn: its per-repository lines go under it,
	// which is the header they belong to (U13, spec §Output).
	l.emitRepos(r)
}

// waitingState is a stage that did not run and is not this run's to give: it
// waits for a stop ahead of it. Those are the stages the account prints as
// one line.
func waitingState(s State) bool {
	return s == Blocked || s == WaitingForBilling
}

// flushWaits prints the buffered waiting stages as one line per run of them
// that waits for the same thing: the stage names and what they wait for. The
// loop's own detail names it ("waits for installation"), the line a person
// reads says "… wait for Applying infrastructure changes" (D3435) and the log
// keeps the ID; billing, which the loop records as its own state, is the one
// wait that is not a stage.
func (l *loop) flushWaits() {
	if len(l.waits) == 0 {
		return
	}
	waits := l.waits
	l.waits = nil
	for len(waits) > 0 {
		target := waitTarget(waits[0])
		n := 1
		for n < len(waits) && waitTarget(waits[n]) == target {
			n++
		}
		names := make([]string, 0, n)
		for _, r := range waits[:n] {
			names = append(names, r.Name)
		}
		l.o.Report.WaitsShown(names, target, DisplayName(target))
		waits = waits[n:]
	}
}

// waitTarget is what a waiting stage says it waits for, as the log and the run
// record name it: a stage by its own name, which DisplayName is what a person
// reads it as.
func waitTarget(r StageResult) string {
	if t, ok := strings.CutPrefix(r.Detail, "waits for "); ok {
		return t
	}
	if r.State == WaitingForBilling {
		return "the billing account"
	}
	return r.Detail
}

// openStep starts the stage's line in flight, before the stage is even looked
// at: its checks and its plan are seconds and what follows them is minutes,
// and a stage somebody is watching is a stage nobody interrupts.
//
// The line carries the stage's plain-words name and not its ID (newStep): what a
// person watches is the work, and the ID is what the log and --json record.
func (l *loop) openStep(name string) {
	if l.o.Report == nil || !l.executing {
		return
	}
	if l.open == nil {
		l.open = map[string]*report.Step{}
	}
	l.open[name] = l.newStep(name)
}

// newStep opens one stage's step on the reporter: the ID is the name the log
// and the result carry, and DisplayName is what every line a person reads
// says (D3435).
func (l *loop) newStep(name string) *report.Step {
	return l.o.Report.StepShown(name, DisplayName(name))
}

// closeStep takes down every line in flight that no result ended: a refusal
// stops the run before the wave it was started for has one, and a line in
// flight must not outlive the run that drew it. It prints nothing and counts
// nothing, so a refused run's account is what it was.
func (l *loop) closeStep() {
	for name, s := range l.open {
		s.Abandon()
		delete(l.open, name)
	}
}

// stateLabel is the word each state prints in the plan view. "waiting" is
// what Blocked says and not "blocked": what the state means to its reader is
// that something ahead of it has to happen first, and "waiting" is the word
// the account's own waiting line uses, so a stage reads the same in both
// views of one run.
var stateLabel = map[State]string{
	Done: "done", Changed: "changed", Todo: "will do", Blocked: "waiting",
	NeedsYou: "left for you", Skipped: "skipped", Failed: "failed",
	BillingPending: "billing pending", WaitingForBilling: "waiting for billing",
}

// stateKind is the mark and colour each state's word is drawn in: a step's
// four ends, plus the two a plan view has of its own (a stage with something
// to do, and one that waits). The reporter owns the alphabet; the words above
// are the converge's.
var stateKind = map[State]report.Kind{
	Done: report.KindDone, Changed: report.KindDone, Todo: report.KindTodo,
	Blocked: report.KindWaiting, WaitingForBilling: report.KindWaiting,
	NeedsYou: report.KindLeft, BillingPending: report.KindLeft,
	Skipped: report.KindSkipped, Failed: report.KindFailed,
}

// statusWidth is the column the plan view's status is padded to: wide enough
// for the longest word it prints ("waiting for billing" overflows it, which
// costs one line's alignment and not a character), so the stage names below
// it line up.
const statusWidth = 14

// view prints the plan view: one line per stage, its status as the mark and
// the coloured word the reporter draws (the plan view is not a run, and a
// run that reported no step prints no closing line), the stage's own name and
// its reason — one clause while the run's account is brief, and the whole of it
// otherwise (report.Short). Every row goes to the run's log whole: under
// --plan-only no step is printed at all, so the log's copy of the row is the
// only whole one there is, and the reason a stage left for the user carries
// (an instruction, one to a line) is the last thing that may be cut and lost.
//
// The reporter is nil-safe, so a caller driving the loop with no reporter at
// all prints the plain text it printed before — and there the reason is never
// cut, because that run has no log to keep the rest of it.
func (l *loop) view(rs []StageResult) {
	if l.o.Detail != nil && !l.o.PlanOnly {
		// The row written here is the log's, whole reason and plain status,
		// which is exactly what logRow puts there: routing the table to the
		// stream takes that write's place rather than adding to it.
		if l.o.Project != "" {
			fmt.Fprintf(l.o.Detail, "%s: project %s (GCP %s, %s)\n", l.program(), l.o.Project, l.o.GCPProject, l.o.Region)
		}
		for _, r := range rs {
			fmt.Fprintln(l.o.Detail, l.row(r, r.Detail, true))
			// The row is this pass's header for the stage, as it is in the
			// plain view below (U13, spec §Output).
			l.emitRepos(r)
		}
		return
	}
	if l.o.Project != "" {
		fmt.Fprintf(l.o.Out, "%s: project %s (GCP %s, %s)\n", l.program(), l.o.Project, l.o.GCPProject, l.o.Region)
	}
	for _, r := range rs {
		l.logRow(r)
		fmt.Fprintln(l.o.Out, l.screenRow(r))
		// The row is the stage's header in a run that prints rows rather than
		// steps — a plan-only run, and one with no reporter — so its
		// per-repository lines go under it (U13, spec §Output). A run whose
		// reporter prints a step per stage has emitted them already (record),
		// and emitRepos hands them over once either way.
		l.emitRepos(r)
	}
}

// logRow keeps one plan-view row in the run's log: the row the screen shows,
// with the status in plain text — a log is read with a pager, where the colour
// that helps a person watching is noise — and the reason whole. A plan-only run
// prints no step for any stage, so this is the only place a reason the screen
// cut is readable.
func (l *loop) logRow(r StageResult) {
	if l.o.Report == nil {
		return
	}
	fmt.Fprintln(l.o.Report.Log(), l.row(r, r.Detail, true))
}

// screenRow is that row as the person reads it: the status in the report's own
// alphabet and colour, and the reason cut to its first clause when the run's
// account is brief (report.Short). A run whose account is not brief — one with
// no log to keep the rest of a reason in — prints it whole.
func (l *loop) screenRow(r StageResult) string {
	detail := r.Detail
	if l.o.Report.IsBrief() && detail != "" {
		detail = report.Short(detail)
	}
	return l.row(r, detail, false)
}

// row renders one plan-view row: the status in its column, the stage's name in
// its own, and the detail its reader gets. plain draws the status without
// colour, which is what the log's copy of a row is.
func (l *loop) row(r StageResult, detail string, plain bool) string {
	kind, word := stateKind[r.State], stateLabel[r.State]
	status := l.o.Report.Status(kind, word, statusWidth)
	if plain {
		status = l.o.Report.PlainStatus(kind, word, statusWidth)
	}
	line := "  " + status + " " + fmt.Sprintf("%-16s", r.Name)
	switch {
	case r.After != "" && detail != "":
		line += " " + detail + " (after " + r.After + ")"
	case r.After != "":
		line += " after " + r.After
	case detail != "":
		line += " " + detail
	}
	return strings.TrimRight(line, " ")
}

// endStep prints one stage's line through the reporter: the marker the
// stage's state earns, which is the line the run's account has always been,
// printed where the stage ends instead of at the end of the run. The stage's
// own line in flight, when there is one, is the line it replaces. shown is
// the stage's detail as the screen has it, which is the result's own except
// for a machine-local stage that ran past a stop (record).
func (l *loop) endStep(r StageResult, shown string) {
	s := l.open[r.Name]
	delete(l.open, r.Name)
	if s == nil {
		// A stage nothing was opened for: one that never ran. Its whole line
		// prints at once, the moment the loop settles it.
		s = l.newStep(r.Name)
	}
	switch r.State {
	case Changed:
		if r.Warned && l.leftFor(r.Name) == nil {
			s.WarnedChanged(shown)
		} else if l.leftFor(r.Name) != nil {
			// The stage applied what this session may do and left the rest
			// for the user (Outcome.Left): the result carries the entry and
			// the run exits 1, so a tick here would say the run is done when
			// it is not (G3).
			s.Left(l.stageText(r, shown))
		} else {
			s.Done(shown)
		}
	case Done:
		// The stage ran and changed nothing: its inputs were unchanged, its
		// plan came back empty, it declined and left the root as it is. It is
		// drawn with its own mark and not the tick (D3474), because a person
		// reading a repeat update is reading exactly those lines, and a tick
		// would say the run did the work over.
		if l.leftFor(r.Name) != nil {
			s.Left(l.stageText(r, shown))
		} else if r.Warned {
			// A warning is never drawn as "nothing to do", and never as a
			// bare title.
			if shown == "" {
				shown = r.Detail
			}
			s.Warned(shown)
		} else {
			s.Unchanged(shown)
		}
	case Failed:
		// The whole error, under the cross, and not the one line the result
		// carries: the step that stopped the run is the one thing its reader
		// has to read in full, and the message's own later lines are the
		// context that goes under it (G8). The way out the stage gave follows
		// them, as the last of that context: the block reads what went wrong
		// and then what to do about it, before the paths to the run's log and
		// to the command that explains it.
		err := l.res.Cause
		if err == nil {
			err = errors.New(r.Detail)
		}
		var context []string
		if l.stageFix != "" {
			context = append(context, l.stageFix)
		}
		s.Failed(err, context)
	case NeedsYou, BillingPending, WaitingForBilling:
		// The user still owes this stage — a confirmation, a billing
		// account — so it is never a tick, whatever it says (G3).
		if lf := l.leftFor(r.Name); lf != nil && lf.Kind == LeftRefused {
			// And a step the gate refused is not a step to run either, so it
			// is drawn as the refusal it is: the left-for-you marker says
			// "you owe this", which is true of every other stage here and
			// false of this one.
			s.Refused(l.stageText(r, shown))
		} else {
			s.Left(l.stageText(r, shown))
		}
	default:
		// Skipped and blocked: the stage did not run, and what it waits for
		// is not this session's to give. A skip that left its work owed is a
		// line a person reads on the update screen, which hides plain skips.
		if (r.Undone || r.Warned) && l.o.SummaryOnly {
			s.Warned(shown)
			return
		}
		s.Skipped(shown)
	}
}

// leftFor is the step the user still owes for a stage: a stage that only
// refused has one, and so does a stage that applied what it could and left
// the rest (Outcome.Left), which is why a stage's marker follows this and not
// its state alone (G3).
func (l *loop) leftFor(stage string) *Left {
	for i, lf := range l.res.Left {
		if lf.Stage == stage {
			return &l.res.Left[i]
		}
	}
	return nil
}

// stageText is the one-line tail of a stage the user owes: what the stage
// said about itself, or, when it said nothing — a stage that only refused —
// the instruction its left-for-you entry carries.
func (l *loop) stageText(r StageResult, shown string) string {
	if shown != "" {
		return shown
	}
	if lf := l.leftFor(r.Name); lf != nil {
		return lf.Text
	}
	return ""
}

// finish prints the closing account of the run.
func (l *loop) finish() {
	if l.o.PlanOnly {
		l.view(l.res.Stages)
		if l.res.Note != "" {
			fmt.Fprintln(l.o.Out, l.res.Note)
		}
	} else if l.o.Report != nil {
		// The account is already on the screen: every step printed as its
		// stage ended (record), so what is left is the closing line below,
		// the blocks a run owes the user, and the steps the run never reached,
		// which print here as one line each per thing they wait for.
		l.flushWaits()
		l.closeStep()
	} else {
		fmt.Fprintf(l.o.Out, "%s: result\n", l.program())
		l.view(l.res.Stages)
	}
	for _, lf := range l.res.Left {
		// A refusal prints its three short lines (Left.Brief) and not its
		// whole text: what a person reads there is what was refused, why in a
		// clause and what to do, and the argument the text makes — with the
		// gate's own sentence in it — is in the log the step's own line names
		// (the owner's feedback of 2026-11-09). The block's own last line says
		// where that sentence is, so a converge whose log could not be opened
		// prints the text instead of the block: the log the three lines promise
		// does not exist there, and the sentence is then the whole of what the
		// screen can be given (G5). The loop's own account — no reporter at all,
		// a caller that has not moved onto one — prints the block, which is what
		// it printed before.
		brief := len(lf.Brief) > 0 && (l.o.Report == nil || l.o.Report.KeepsLog())
		lines := []string{lf.Text}
		if brief {
			lines = lf.Brief
		}
		fmt.Fprintf(l.o.Out, "left for you (%s, %s): %s\n", lf.Stage, lf.Kind, lines[0])
		for _, extra := range lines[1:] {
			fmt.Fprintf(l.o.Out, "    %s\n", extra)
		}
		// The reason the step was not done, under the step: a person reads
		// what the run leaves them and, on the next line, why it is theirs
		// rather than the run's — the line the stage printed in flight is
		// gone from the view a reader of the log or of `--json` has. A
		// refusal's own three lines (Brief) already are that reason and are
		// not said twice.
		if lf.Why != "" && !brief {
			fmt.Fprintf(l.o.Out, "    %s\n", lf.Why)
		}
		for _, c := range lf.Commands {
			fmt.Fprintf(l.o.Out, "    %s\n", c)
		}
	}
	l.heldLines()
	if l.o.Report != nil && !l.o.PlanOnly && !l.refused && !l.o.ReportBorrowed {
		if f := l.res.Failed; f != nil {
			// The step the run stopped at and the command that picks it up
			// there are the closing line's own, below: a stopped run says them
			// once, and its fix is in the error the caller prints (res.Failed,
			// --json) rather than on a line of its own. The error block above
			// already says what went wrong and where the whole of it is.
			l.o.Report.RerunFromShown(l.program(), f.Stage, DisplayName(f.Stage))
		}
		// Last, so the closing line is the last thing the run says: the
		// reporter counts the steps it was given and names the outcome.
		// A refused run has no outcome to name — the caller's exit code is
		// not the account's — so it says nothing more (G3), and neither does a
		// borrowed reporter, whose owner prints the line where its own run
		// ends (ReportBorrowed), nor a run whose own steps outlive the loop
		// (DeferClosingLine).
		if !l.o.DeferClosingLine {
			l.o.Report.Summary()
		}
	} else if f := l.res.Failed; f != nil {
		// The account a reporter is not drawing a closing line for — the
		// loop's own, a plan-only run, a refusal, a borrowed reporter — says
		// the step and the fix itself, where it always has: there is no
		// closing line to resume from, so the fix is on no other one.
		// The error itself is the caller's to print (the CLI returns it).
		fmt.Fprintf(l.o.Out, "stopped at %s; fix: %s\n", f.Stage, f.Fix)
	}
}

// heldLines prints one line per held repository (HeldReporter, D3644): the run
// could not finish its work for it, every later stage ran and left it as it
// was, and only the owner clears it. It is the summary's own line, one per
// repository, and it prints whether or not the stage that held it left a step
// of its own: the held repository is a step the owner owes either way, and the
// exit status says so (ExitCode).
func (l *loop) heldLines() {
	seen := map[string]bool{}
	for _, r := range l.res.Stages {
		for _, slug := range r.Held {
			if seen[slug] {
				continue
			}
			seen[slug] = true
			reason := ""
			for _, ln := range r.Repos {
				if ln.Repo == slug && ln.State == RepoNeedsYou {
					reason = ln.Detail
					break
				}
			}
			if reason == "" {
				fmt.Fprintf(l.o.Out, "held for you (repository): %s\n", slug)
				continue
			}
			fmt.Fprintf(l.o.Out, "held for you (repository): %s: %s\n", slug, reason)
		}
	}
}

// redactedError is a cause whose message is redacted but whose type chain
// (an ExitError's code) is kept.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func (l *loop) redactedCause(err error) error {
	if msg := l.redact(err.Error()); msg != err.Error() {
		return &redactedError{msg: msg, err: err}
	}
	return err
}

// cancelled records a cancelled context as the failure of the stage about
// to run, so nothing after it starts.
func (l *loop) cancelled(ctx context.Context, stage string) bool {
	if err := ctx.Err(); err != nil {
		l.fail(stage, &StageError{Err: fmt.Errorf("cancelled: %w", err), Fix: "rerun " + l.program() + ": it resumes at " + stage})
		return true
	}
	return false
}

// A stage's panic is its failure, not the process's.
func recovered(err *error, stage, what string) {
	if p := recover(); p != nil {
		*err = fmt.Errorf("stage %s panicked in %s: %v", stage, what, p)
	}
}

func checkStage(ctx context.Context, s Stage) (st Status, err error) {
	defer recovered(&err, s.Name(), "Check")
	if st, err = s.Check(ctx); err != nil {
		return st, err
	}
	switch st.State {
	case Todo, Done, Skipped, Blocked, NeedsYou, BillingPending:
		return st, nil
	}
	return st, fmt.Errorf("stage %s: Check returned the state %q, which a check may not (done, will-do, blocked, needs-you, billing-pending or skipped)", s.Name(), st.State)
}

func planStage(ctx context.Context, s Stage, env Env) (p Plan, err error) {
	defer recovered(&err, s.Name(), "Plan")
	return s.Plan(ctx, env)
}

func applyStage(ctx context.Context, s Stage, env Env) (o Outcome, err error) {
	defer recovered(&err, s.Name(), "Apply")
	return s.Apply(ctx, env)
}

func verifyStage(ctx context.Context, s Stage) (err error) {
	defer recovered(&err, s.Name(), "Verify")
	return s.Verify(ctx)
}
