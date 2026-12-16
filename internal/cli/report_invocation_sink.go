package cli

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"sync"

	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/report"
)

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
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
	s     *invocationSink
	buf   []byte
	inKey bool
}

// newInvocationSink returns the sink and its writer for each stream.
func newInvocationSink(log report.Sink) (s *invocationSink, out, errw io.Writer) {
	s = &invocationSink{log: log}
	s.out, s.err = &lineFilter{s: s}, &lineFilter{s: s}
	return s, s.out, s.err
}

func (f *lineFilter) Write(p []byte) (int, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if f.s.done || f.s.ended {
		return len(p), nil
	}
	f.buf = append(f.buf, p...)
	for {
		i := bytes.IndexByte(f.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		f.line(string(f.buf[:i]))
		f.buf = f.buf[i+1:]
	}
}

// line writes one line through the pattern pass; a private key block is
// dropped from its BEGIN line to its END line, or to the stream's end.
func (f *lineFilter) line(l string) {
	drop := f.inKey
	for {
		re := keyBegin
		if f.inKey {
			re = keyEnd
		}
		loc := re.FindStringIndex(l)
		if loc == nil {
			break
		}
		f.inKey, drop, l = !f.inKey, true, l[loc[1]:]
	}
	if !drop {
		_, _ = io.WriteString(f.s.log, redact.Text(l, nil)+"\n")
	}
}

func (f *lineFilter) flush() {
	if len(f.buf) > 0 {
		f.line(string(f.buf))
		f.buf = nil
	}
}

func (s *invocationSink) flushLocked() {
	s.out.flush()
	s.err.flush()
}

// Raw writes a line past the filter, after both streams' partial lines, so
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
