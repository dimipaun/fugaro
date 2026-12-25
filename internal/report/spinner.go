package report

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

// spinFrames are the frames of the line a step in flight is drawn on, in
// order: the plainest alphabet there is, so a narrow font and a console that
// is not quite a terminal both draw it.
var spinFrames = []string{"|", "/", "-", "\\"}

// spinInterval is how fast that line advances. It is a variable rather than a
// constant so a test can put the ticker out of its own way.
var spinInterval = 100 * time.Millisecond

// heartbeatInterval is how often a step with no line in flight says it is
// still running: a minute, which is how long silence takes to read as a hang
// (D3436). A variable for the same reason spinInterval is.
var heartbeatInterval = time.Minute

// startSpinner draws the step in flight on the terminal's own line and keeps
// redrawing it until the step ends — and where no line may be drawn (G4), off
// a terminal, under --verbose, in --json or with colour off, it prints one
// "still …" line a minute instead, so neither reader faces minutes of silence
// (D3436).
//
// It is called with the reporter's lock held and the goroutine it starts
// takes that same lock for every line it draws, so a line can never land
// inside a step's own line.
func (r *Reporter) startSpinner() {
	if r.spin {
		r.drawRunning()
	}
	if r.spinStop != nil {
		// One ticker drives every line in flight: a run with more than one
		// step going (a wave, D3475) redraws them all on its own beat rather
		// than one ticker each.
		return
	}
	stop := make(chan struct{})
	r.spinStop = stop
	// The interval is read here, once, rather than inside the goroutine: it is
	// a variable a test replaces, and a read of it after the test restored the
	// old value would race with that write.
	interval := heartbeatInterval
	if r.spin {
		interval = spinInterval
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				r.mu.Lock()
				if r.spinStop == stop { // still the step in flight
					if r.spin {
						r.spinFrame++
						r.drawRunning()
					} else {
						r.beat()
					}
				}
				r.mu.Unlock()
			}
		}
	}()
}

// drawRunning redraws the lines in flight, each with how long its step has been
// running. One step is drawn on the terminal's own line, exactly as it always
// was: a carriage return is all it takes, because the line it returns to holds
// nothing but the previous frame. Two or more — the stages of a wave the graph
// runs at once (D3475) — are drawn as a block, one line each, and the block is
// redrawn by going back up over it, so a person watching sees every step that
// is going and not just the last one opened. Called with the lock held.
func (r *Reporter) drawRunning() {
	if !r.spin {
		return
	}
	// The erase and the frame it makes room for are one write: a reader of the
	// writer — a test, a log — never sees the gap between them, where a blank
	// screen would be.
	var b strings.Builder
	r.appendErase(&b)
	width := r.width()
	switch n := len(r.running); {
	case n == 0:
	case n == 1:
		s := r.running[0]
		frame := spinFrames[r.spinFrame%len(spinFrames)]
		elapsed := " (" + r.elapsedOf(s) + ")"
		fmt.Fprintf(&b, "\r%s %s%s", r.painted(frame, colourRunning), clipLabel(s.inFlight(), elapsed, width, len(frame)+1), elapsed)
		r.blockDrawn = 1
	default:
		for i, s := range r.running {
			if i > 0 {
				b.WriteString("\n")
			}
			frame := spinFrames[(r.spinFrame+i)%len(spinFrames)]
			elapsed := " (" + r.elapsedOf(s) + ")"
			fmt.Fprintf(&b, "\r\x1b[K%s %s%s", r.painted(frame, colourRunning), clipLabel(s.inFlight(), elapsed, width, len(frame)+1), elapsed)
		}
		r.blockDrawn = n
	}
	fmt.Fprint(r.o.Out, b.String())
}

// width is how many columns the writer the line in flight is drawn on has,
// read at every redraw so a window dragged narrower while a step runs is
// followed (#5121). Options.Width is the reader, and 0 — a nil reader, or one
// that cannot answer — is a width that is not known, where the line is drawn
// whole exactly as it was before. Called with the lock held.
func (r *Reporter) width() int {
	if r.o.Width == nil {
		return 0
	}
	return r.o.Width(r.o.Out)
}

// clipLabel cuts a step's label to what one row of a terminal width columns
// can hold: a line wider than the terminal wraps, and a wrapped line leaves
// its upper rows on the screen, one more on every redraw (#5121). tail is what
// the line carries besides the label — the elapsed time — and prefix is the
// columns before the label, the frame and its space; the last column is left
// empty, because a terminal that fills its last column wraps on the next
// character. The tail is never cut: the elapsed time stays visible on the
// clipped line, and the label is what gives way. A width of 0 is unknown and
// returns the label whole.
func clipLabel(label, tail string, width, prefix int) string {
	if width <= 0 {
		return label
	}
	avail := width - 1 - prefix - runewidth.StringWidth(tail)
	if avail <= 0 {
		return ""
	}
	// runewidth cuts by display width and at a grapheme boundary, so a wide
	// rune or an emoji sequence is never cut through the middle.
	return runewidth.Truncate(label, avail, "")
}

// eraseBlock takes the block off the screen: back up over the lines that were
// drawn, clear each of them, and back to where the block started, so what the
// run prints next lands where the block was. A line that was never drawn is
// nothing to clear. Called with the lock held.
func (r *Reporter) eraseBlock() {
	if !r.spin || r.blockDrawn == 0 {
		return
	}
	var b strings.Builder
	r.appendErase(&b)
	fmt.Fprint(r.o.Out, b.String())
}

// appendErase writes to b the escape sequence that clears the block, and forgets
// it: the block's own lines are all that stand above the cursor. Called with the
// lock held.
func (r *Reporter) appendErase(b *strings.Builder) {
	if r.blockDrawn == 0 {
		return
	}
	if r.blockDrawn > 1 {
		fmt.Fprintf(b, "\x1b[%dA", r.blockDrawn-1)
	}
	for i := 0; i < r.blockDrawn; i++ {
		b.WriteString("\r\x1b[K")
		if i < r.blockDrawn-1 {
			b.WriteString("\n")
		}
	}
	if r.blockDrawn > 1 {
		fmt.Fprintf(b, "\x1b[%dA", r.blockDrawn-1)
	}
	r.blockDrawn = 0
}

// beat prints the one line a step with no line in flight says: that it is
// still running, and for how long. It goes to the human writer and not to the
// log, because it is the screen's liveness rather than something the run did —
// the log holds the step's own output. Called with the lock held.
func (r *Reporter) beat() {
	for _, s := range r.running {
		fmt.Fprintf(r.human, "still %s (%s)\n", s.inFlight(), r.elapsedOf(s))
	}
}

// elapsedOf is how long a step in flight has been running, read from the
// reporter's clock. Called with the lock held.
func (r *Reporter) elapsedOf(s *Step) string {
	return ElapsedText(r.o.Now().Sub(s.since))
}

// stopSpinner ends the redrawing and clears the lines in flight, so the step's
// result — or the closing line, which is shorter — takes their place. It is
// called with the lock held and is safe to call when nothing is drawn. Only a
// line that was drawn is cleared: a heartbeat's line ended on its own newline,
// and a carriage return is not allowed on a writer no spinner may be drawn on.
func (r *Reporter) stopSpinner() {
	if r.spinStop != nil {
		close(r.spinStop)
		r.spinStop = nil
	}
	r.eraseBlock()
}

// elapsedText is how long a step has been running, as its own line reads it:
// whole seconds under a minute, then minutes and seconds. It is a clock a
// person glances at, not a stopwatch.
func ElapsedText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}
