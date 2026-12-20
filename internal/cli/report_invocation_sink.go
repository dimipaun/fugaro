package cli

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/report"
)

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	// termCodes is any CSI sequence (colour, erase, cursor moves) the screen gets; the log is plain text.
	termCodes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
)

// invocationSink is the root log's sink. exec copies a child's stdout and
// stderr on separate goroutines, so one mutex guards both streams and the file.
type invocationSink struct {
	mu       sync.Mutex
	log      report.Sink
	out, err *lineFilter
	done     bool
	ended    bool
}

// lineFilter keeps one stream's partial line, so a token split across writes
// is whole when the pattern pass sees it and the other stream cannot split it.
type lineFilter struct {
	s        *invocationSink
	buf      []byte
	inKey    bool
	dropping bool   // past maxLine: the rest of the line is dropped
	tail     string // unmatched end of the dropped bytes, so a marker split at the cut is seen
}

const (
	maxLine = 1 << 20
	overlap = 64
	cutLine = "[line too long: dropped]"
)

// newInvocationSink returns the sink and its writer for each stream.
func newInvocationSink(log report.Sink) (s *invocationSink, out, errw io.Writer) {
	s = &invocationSink{log: log}
	s.out, s.err = &lineFilter{s: s}, &lineFilter{s: s}
	return s, s.out, s.err
}

func (f *lineFilter) Write(p []byte) (int, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	n := len(p)
	if f.s.done || f.s.ended {
		return n, nil
	}
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if f.dropping {
			f.skip(string(chunk))
		} else {
			f.buf = append(f.buf, chunk...)
			if len(f.buf) > maxLine {
				f.overflow()
			}
		}
		if i < 0 {
			return n, nil
		}
		if f.dropping {
			f.dropping, f.tail = false, ""
		} else {
			f.line(string(f.buf))
			f.buf = f.buf[:0]
		}
		p = p[i+1:]
	}
	return n, nil
}

// overflow fails closed: the line is too long to redact in time, so it is
// replaced by one marker line, and its key markers are still walked.
func (f *lineFilter) overflow() {
	_, _ = io.WriteString(f.s.log, cutLine+"\n")
	f.dropping = true
	l := string(f.buf)
	f.buf = nil
	f.tail = ""
	f.skip(l)
}

func (f *lineFilter) skip(chunk string) {
	data := f.tail + chunk
	_, end := f.walk(data)
	f.tail = data[max(end, len(data)-overlap):]
}

// walk follows the key markers in s in order and returns whether it passed
// one and where the last ended.
func (f *lineFilter) walk(s string) (touched bool, end int) {
	for {
		re := keyBegin
		if f.inKey {
			re = keyEnd
		}
		loc := re.FindStringIndex(s[end:])
		if loc == nil {
			return
		}
		f.inKey, touched = !f.inKey, true
		end += loc[1]
	}
}

// line writes one line through the pattern pass; a private key block is
// dropped from its BEGIN line to its END line, or to the stream's end.
func (f *lineFilter) line(l string) {
	drop := f.inKey
	// The walk sees every draw, codes removed: a marker a redraw overwrote on
	// screen still opens or closes a key block, and one a colour split is whole.
	if touched, _ := f.walk(termCodes.ReplaceAllString(l, "")); !drop && !touched {
		_, _ = io.WriteString(f.s.log, redact.Text(plainLine(l), nil)+"\n")
	}
}

// plainLine is what the screen shows of l: no colour or erase codes, and of
// a line redrawn with carriage returns, only its last draw.
func plainLine(l string) string {
	// Only a real line-end \r is trimmed: "text\r\x1b[K" is a cleared line, so its old draw must go.
	l = termCodes.ReplaceAllString(strings.TrimSuffix(l, "\r"), "")
	if i := strings.LastIndexByte(l, '\r'); i >= 0 {
		l = l[i+1:]
	}
	return l
}

func (f *lineFilter) flush() {
	if len(f.buf) > 0 && !f.dropping {
		f.line(string(f.buf))
		f.buf = nil
	}
}

func (s *invocationSink) flushLocked() {
	s.out.flush()
	s.err.flush()
}

// Raw writes a line past the filter: only report.ExitLine's output, never
// command text. It goes after both streams' partial lines, so
// nothing a stream still holds lands after it.
func (s *invocationSink) Raw(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.ended {
		return
	}
	s.flushLocked()
	s.ended = true // a write after the exit line could split a token around it
	_, _ = io.WriteString(s.log, line+"\n")
}

// Discard closes and removes the file; every later write is a no-op.
func (s *invocationSink) Discard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.done = true
	_ = s.log.Close()
	if p := s.log.Path(); p != "" {
		_ = os.Remove(p)
	}
}

// Close flushes each stream's partial line through the filter and closes.
func (s *invocationSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return nil
	}
	s.flushLocked()
	s.done = true
	return s.log.Close()
}
