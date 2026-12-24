package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// daemonLog stamps every line of one daemon with the time and the project, and
// counts a repeat instead of writing it: one refusal every cycle once buried
// the log (F5). Its lock also serialises the loop with the endpoint's
// goroutines, so both streams go through one daemonLog.
type daemonLog struct {
	mu      sync.Mutex
	project string
	now     func() time.Time
	said    map[string]*saidLine
}

// saidLine is the last line of one step: when it was last written and how many
// identical ones have been held back since.
type saidLine struct {
	w       io.Writer
	line    string
	at      time.Time
	last    time.Time
	repeats int
}

func newDaemonLog(project string, now func() time.Time) *daemonLog {
	return &daemonLog{project: project, now: now, said: map[string]*saidLine{}}
}

func (l *daemonLog) writer(w io.Writer) io.Writer { return daemonLogWriter{l: l, w: w} }

type daemonLogWriter struct {
	l *daemonLog
	w io.Writer
}

// forget drops what line's step last said, so line is written even if it is the
// same again.
func (l *daemonLog) forget(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.said, logStep(line))
}

// Write takes whole lines, which every writer of the daemon hands over.
func (d daemonLogWriter) Write(p []byte) (int, error) {
	d.l.mu.Lock()
	defer d.l.mu.Unlock()
	for _, line := range strings.Split(strings.TrimSuffix(string(p), "\n"), "\n") {
		if err := d.l.write(d.w, line); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (l *daemonLog) write(w io.Writer, line string) error {
	now := l.now()
	// An hour on, a held count is written even if its line never comes again.
	for step, s := range l.said {
		if now.Sub(s.at) < time.Hour {
			continue
		}
		if s.repeats == 0 {
			delete(l.said, step)
		} else if err := l.flush(s, now); err != nil {
			return err
		}
	}
	step := logStep(line)
	s := l.said[step]
	switch {
	case s == nil:
		s = &saidLine{}
		l.said[step] = s
	case s.line == line:
		s.repeats++
		s.last = now
		return nil
	case s.repeats > 0:
		if err := l.flush(s, now); err != nil {
			return err
		}
	}
	*s = saidLine{w: w, line: line, at: now}
	return l.emit(w, now, line)
}

func (l *daemonLog) flush(s *saidLine, now time.Time) error {
	err := l.emit(s.w, now, fmt.Sprintf("%s (repeated %d times, last at %s)", s.line, s.repeats, s.last.UTC().Format(time.RFC3339)))
	s.at, s.repeats = now, 0
	return err
}

func (l *daemonLog) emit(w io.Writer, now time.Time, line string) error {
	_, err := fmt.Fprintf(w, "%s %s: %s\n", now.UTC().Format(time.RFC3339), l.project, line)
	return err
}

// logStep is what a line is about: everything before its last ": ", which is
// where the daemon's lines carry what varies. A line with none, past the
// "orchestrator <id>: " opening, is its own step.
func logStep(line string) string {
	from := 0
	if strings.HasPrefix(line, "orchestrator") {
		if i := strings.Index(line, ": "); i >= 0 {
			from = i + 2
		}
	}
	if i := strings.LastIndex(line[from:], ": "); i >= 0 {
		return line[:from+i]
	}
	return line
}
