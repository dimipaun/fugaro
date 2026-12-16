package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"golang.org/x/term"
)

// starGeom is what the star renderer needs to know about the screen: the
// terminal's size, and the prompt the stars follow (it starts in column 1).
type starGeom struct {
	width, height int
	prompt        string
}

// starRender is the bytes that take a row of stars from `before` to `after`.
// A star in the last column is followed by \r\n, so the cursor's row is known
// on every terminal whatever its pending-wrap rule. An erase never uses \b: it
// moves by absolute column (and up by whole rows), because after a star in the
// last column \b lands on the wrong one. Where a star cannot be reached (the
// size is unknown, or the stars no longer fit the screen) it starts a fresh
// line with the prompt and the stars that remain.
func starRender(g starGeom, before, after int) []byte {
	var b bytes.Buffer
	pc := utf8.RuneCountInString(g.prompt)
	stars := func(from, to int) {
		for i := from; i < to; i++ {
			b.WriteByte('*')
			if g.width > 0 && (pc+i+1)%g.width == 0 {
				b.WriteString("\r\n")
			}
		}
	}
	switch {
	case after == before:
	case after > before:
		stars(before, after)
	case g.width <= 0 || g.height <= 0 || (pc+before)/g.width >= g.height:
		b.WriteString("\r\n" + g.prompt)
		stars(0, after)
	default:
		from, to := pc+before, pc+after
		up := from/g.width - to/g.width
		if up > 0 {
			fmt.Fprintf(&b, "\x1b[%dA", up)
		}
		fmt.Fprintf(&b, "\x1b[%dG", to%g.width+1)
		if up > 0 {
			b.WriteString("\x1b[J")
		} else {
			b.WriteString("\x1b[K")
		}
	}
	return b.Bytes()
}

// lineCountRender is the bytes that take the PEM prompt's line count from
// `before` to `after` lines, drawn after the prompt as "N lines" and redrawn by
// the same absolute-column rules as the stars: the old count is erased as a
// run of cells, so a count that wrapped is still cleared.
func lineCountRender(g starGeom, before, after int) []byte {
	if after == before {
		return nil
	}
	label := func(n int) string {
		if n == 1 {
			return "1 line"
		}
		return fmt.Sprintf("%d lines", n)
	}
	var b bytes.Buffer
	if before > 0 {
		b.Write(starRender(g, len(label(before)), 0))
	}
	pc := utf8.RuneCountInString(g.prompt)
	for i, c := range []byte(label(after)) {
		b.WriteByte(c)
		if g.width > 0 && (pc+i+1)%g.width == 0 {
			b.WriteString("\r\n")
		}
	}
	return b.Bytes()
}

// hiddenLines turns the engine's single line into a multi-line read (the
// PEM): Enter on a non-empty line calls onLine with its 1-based number and
// text, and the read ends when it reports the last line. draw then counts
// lines, not runes. eof is the error of Ctrl-D on an empty line.
type hiddenLines struct {
	onLine func(n int, line []byte) (last bool, err error)
	eof    error
}

// readHiddenRaw reads one line from the terminal f in raw mode, so no byte of
// it is echoed, and calls draw(before, after) with the rune count the screen
// shows and the one it should show as the input changes. draw, and every
// write to prompt, happens on the caller's goroutine, and nothing is written
// once this returns. The reading goroutine only reads, one chunk each time it
// is asked, so no read is outstanding after Enter and the next prompt gets its
// whole paste; only a cancelled ctx leaves one, for a process that exits soon
// after. Enter ends the read; Ctrl-C and a cancelled ctx return errCancelled
// with nothing kept; Ctrl-D is ignored; a real end of input ends the read with
// an error. Backspace drops a rune, Ctrl-U the whole value, and escape
// sequences (arrows, the bracketed-paste markers) are dropped. The terminal
// is restored on every exit, a panic included, after the input nobody read is
// flushed (a refused paste's tail must not reach the shell), and every buffer
// holding value bytes is cleared, the bytes that follow Enter in the same read included.
// With lines set it reads several (all returned, each ended by "\n"): an
// over-cap paste is then discarded up to its "-----END " line, and draw gets
// line counts.
func readHiddenRaw(ctx context.Context, f *os.File, prompt io.Writer, text string, draw func(before, after int), lines *hiddenLines) (out []byte, err error) {
	fd := int(f.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, userErr("reading the terminal's state: %v", err)
	}
	// One allocation that never grows, so no stale copy of the value is left behind.
	value := make([]byte, 0, maxSecretBytes+4)
	var all []byte
	if lines != nil {
		all = make([]byte, 0, maxSecretBytes+8)
	}
	defer func() {
		flushPendingInput(fd)
		_ = term.Restore(fd, state)
		if r := recover(); r != nil {
			out, err = nil, userErr("reading the value from the terminal failed")
		}
		clear(value)
		if out == nil {
			clear(all)
		}
		fmt.Fprintln(prompt)
	}()

	type chunk struct {
		b   []byte
		err error
	}
	req := make(chan struct{}, 1)
	chunks := make(chan chunk, 1)
	quit := make(chan struct{})
	defer close(quit)
	defer close(req)
	go func() {
		buf := make([]byte, 4096)
		for range req {
			n, rerr := f.Read(buf)
			c := chunk{append([]byte(nil), buf[:n]...), rerr}
			clear(buf[:n])
			select {
			case <-quit:
				clear(c.b)
				return
			default:
			}
			chunks <- c
		}
	}()

	fmt.Fprint(prompt, text)
	var head [9]byte // the over-cap tail's current line start, to spot its -----END line
	defer clear(head[:])
	nline, hn := 0, 0
	drawn, esc, over := 0, 0, false // esc: 1 after ESC, 2 inside a CSI sequence, 3 after ESC O (an SS3 key: one more byte)
	flush := func() {
		n := utf8.RuneCount(value)
		if lines != nil {
			n = nline
		}
		if n != drawn {
			draw(drawn, n)
			drawn = n
		}
	}
	step := func(b []byte) (line []byte, finished bool, err error) {
		defer clear(b)
		for _, ch := range b {
			if ch < 0x20 && ch != 0x1b { // a control byte ends an unfinished escape, so Enter and Ctrl-C still land
				esc = 0
			}
			switch {
			case esc == 1:
				switch ch {
				case '[':
					esc = 2
				case 'O':
					esc = 3
				default:
					esc = 0
				}
			case esc == 3:
				esc = 0
			case esc == 2:
				if ch >= 0x40 && ch <= 0x7e { // the sequence's final byte
					esc = 0
				}
			case ch == 0x1b:
				esc = 1
			case ch == 3:
				return nil, true, errCancelled
			case ch == 4 && lines != nil && !over && len(value) == 0:
				return nil, true, lines.eof
			case ch == '\r' || ch == '\n':
				if over {
					if lines == nil || string(head[:hn]) == "-----END " {
						return nil, true, userErr("the value is over the 64 KiB limit; nothing was stored")
					}
					hn = 0
					break
				}
				if lines != nil {
					if len(value) == 0 {
						break
					}
					nline++
					last, lerr := lines.onLine(nline, value)
					if lerr != nil {
						return nil, true, lerr
					}
					all = append(append(all, value...), '\n')
					clear(value)
					value = value[:0]
					if last {
						flush()
						return all, true, nil
					}
					break
				}
				flush()
				return bytes.Clone(value), true, nil
			case ch == 0x7f || ch == 8:
				if len(value) > 0 {
					_, size := utf8.DecodeLastRune(value)
					clear(value[len(value)-size:])
					value = value[:len(value)-size]
				}
			case ch == 21:
				clear(value)
				value = value[:0]
			case ch >= 0x20 || ch == '\t':
				if over {
					if hn < len(head) {
						head[hn] = ch
						hn++
					}
					break
				}
				value = append(value, ch)
				if len(all)+len(value) > maxSecretBytes+3 {
					// Keep reading, and discard, up to Enter: the tail left in the tty queue would reach the shell.
					over = true
					hn = copy(head[:], value)
					clear(value)
					value = value[:0]
				}
			}
		}
		flush()
		return nil, false, nil
	}
	for {
		req <- struct{}{}
		var c chunk
		select {
		case c = <-chunks:
		case <-ctx.Done():
			return nil, errCancelled
		}
		if ctx.Err() != nil {
			clear(c.b)
			return nil, errCancelled
		}
		line, finished, serr := step(c.b)
		if finished {
			return line, serr
		}
		if c.err != nil {
			return nil, userErr("reading the value from the terminal: %v", c.err)
		}
	}
}
