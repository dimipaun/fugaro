package report

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"
)

// aTerminalOf is a terminal cols columns wide: the stand-in for the width
// reader a real run gets from the terminal itself (cli's terminalWidth).
func aTerminalOf(cols int) func(io.Writer) int { return func(io.Writer) int { return cols } }

// ansiEscape matches one SGR sequence, which is not a column.
var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*m")

// visibleWidth is what a frame occupies on the screen: its display width with
// the colour off, because the escapes termenv writes are not columns.
func visibleWidth(s string) int {
	s = strings.TrimPrefix(s, "\r")
	return runewidth.StringWidth(ansiEscape.ReplaceAllString(s, ""))
}

// fakeClock is the reporter's clock under a test's hand: the elapsed time the
// liveness lines carry is read from it, so a step that has to run for a minute
// is a step the test has moved a minute forward. It is guarded, because the
// reporter's own goroutine reads it.
type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// syncBuf is a writer a test reads while the reporter's own goroutine writes
// it: the line in flight and the heartbeat are drawn from a ticker.
type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitForOutput blocks until out holds at, or fails the test.
func waitForOutput(t *testing.T, out *syncBuf, at string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), at) {
		if time.Now().After(deadline) {
			t.Fatalf("%q was never written:\n%q", at, out.String())
		}
		time.Sleep(time.Millisecond)
	}
}

// lastFrame is what is on the terminal's own line: everything after the last
// carriage return, which is where a redraw returns to.
func lastFrame(s string) string {
	if i := strings.LastIndex(s, "\r"); i >= 0 {
		return s[i:]
	}
	return s
}

// TestSpinnerShowsElapsed: on a terminal the line in flight carries how long
// the step has been running, and it keeps up with the clock as the frames
// redraw (D3436).
func TestSpinnerShowsElapsed(t *testing.T) {
	was := spinInterval
	spinInterval = time.Millisecond
	t.Cleanup(func() { spinInterval = was })

	clock := &fakeClock{at: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Now: clock.now})
	step := r.Step("Applying infrastructure changes")
	if frame := lastFrame(out.String()); !strings.Contains(frame, "Applying infrastructure changes (0s)") {
		t.Errorf("the line in flight does not carry the elapsed time: %q", frame)
	}
	clock.advance(61 * time.Second)
	waitForOutput(t, &out, "(1m01s)")
	frame := lastFrame(out.String())
	if !strings.Contains(frame, "Applying infrastructure changes (1m01s)") {
		t.Errorf("the line in flight is %q, want the step's name and its elapsed time", frame)
	}
	if strings.HasSuffix(frame, "\n") {
		t.Errorf("the line in flight ended on a newline: %q", frame)
	}
	step.Done("")
}

// TestHeartbeatWithoutTTY: where no line in flight may be drawn, a step that
// runs on says so once a minute, with the time it has taken, and it stops
// saying so when the step ends (D3436).
func TestHeartbeatWithoutTTY(t *testing.T) {
	was := heartbeatInterval
	heartbeatInterval = time.Millisecond
	t.Cleanup(func() { heartbeatInterval = was })

	clock := &fakeClock{at: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, Now: clock.now})
	step := r.Step("Applying infrastructure changes")
	if got := out.String(); strings.Contains(got, "\r") {
		t.Fatalf("a step in flight drew a carriage return off a terminal: %q", got)
	}
	clock.advance(61 * time.Second)
	waitForOutput(t, &out, "still Applying infrastructure changes (1m01s)")
	if got := out.String(); !strings.HasPrefix(got, "still ") {
		t.Errorf("the first line of a long step is %q, want the still line", got)
	}
	step.Done("")
	after := out.String()
	time.Sleep(20 * time.Millisecond)
	if out.String() != after {
		t.Errorf("the heartbeat outlived the step it belongs to:\n%q", out.String())
	}
}

// TestHeartbeatHoldsOffForAQuestion: a prompt is a line a person has to read,
// so it takes the heartbeat down with it. Off a terminal nothing is drawn, and
// a "still …" line landing there is written over the question itself (G1).
func TestHeartbeatHoldsOffForAQuestion(t *testing.T) {
	was := heartbeatInterval
	heartbeatInterval = time.Millisecond
	t.Cleanup(func() { heartbeatInterval = was })

	clock := &fakeClock{at: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, Now: clock.now})
	step := r.Step("Applying infrastructure changes")
	clock.advance(61 * time.Second)
	waitForOutput(t, &out, "still Applying infrastructure changes (1m01s)")

	r.Pause()
	quiet := out.String()
	time.Sleep(20 * time.Millisecond)
	if got := out.String(); got != quiet {
		t.Errorf("the heartbeat ran on while a question was on the screen:\n%q", strings.TrimPrefix(got, quiet))
	}

	r.Resume()
	clock.advance(time.Minute)
	waitForOutput(t, &out, "still Applying infrastructure changes (2m01s)")
	step.Done("")
}

// TestElapsedTextIsAClock: the elapsed time is drawn the way a person reads a
// clock, not as a stopwatch: whole seconds under a minute, then minutes.
func TestElapsedTextIsAClock(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{9 * time.Second, "9s"},
		{59 * time.Second, "59s"},
		{time.Minute, "1m00s"},
		{61 * time.Second, "1m01s"},
		{2*time.Hour + 3*time.Minute + 4*time.Second, "2h03m"},
		{-time.Second, "0s"},
	}
	for _, c := range cases {
		if got := ElapsedText(c.d); got != c.want {
			t.Errorf("ElapsedText(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// TestSlowStepCarriesItsDuration: a step whose work took ten seconds or more
// ends its line with its own clock, so a repeat update's slow stages are
// visible beside the fast ones; a step under that is the line it always was,
// because "(2s)" beside every step is noise rather than information.
func TestSlowStepCarriesItsDuration(t *testing.T) {
	clock := &fakeClock{at: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
	var out bytes.Buffer
	r := New(Options{Out: &out, Getenv: noEnv, Now: clock.now})

	quick := r.Step("Updating the credentials service")
	clock.advance(5 * time.Second)
	quick.Done("applied")
	if got := out.String(); strings.Contains(got, "(5s)") {
		t.Errorf("a quick step carries a duration: %q", got)
	}

	out.Reset()
	clock.advance(time.Second) // 6s in
	slow := r.Step("Updating the credentials service")
	clock.advance(212 * time.Second)
	slow.Done("applied")
	if got := out.String(); !strings.Contains(got, "applied (3m32s)") {
		t.Errorf("a slow step's line does not carry its duration: %q", got)
	}
}

// TestSeveralStepsDrawAsABlock: a graph that runs several stages at once
// (D3475) draws every step in flight, one line each, and a step that ends
// leaves the rest on the screen rather than taking them down with it.
func TestSeveralStepsDrawAsABlock(t *testing.T) {
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal})
	a := r.Step("Applying infrastructure changes")
	b := r.Step("Building images")

	got := out.String()
	i, j := strings.Index(got, "Applying infrastructure changes"), strings.Index(got, "Building images")
	if i < 0 || j < 0 {
		t.Fatalf("a step in flight is missing from the block: %q", got)
	}
	if !strings.Contains(got[i:j], "\n") {
		t.Errorf("the two steps in flight are not on lines of their own: %q", got)
	}

	a.Done("")
	if n := len(r.running); n != 1 {
		t.Errorf("%d steps in flight after one ended, want 1", n)
	}
	if r.blockDrawn != 1 {
		t.Errorf("the block is %d lines after one step ended, want 1", r.blockDrawn)
	}
	got = out.String()
	if !strings.Contains(lastFrame(got), "Building images") {
		t.Errorf("the step still running is not drawn under the one that ended: %q", got)
	}
	b.Done("")
}

// TestLineInFlightFitsTheTerminal: a label wider than the terminal is clipped,
// so the line in flight stays on one row — a wrapped line leaves its upper rows
// on the screen and every redraw adds another (#5121) — and the elapsed time is
// still on it, because it is the label that gives way.
func TestLineInFlightFitsTheTerminal(t *testing.T) {
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	clock := &fakeClock{at: time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)}
	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Width: aTerminalOf(40), Now: clock.now})
	label := "Setting the bitbucket token for the repository that owns the deploy"
	step := r.Step(label)

	frame := lastFrame(out.String())
	if !strings.Contains(frame, "(0s)") {
		t.Errorf("the clipped line dropped the elapsed time: %q", frame)
	}
	if w := visibleWidth(frame); w >= 40 {
		t.Errorf("the line in flight is %d columns on a 40-column terminal: %q", w, frame)
	}
	if strings.Contains(frame, label) {
		t.Errorf("the whole label was drawn on a 40-column terminal: %q", frame)
	}
	step.Done("")
}

// TestLineInFlightWholeWithNoWidth: a width that cannot be read — no reader at
// all, or one that answers 0 — is today's line, whole, however long the label.
func TestLineInFlightWholeWithNoWidth(t *testing.T) {
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	label := "Setting the bitbucket token for the repository that owns the deploy"
	for _, c := range []struct {
		name  string
		width func(io.Writer) int
	}{
		{"no width reader", nil},
		{"a width that cannot be read", aTerminalOf(0)},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out syncBuf
			r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Width: c.width})
			step := r.Step(label)
			if frame := lastFrame(out.String()); !strings.Contains(frame, label+" (0s)") {
				t.Errorf("the line in flight is not the whole label: %q", frame)
			}
			step.Done("")
		})
	}
}

// TestLineInFlightCountsWideRunes: the clip is by display width and not by
// bytes or runes, so a CJK or emoji label fills the row rather than overrunning
// it or stopping early.
func TestLineInFlightCountsWideRunes(t *testing.T) {
	was := spinInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval = was })

	for _, c := range []struct{ name, label string }{
		{"CJK", strings.Repeat("世界", 20)},
		{"emoji", strings.Repeat("🚀", 20)},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out syncBuf
			r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal, Width: aTerminalOf(40)})
			step := r.Step(c.label)

			frame := lastFrame(out.String())
			if !strings.Contains(frame, "(0s)") {
				t.Errorf("the clipped line dropped the elapsed time: %q", frame)
			}
			w := visibleWidth(frame)
			if w >= 40 {
				t.Errorf("the line in flight is %d columns on a 40-column terminal: %q", w, frame)
			}
			// A line clipped by bytes or by runes would not come near the
			// terminal's own width; one clipped by display width fills it to
			// within the one column the clip leaves empty.
			if w < 38 {
				t.Errorf("the line in flight is %d columns on a 40-column terminal, so the label was not counted by display width: %q", w, frame)
			}
			step.Done("")
		})
	}
}

// TestStepInFlightChangesItsText: the line in flight and the "still" line carry
// the new text, the log and the result line keep the step's name, and an empty
// text gives it back.
func TestStepInFlightChangesItsText(t *testing.T) {
	spin, beat := spinInterval, heartbeatInterval
	spinInterval, heartbeatInterval = time.Millisecond, time.Millisecond
	t.Cleanup(func() { spinInterval, heartbeatInterval = spin, beat })

	for _, c := range []struct {
		name     string
		terminal func(io.Writer) bool
		want     string
	}{
		{"terminal", aTerminal, "Reading repositories 1/2 ("},
		{"off a terminal", nil, "still Reading repositories 1/2 ("},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out syncBuf
			sink := &fakeSink{}
			r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: c.terminal, Sink: sink})
			step := r.Step("Reading the installation")
			var wg sync.WaitGroup
			for range 4 {
				wg.Add(1)
				go func() { defer wg.Done(); step.Show("Reading repositories 1/2") }()
			}
			wg.Wait()
			waitForOutput(t, &out, c.want)
			step.Show("")
			from := len(out.String())
			deadline := time.Now().Add(10 * time.Second)
			for !strings.Contains(out.String()[from:], "Reading the installation") {
				if time.Now().After(deadline) {
					t.Fatalf("the old text never came back: %q", out.String())
				}
				time.Sleep(time.Millisecond)
			}
			step.Show("Building images")
			step.Done("")
			if got := sink.String(); !strings.Contains(got, "Reading the installation") || strings.Contains(got, "Reading repositories") || strings.Contains(got, "Building images") {
				t.Errorf("the log does not keep the step's name alone: %q", got)
			}
			if got := lastFrame(out.String()); strings.Contains(got, "Building images") {
				t.Errorf("the result line carries the in-flight text: %q", got)
			}
		})
	}
}

// TestStepTextChangeAfterTheEndIsNothing: an ended step draws nothing again.
func TestStepTextChangeAfterTheEndIsNothing(t *testing.T) {
	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal})
	step := r.Step("Reading the installation")
	step.Abandon()
	before := out.String()
	step.Show("Building images")
	if got := out.String(); got != before {
		t.Errorf("an ended step wrote %q", strings.TrimPrefix(got, before))
	}
}

// TestAbandonKeepsTheOtherStepDrawn: ending one step keeps the others drawn, on
// a terminal and off.
func TestAbandonKeepsTheOtherStepDrawn(t *testing.T) {
	spin, beat := spinInterval, heartbeatInterval
	spinInterval = time.Hour
	t.Cleanup(func() { spinInterval, heartbeatInterval = spin, beat })

	var out syncBuf
	r := New(Options{Out: &out, Getenv: noEnv, IsTerminal: aTerminal})
	kept := r.Step("Applying infrastructure changes")
	r.Step("Reading repositories 1/2").Abandon()
	frame := lastFrame(out.String())
	if !strings.Contains(frame, "Applying infrastructure changes") {
		t.Errorf("the step still running is not drawn: %q", out.String())
	}
	kept.Done("")

	heartbeatInterval = time.Millisecond
	var plain syncBuf
	r = New(Options{Out: &plain, Getenv: noEnv})
	kept = r.Step("Applying infrastructure changes")
	r.Step("Reading repositories 1/2").Abandon()
	waitForOutput(t, &plain, "still Applying infrastructure changes")
	kept.Done("")
}
