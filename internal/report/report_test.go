package report

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// noEnv is an environment with nothing set, so a rule that reads a variable
// reads it unset.
func noEnv(string) string { return "" }

// envOf is an environment of exactly the variables given.
func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// notATerminal is the writer decision of every hermetic test: the reporter's
// lines are bytes in a buffer, and nothing may be drawn for a screen.
func notATerminal(io.Writer) bool { return false }

// aTerminal is the decision a real run makes on a person's terminal.
func aTerminal(io.Writer) bool { return true }

// fakeSink is CL3's log without its file: the reporter only ever writes to it
// and reads its path. Its path is a name report.OpenLog writes, because the
// run ID a failure prints is that file's stem (T-DG9), so the line under a
// failure and the path beside it name the same run.
type fakeSink struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	path string
}

func (s *fakeSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *fakeSink) Path() string { return s.path }

func (s *fakeSink) Close() error { return nil }

func (s *fakeSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// lines is the output's non-empty lines: the reporter's view is one line per
// step plus the summary, so an empty line is a bug and not a line.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestNoSpinnerAndNoAnsiOffTerminal(t *testing.T) {
	// G4: no ANSI, no spinner and no carriage return when stdout is not a
	// terminal, NO_COLOR is set, TERM=dumb, or --no-color.
	cases := []struct {
		name       string
		env        map[string]string
		isTerminal func(io.Writer) bool
		noColor    bool
		ascii      bool
	}{
		{"stdout is not a terminal", nil, notATerminal, false, false},
		{"NO_COLOR", map[string]string{"NO_COLOR": "1"}, aTerminal, false, false},
		{"TERM=dumb", map[string]string{"TERM": "dumb"}, aTerminal, false, false},
		{"--no-color", nil, aTerminal, true, false},
		{"--ascii", nil, aTerminal, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			r := New(Options{
				Out: &out, Getenv: envOf(c.env), IsTerminal: c.isTerminal,
				NoColor: c.noColor, ASCII: c.ascii,
			})
			r.Step("Publishing the policy").Done("changed")
			r.Summary()
			got := out.String()
			if strings.Contains(got, "\x1b") {
				t.Errorf("ANSI reached a writer no rule allows colour on:\n%q", got)
			}
			if strings.Contains(got, "\r") {
				t.Errorf("a carriage return reached a writer no rule allows a spinner on:\n%q", got)
			}
			if n := len(lines(got)); n != 2 {
				t.Errorf("the view is %d lines, want one per step and one summary:\n%q", n, got)
			}
		})
	}
}

func TestJSONModePrintsNothingOnStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	r := New(Options{Out: &stdout, Err: &stderr, Getenv: noEnv, IsTerminal: aTerminal, JSON: true})
	r.Step("Publishing the policy").Done("changed")
	r.Summary()
	if stdout.Len() != 0 {
		t.Errorf("--json wrote %q to stdout: stdout is one document (G2)", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Publishing the policy") {
		t.Errorf("the human line went nowhere; stderr holds %q", stderr.String())
	}
}

func TestLeftForYouIsNotATick(t *testing.T) {
	var out bytes.Buffer
	sink := &fakeSink{path: "/state/fugaro/logs/update-20261107000000-1.log"}
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Sink: sink})
	r.Step("Enable the billing account").Left("run this in your own terminal window")
	o := r.Summary()
	got := out.String()
	if strings.Contains(got, glyphDone.sym) {
		t.Errorf("a step left for the user printed the tick:\n%q", got)
	}
	if !strings.Contains(got, glyphLeft.sym+" Enable the billing account: run this in your own terminal window") {
		t.Errorf("the left-for-you line is missing its own marker and text:\n%q", got)
	}
	if !strings.Contains(got, "  Log:  "+sink.path) {
		t.Errorf("the left-for-you line does not say where the log is:\n%q", got)
	}
	if o.State != Left {
		t.Errorf("Summary reported %v, want Left: a step left for the user is exit 1, never a done (G3)", o.State)
	}
}

// TestRefusedIsACrossAndNotALeftForYou: a whole point of the account is that a
// person tells the two apart at a glance. A step left for the user is
// something they do and carries the left-for-you marker; a step the gate
// refused is nobody's to type past and carries the cross, in the colour a
// failure is drawn in — while the run's own outcome stays Left, because
// nothing was written and the run exits 1 (G3).
func TestRefusedIsACrossAndNotALeftForYou(t *testing.T) {
	t.Run("a terminal", func(t *testing.T) {
		var out bytes.Buffer
		sink := &fakeSink{path: "/state/fugaro/logs/update-20261109040741-1.log"}
		r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Sink: sink})
		r.Step("Installation").Refused("the managed gate refused this step")
		o := r.Summary()
		got := out.String()
		plain := stripANSI(got)
		if !strings.Contains(plain, glyphFailed.sym+" Installation: the managed gate refused this step") {
			t.Errorf("the refused step is not drawn with the cross:\n%q", got)
		}
		if strings.Contains(plain, glyphLeft.sym+" Installation") || strings.Contains(plain, glyphDone.sym) {
			t.Errorf("the refused step reads as a step the user owes or as a tick:\n%q", got)
		}
		if !strings.Contains(got, "\x1b[") {
			t.Errorf("a terminal gets no colour for the refusal: %q", got)
		}
		if !strings.Contains(got, "  Log:  "+sink.path) {
			t.Errorf("the refusal does not say where the log is:\n%q", got)
		}
		if !strings.Contains(sink.String(), glyphFailed.text(false)+" Installation: the managed gate refused this step") {
			t.Errorf("the log does not hold the step's line:\n%q", sink.String())
		}
		if o.State != Left {
			t.Errorf("Summary reported %v, want Left: a refusal is exit 1 and never a done (G3)", o.State)
		}
	})

	t.Run("NO_COLOR", func(t *testing.T) {
		var out bytes.Buffer
		r := New(Options{Out: &out, Getenv: envOf(map[string]string{"NO_COLOR": "1"}), IsTerminal: aTerminal})
		r.Step("Installation").Refused("the managed gate refused this step")
		if strings.Contains(out.String(), "\x1b[") {
			t.Errorf("NO_COLOR drew ANSI for a refusal: %q", out.String())
		}
		if !strings.Contains(out.String(), glyphFailed.sym+" Installation: the managed gate refused this step") {
			t.Errorf("NO_COLOR drew the refusal without its cross:\n%q", out.String())
		}
	})
}

func TestSummaryUsesTheInjectedClock(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Now: func() time.Time { return now }})
	r.Step("Updating recipes").Done("")
	now = now.Add(4200 * time.Millisecond)
	r.Step("Publishing the policy").Done("")
	o := r.Summary()
	if want := 4200 * time.Millisecond; o.Elapsed != want {
		t.Errorf("Summary elapsed is %v, want %v: the time comes from the injected clock, not the wall", o.Elapsed, want)
	}
	if o.Steps != 2 {
		t.Errorf("Summary counts %d steps, want 2", o.Steps)
	}
	if o.State != Done {
		t.Errorf("Summary state is %v, want Done", o.State)
	}
	if want := "Done in 4.2s, 2 steps (2 changed, 0 unchanged)\n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("the closing line is missing: want it to end with %q, got:\n%q", want, out.String())
	}
}

// TestAFailedStepPrintsTheWholeMessageAndWhereToReadMore: the step that
// stopped the run is the one thing its reader has to read in full, so the block
// prints the error's whole message — the first line under an `Error:` label and
// its own later lines under that, with no ellipsis anywhere — and then the two
// lines that say where the rest of it is: the run's log and the command that
// explains the run. The log gets the same block, without the colour.
func TestAFailedStepPrintsTheWholeMessageAndWhereToReadMore(t *testing.T) {
	const id = "update-20261107000000-1"
	long := strings.Repeat("a message long enough that a step's own reason would be cut with an ellipsis, ", 2)
	var out bytes.Buffer
	sink := &fakeSink{path: "/state/fugaro/logs/" + id + ".log"}
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Sink: sink})
	r.Step("Publish the policy").Failed(errors.New(long+"\nPass a new --gcp-project."), nil)
	o := r.Summary()
	want := glyphFailed.sym + " Publish the policy\n" +
		"Error: " + long + "\n" +
		"  Pass a new --gcp-project.\n" +
		"  Log:  " + sink.path + "\n" +
		"  Help: fugaro troubleshoot " + id + "\n" +
		"Failed in 0.0s, 1 step\n"
	if got := out.String(); got != want {
		t.Errorf("the failure block is\n%q\nwant\n%q", got, want)
	}
	if strings.Contains(out.String(), "…") {
		t.Errorf("the failure cut its message; a failure is the one thing read in full:\n%q", out.String())
	}
	if got := sink.String(); got != want {
		t.Errorf("the log holds\n%q\nwant the same block without colour:\n%q", got, want)
	}
	if o.State != Failed {
		t.Errorf("Summary state is %v, want Failed", o.State)
	}
}

// TestTheFailureLineNamesTheTroubleshootCommand: a failure under a log prints
// one line naming the command that explains it, and the run ID it names is the
// stem of that log — the file's own name, so what a failure prints is what
// `fugaro troubleshoot` takes with nobody spelling it (T-DG9, D1609). The line
// reaches the log as well, beside the path it follows: the log is the run's
// full output (D1352).
//
// A run with no log prints none (T6, G7), and neither does a step left for the
// user nor one the managed gate refused: the sentence says something went
// wrong, and those two are a step the person owes — they say so in their own
// words, and a run that exits 1 over them is not a run to explain (G3).
func TestTheFailureLineNamesTheTroubleshootCommand(t *testing.T) {
	const id = "update-20261107000000-48213"
	want := "Help: fugaro troubleshoot " + id

	t.Run("a failed step under a log", func(t *testing.T) {
		var out bytes.Buffer
		sink := &fakeSink{path: "/state/fugaro/logs/" + id + ".log"}
		r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Sink: sink})
		r.Step("Installation").Failed(errors.New("exit status 1\nquota exceeded"), nil)
		r.Summary()
		got := out.String()
		if n := strings.Count(got, want); n != 1 {
			t.Errorf("the failure block prints %q %d time(s), want once:\n%q", want, n, got)
		}
		if !strings.Contains(sink.String(), want) {
			t.Errorf("the log holds no %q, so the log a person opens does not say what explains it:\n%q", want, sink.String())
		}
	})

	t.Run("no log at all", func(t *testing.T) {
		var out bytes.Buffer
		r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
		r.Step("Backfill").Failed(errors.New("exit status 1\npermission denied"), nil)
		r.Summary()
		if got := out.String(); strings.Contains(got, "Help: fugaro troubleshoot") {
			t.Errorf("a run that kept no log named a command that would read one:\n%q", got)
		}
	})

	t.Run("a step the person owes", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			do   func(*Step)
		}{
			{"left for you", func(s *Step) { s.Left("run this in your own terminal window") }},
			{"refused", func(s *Step) { s.Refused("the managed gate refused this step") }},
		} {
			var out bytes.Buffer
			sink := &fakeSink{path: "/state/fugaro/logs/" + id + ".log"}
			r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Sink: sink})
			tc.do(r.Step("Enable the billing account"))
			r.Summary()
			if got := out.String(); strings.Contains(got, "Help: fugaro troubleshoot") {
				t.Errorf("a step %s is not a failure, and the block says so:\n%q", tc.name, got)
			}
		}
	})
}

// TestTheLogHoldsTheRunsOwnLines: the log is the run's full output (D1352), so
// a command whose own output is its steps keeps them — a run that reported a
// step and a closing line cannot leave an empty file at the path a failure
// prints. The log gets the plain line: the colour that helps a person watching
// is noise in a file.
func TestTheLogHoldsTheRunsOwnLines(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	sink := &fakeSink{path: "/state/fugaro/logs/deploy-20261107090000-1.log"}
	// A terminal, so the person's copy is styled and the log's is not.
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Sink: sink, Now: func() time.Time { return now }})
	r.Step("Publish the policy").Done("published")
	r.Step("Backfill").Failed(errors.New("exit status 1\npermission denied"), nil)
	r.Summary()
	log := sink.String()
	for _, want := range []string{
		glyphDone.sym + " Publish the policy published",
		glyphFailed.sym + " Backfill",
		"Error: exit status 1",
		"  permission denied",
		"  Log:  " + sink.path,
		"Failed in 0.0s, 2 steps",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not hold %q:\n%q", want, log)
		}
	}
	if strings.Contains(log, "\x1b") {
		t.Errorf("the log carries the terminal's colour codes:\n%q", log)
	}
}

// TestLogIsTheSinkAlone: Reporter.Log is for a command that prints its own
// lines to its own writer and wants them kept beside it — the log, and not the
// terminal a second time, and nothing at all for a run with no log.
func TestLogIsTheSinkAlone(t *testing.T) {
	var out bytes.Buffer
	sink := &fakeSink{}
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Sink: sink})
	if n, err := r.Log().Write([]byte("the marker is removed\n")); err != nil || n != len("the marker is removed\n") {
		t.Fatalf("a log write = %d, %v", n, err)
	}
	if !strings.Contains(sink.String(), "the marker is removed") {
		t.Errorf("the line did not reach the log: %q", sink.String())
	}
	if out.Len() != 0 {
		t.Errorf("the log writer wrote to the terminal as well: %q", out.String())
	}
	bare := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	if _, err := bare.Log().Write([]byte("nowhere\n")); err != nil {
		t.Fatalf("a run with no log failed a write: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("a run with no log wrote to the terminal: %q", out.String())
	}
}

func TestStreamIsVerboseOnlyAndAlwaysSunk(t *testing.T) {
	t.Run("the log only", func(t *testing.T) {
		var out bytes.Buffer
		sink := &fakeSink{}
		r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Sink: sink})
		if _, err := r.Stream().Write([]byte("terraform: creating...\n")); err != nil {
			t.Fatalf("a stream write failed: %v", err)
		}
		if out.Len() != 0 {
			t.Errorf("the default view streamed %q to the terminal: it is one line per step", out.String())
		}
		if !strings.Contains(sink.String(), "terraform: creating...") {
			t.Errorf("the log does not hold the run's own output: %q", sink.String())
		}
	})

	t.Run("the terminal too under --verbose", func(t *testing.T) {
		var out bytes.Buffer
		sink := &fakeSink{}
		r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, Verbose: true, Sink: sink})
		if _, err := r.Stream().Write([]byte("terraform: creating...\n")); err != nil {
			t.Fatalf("a stream write failed: %v", err)
		}
		if !strings.Contains(out.String(), "terraform: creating...") {
			t.Errorf("--verbose did not stream the run's own output: %q", out.String())
		}
		if !strings.Contains(sink.String(), "terraform: creating...") {
			t.Errorf("the log does not hold the run's own output: %q", sink.String())
		}
	})
}

func TestAStepEndsOnce(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	step := r.Step("Updating recipes")
	step.Done("changed")
	// A caller that reports the same step twice — a deferred failure after a
	// success, a stage that both left something for the user and did not —
	// must not print a second line or count a second time.
	step.Done("changed again")
	step.Failed(errors.New("too late"), nil)
	o := r.Summary()
	if o.Steps != 1 {
		t.Errorf("the run counts %d steps, want 1: a step ends once", o.Steps)
	}
	if got := lines(out.String()); len(got) != 2 {
		t.Errorf("a step ended twice printed %d lines, want the step and the summary:\n%q", len(got), out.String())
	}
	if strings.Contains(out.String(), "too late") || strings.Contains(out.String(), "changed again") {
		t.Errorf("the second result reached the screen:\n%q", out.String())
	}
	if o.State != Done {
		t.Errorf("a late failure moved the run to %v, want Done: only the first result counts", o.State)
	}
}

func TestNoRunningLineUnderVerbose(t *testing.T) {
	// --verbose streams the run's own output through the reporter, so the
	// terminal belongs to the stream: a carriage-return line in front of it
	// would be drawn through the middle of it.
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Verbose: true})
	step := r.Step("Updating recipes")
	if out.Len() != 0 {
		t.Errorf("a step in flight drew %q on a --verbose terminal", out.String())
	}
	if _, err := r.Stream().Write([]byte("terraform: creating...\n")); err != nil {
		t.Fatalf("a stream write failed: %v", err)
	}
	step.Done("")
	got := out.String()
	if strings.Contains(got, "\r") {
		t.Errorf("a --verbose run drew a carriage return:\n%q", got)
	}
	if !strings.Contains(got, "terraform: creating...") {
		t.Errorf("--verbose did not stream the run's own output:\n%q", got)
	}
}

func TestSpinnerDrawsOnTheTerminalsOwnLine(t *testing.T) {
	// The animation is driven by a ticker; a test that wants one frame sets
	// the interval out of its own way.
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	var term bytes.Buffer
	r := New(Options{Out: &term, Getenv: noEnv, IsTerminal: aTerminal})
	step := r.Step("Updating recipes")
	running := term.String()
	if !strings.HasPrefix(running, "\r") || strings.HasSuffix(running, "\n") {
		t.Errorf("the step in flight is not drawn on the line itself: %q", running)
	}
	if !strings.Contains(running, "Updating recipes") {
		t.Errorf("the line in flight does not name the step: %q", running)
	}
	step.Done("")
	got := term.String()
	if !strings.Contains(got, glyphDone.sym+"\x1b[0m") {
		t.Errorf("the result line does not carry the tick:\n%q", got)
	}
	if !strings.Contains(got, "Updating recipes") {
		t.Errorf("the result line lost the step's name:\n%q", got)
	}
}

func TestPauseKeepsAPromptOnItsOwnLine(t *testing.T) {
	// G1: a prompt is written on a line of its own. The line in flight goes
	// down before the first byte of it, and comes back when the answer
	// arrives — a stage that prompts in the middle of a long apply is still
	// one somebody is watching.
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal})
	step := r.Step("Creating the project")
	// Nothing may be drawn on the prompt's line: it holds a carriage return
	// back to column 0 and then the clear, and nothing between them.
	r.Pause()
	if got := out.String(); !strings.HasSuffix(got, "\r\x1b[K") {
		t.Errorf("the line in flight was not taken down before the prompt: %q", got)
	}
	fmt.Fprint(&out, "Type aurora: ")
	if got := out.String(); !strings.HasSuffix(got, "Type aurora: ") {
		t.Errorf("the prompt is not the last thing on the screen: %q", got)
	}
	r.Resume()
	if got := out.String(); !strings.Contains(lastFrame(got), "Creating the project") {
		t.Errorf("the answer did not put the line in flight back: %q", got)
	}
	// A resume with nothing paused draws nothing: the reporter is not a
	// second caller's to animate.
	before := out.String()
	r.Resume()
	if out.String() != before {
		t.Errorf("a second resume drew again: %q", out.String())
	}
	step.Done("created")
	// Two lines in flight — the step's own, before the pause and after it —
	// and then the one result.
	if got := strings.Count(out.String(), "Creating the project"); got != 3 {
		t.Errorf("the run named the step %d times, want two lines in flight and one result:\n%q", got, out.String())
	}
	// And nothing is left animating after the run: a resume once the step
	// ended draws nothing.
	after := out.String()
	r.Resume()
	if out.String() != after {
		t.Errorf("a resume after the step ended drew over the account: %q", out.String())
	}
}

func TestAbandonTakesAStoppedRunsLineDown(t *testing.T) {
	// A refusal stops the run before the stage has a result: nothing is
	// printed for it, and the line in flight still comes down — it must not
	// outlive the run that drew it.
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal})
	step := r.Step("Creating the project")
	step.Abandon()
	if got := out.String(); !strings.HasSuffix(got, "\r\x1b[K") {
		t.Errorf("the line in flight is still on the screen: %q", got)
	}
	if o := r.Summary(); o.Steps != 0 {
		t.Errorf("an abandoned step counted %d steps, want none", o.Steps)
	}
	if s := out.String(); strings.Contains(s, "Creating the project\n") {
		t.Errorf("an abandoned step printed a line:\n%q", s)
	}
	step.Done("late")
	if s := out.String(); strings.Contains(s, glyphDone.sym) {
		t.Errorf("a result after Abandon printed a line:\n%q", s)
	}
}

// TestShortIsOneClauseAndTheLogKeepsTheWholeOfIt: the converge's account is
// the brief one (Brief), and what makes it brief is this — a reason longer
// than one line is cut at the clause the reason itself carries, and the step's
// whole reason is still written to the log, which is where the command already
// sends a person for the rest. A command that leaves Brief false prints the
// reason it was given, byte for byte.
func TestShortIsOneClauseAndTheLogKeepsTheWholeOfIt(t *testing.T) {
	const reason = "not in a checkout of a repository: run `fugaro update` there to take the repository's own steps, and `fugaro setup --repo` in a checkout to enrol one"
	want := "not in a checkout of a repository: run `fugaro update` there to take…"
	if got := Short(reason); got != want {
		t.Errorf("Short(%q) = %q, want %q", reason, got, want)
	}
	if n := len([]rune(want)); n > shortMax+1 {
		t.Errorf("Short gave %d runes, want at most %d and the ellipsis", n, shortMax+1)
	}
	for _, o := range []struct {
		name  string
		brief bool
		want  string
	}{
		{"the converge's account", true, "– firebase " + want + "\n"},
		{"every other command's", false, "– firebase " + reason + "\n"},
	} {
		t.Run(o.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := &fakeSink{path: "/tmp/x.log"}
			r := New(Options{Out: &out, Getenv: noEnv, Sink: sink, Brief: o.brief})
			r.Step("firebase").Skipped(reason)
			if got := out.String(); got != o.want {
				t.Errorf("the step line is %q, want %q", got, o.want)
			}
			if log := sink.String(); log != "– firebase "+reason+"\n" {
				t.Errorf("the log holds %q, want the whole reason", log)
			}
			// A caller that prints its own lines cuts one only on this answer.
			if got := r.IsBrief(); got != o.brief {
				t.Errorf("IsBrief() = %v, want %v", got, o.brief)
			}
		})
	}
}

// TestShortLeavesAShortReasonAlone: most reasons are short phrases and must not
// move — not a character, not a trailing space.
func TestShortLeavesAShortReasonAlone(t *testing.T) {
	for _, reason := range []string{
		"",
		"No changes",
		"applied",
		"14 to create",
		"no --firebase-project given",
		"the project layer's bucket could not be read",
		strings.Repeat("a", shortMax-1),
	} {
		if got := Short(reason); got != reason {
			t.Errorf("Short(%q) = %q, want it unchanged", reason, got)
		}
	}
	// A reason that carries a clause boundary inside the window stops there
	// rather than at the window's own edge.
	long := "the given reason is long enough to be cut at the clause (and there is more of it after that)"
	if got := Short(long); got != "the given reason is long enough to be cut at the clause…" {
		t.Errorf("Short cut at %q, want the clause", got)
	}
}

// TestDoneWholeKeepsADetailTheCutWouldBeTheLossOf: the brief account cuts a
// step's reason to one clause, and a step whose reason is its result rather
// than a reason for it — a plan's counts and where the whole of that plan is
// kept — ends with DoneWhole and reaches the screen whole. The log holds it
// either way, and a run that is not brief is the same line under both.
func TestDoneWholeKeepsADetailTheCutWouldBeTheLossOf(t *testing.T) {
	// One clause boundary (the first comma) inside shortMax, and the detail's
	// whole point after it: the rest of the counts and the log's path.
	const detail = "6 to create, 2 to update, 5 to delete (log: /tmp/xdg_state_home/fugaro/logs/update-20261124025710-1234.log)"
	if got := Short(detail); got != "6 to create…" {
		t.Fatalf("the cut takes %q of this detail, so it is not the counterexample this test is", got)
	}
	for _, o := range []struct {
		name  string
		brief bool
		want  string
	}{
		{"the brief account", true, detail},
		{"every other command's", false, detail},
	} {
		t.Run(o.name, func(t *testing.T) {
			var out bytes.Buffer
			sink := &fakeSink{path: "/tmp/x.log"}
			r := New(Options{Out: &out, Getenv: noEnv, Sink: sink, Brief: o.brief})
			r.Step("repository acme/sandbox").DoneWhole(detail)
			if got := out.String(); got != "✔ repository acme/sandbox "+o.want+"\n" {
				t.Errorf("the step line is %q, want the detail whole", got)
			}
			if log := sink.String(); log != "✔ repository acme/sandbox "+detail+"\n" {
				t.Errorf("the log holds %q, want the whole detail", log)
			}
		})
	}
	// Done keeps the cut: DoneWhole is one step's choice and not the account's.
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, Sink: &fakeSink{path: "/tmp/x.log"}, Brief: true})
	r.Step("repository acme/sandbox").Done(detail)
	if got := out.String(); got == "✔ repository acme/sandbox "+detail+"\n" {
		t.Errorf("Done printed a detail the brief account cuts: %q", got)
	}
}

// TestWaitsIsOneDimLineCountingTheSteps: a run that stopped at a step leaves
// every step behind it saying the same thing, and the account says it once —
// how many steps never ran, and what they wait for — while the summary still
// counts the steps rather than the line.
func TestWaitsIsOneDimLineCountingTheSteps(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, Sink: &fakeSink{path: "/tmp/x.log"}})
	r.Waits([]string{"firebase", "images", "secrets", "plugin", "repository"}, "installation")
	got := lines(out.String())
	if len(got) != 1 {
		t.Fatalf("the waiting account is %d lines, want one:\n%q", len(got), out.String())
	}
	if want := glyphSkipped.sym + " 5 steps not run (they need installation)"; got[0] != want {
		t.Errorf("the waiting line is %q, want %q", got[0], want)
	}
	if o := r.Summary(); o.Steps != 5 {
		t.Errorf("the run reported %d steps, want the 5 steps the one line stands for", o.Steps)
	}

	var one bytes.Buffer
	r = New(Options{Out: &one, Getenv: noEnv})
	r.Waits([]string{"repository"}, "secrets")
	if want := glyphSkipped.sym + " 1 step not run (it needs secrets)"; lines(one.String())[0] != want {
		t.Errorf("one step's line is %q, want %q", lines(one.String())[0], want)
	}

	var none bytes.Buffer
	r = New(Options{Out: &none, Getenv: noEnv})
	r.Waits(nil, "secrets")
	if none.String() != "" {
		t.Errorf("a run with no waiting step printed %q", none.String())
	}
}

// TestAStoppedRunSaysHowToResumeIt: a run that stopped names the step it
// stopped at and the command that picks it up there, once, in the closing line
// — the step count is left out because most of a stopped run's steps are the
// ones it never reached. A run that is not stopped keeps the count it always
// had, whatever a caller set RerunFrom to.
func TestAStoppedRunSaysHowToResumeIt(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	r.Step("project").Failed(errors.New("the project already exists"), nil)
	r.RerunFrom("fugaro setup", "project")
	o := r.Summary()
	want := "Failed in 0.0s. Rerun fugaro setup to resume at project.\n"
	if got := out.String(); !strings.HasSuffix(got, want) {
		t.Errorf("the closing line of a stopped run is\n%q\nwant it to end with %q", got, want)
	}
	if o.State != Failed || o.Steps != 1 {
		t.Errorf("the run reported %v with %d steps, want Failed with 1", o.State, o.Steps)
	}

	var done bytes.Buffer
	r = New(Options{Out: &done, Getenv: noEnv, NoColor: true})
	r.Step("preflight").Done("ready")
	r.RerunFrom("fugaro setup", "project")
	r.Summary()
	if got := done.String(); !strings.HasSuffix(got, "Done in 0.0s, 1 step (1 changed, 0 unchanged)\n") {
		t.Errorf("a run that finished lost its own closing line:\n%q", got)
	}
}

// TestSummaryCountsUnchanged: the closing line says what the run did with the
// steps it counted (D3474) — how many changed something and how many did not —
// so a repeat update is read off one line rather than by scrolling back
// through the step lines above it. The two counts always add up to the steps.
func TestSummaryCountsUnchanged(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	r.Step("Applying infrastructure changes").Done("applied: 1 to add")
	r.Step("Updating images").Unchanged("")
	r.Step("Publishing the policy").Skipped("unchanged: nothing it plans with has moved")
	o := r.Summary()
	if o.Steps != 3 || o.Changed != 1 || o.Unchanged != 2 {
		t.Fatalf("Summary is %d steps, %d changed, %d unchanged, want 3, 1, 2", o.Steps, o.Changed, o.Unchanged)
	}
	if want := "Done in 0.0s, 3 steps (1 changed, 2 unchanged)\n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("the closing line does not count what changed: want it to end with %q, got:\n%q", want, out.String())
	}
	// A step that failed or was left for the user changed nothing, and the run
	// that failed prints no split at all: the count beside "Failed" is already
	// the least of what that line has to say.
	var stopped bytes.Buffer
	f := New(Options{Out: &stopped, Getenv: noEnv, NoColor: true})
	f.Step("Applying infrastructure changes").Failed(errors.New("boom"), nil)
	fo := f.Summary()
	if fo.Changed != 0 || fo.Unchanged != 1 {
		t.Errorf("a failed step counted %d changed, %d unchanged, want 0 and 1", fo.Changed, fo.Unchanged)
	}
	if strings.Contains(stopped.String(), "changed") {
		t.Errorf("a failed run's closing line carries the split:\n%q", stopped.String())
	}
}

func TestReportWarnedStep(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	r.Step("Copying").Warned("")
	r.Step("Images").Unchanged("")
	o := r.Summary()
	if o.Warned != 1 || o.Unchanged != 2 || o.State != Done {
		t.Fatalf("Summary is %+v, want 1 warned, 2 unchanged, Done", o)
	}
	for _, want := range []string{"⚠ Copying", "(0 changed, 2 unchanged, 1 warned)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestReportChangedAndWarnedStepCountsAsBoth(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	r.Step("Copying").WarnedChanged("")
	r.Step("Images").Unchanged("")
	o := r.Summary()
	if o.Changed != 1 || o.Unchanged != 1 || o.Warned != 1 {
		t.Fatalf("Summary is %+v, want 1 changed, 1 unchanged, 1 warned", o)
	}
	if !strings.Contains(out.String(), "(1 changed, 1 unchanged, 1 warned)") {
		t.Errorf("closing line:\n%s", out.String())
	}
}

func TestQuietUnchangedStepsLeaveNoLine(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, QuietUnchanged: true})
	r.Step("Updating images").Unchanged("")
	r.Step("Publishing the policy").Skipped("nothing moved")
	r.Step("Applying").Done("1 added")
	r.Step("Doctor").Warned("check this")
	o := r.Summary()
	got := out.String()
	for _, w := range []string{"Updating images", "Publishing the policy"} {
		if strings.Contains(got, w) {
			t.Errorf("a no-op step %q drew a line:\n%s", w, got)
		}
	}
	for _, w := range []string{"Applying", "Doctor"} {
		if !strings.Contains(got, w) {
			t.Errorf("step %q lost its line:\n%s", w, got)
		}
	}
	if o.Steps != 4 || o.Unchanged != 3 {
		t.Errorf("counts %d steps, %d unchanged, want 4, 3", o.Steps, o.Unchanged)
	}

	var plain bytes.Buffer
	r = New(Options{Out: &plain, Getenv: noEnv, NoColor: true})
	r.Step("Updating images").Unchanged("")
	if !strings.Contains(plain.String(), "Updating images") {
		t.Errorf("without the option the line must stay:\n%s", plain.String())
	}
}

func TestQuietUnchangedStepsStillLog(t *testing.T) {
	var out bytes.Buffer
	sink := &fakeSink{path: "/tmp/x.log"}
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true, QuietUnchanged: true, Sink: sink})
	r.Step("Updating images").Unchanged("same")
	r.Step("Publishing the policy").Skipped("nothing moved")
	for _, w := range []string{"Updating images same", "Publishing the policy nothing moved"} {
		if !strings.Contains(sink.String(), w) {
			t.Errorf("log lacks %q:\n%s", w, sink.String())
		}
	}
}

func TestRerunLine(t *testing.T) {
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	r.Step("project").Failed(errors.New("boom"), nil)
	if got := r.RerunLine(); got != "" {
		t.Errorf("RerunLine with no rerun set is %q, want empty", got)
	}
	r.RerunFromShown("fugaro update", "project", "Applying infrastructure changes")
	if got, want := r.RerunLine(), "Rerun fugaro update to resume at Applying infrastructure changes."; got != want {
		t.Errorf("RerunLine is %q, want %q", got, want)
	}

	ok := New(Options{Out: &out, Getenv: noEnv, NoColor: true})
	ok.Step("a").Done("")
	ok.RerunFrom("fugaro update", "a")
	if got := ok.RerunLine(); got != "" {
		t.Errorf("a run that did not fail has RerunLine %q", got)
	}
}
