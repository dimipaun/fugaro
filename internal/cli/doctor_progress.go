package cli

import (
	"fmt"
	"io"
	"sync"

	"github.com/dimipaun/fugaro/internal/report"
)

// doctorProgress is one line on stderr, redrawn in place, while the checks
// run. A nil one draws nothing: it is what every non-terminal run holds.
type doctorProgress struct {
	mu     sync.Mutex
	w      io.Writer
	style  report.Style
	groups []string
	done   []bool
	n      int
	drawn  bool
}

// newDoctorProgress is nil unless w is a terminal and the run is not --json:
// no frame ever reaches a pipe, a capture or an agent's log.
func newDoctorProgress(w io.Writer, asJSON bool) *doctorProgress {
	if asJSON || !writerIsTerminal(w) {
		return nil
	}
	// Past the invocation log's tee: a frame is for the screen, never the log.
	for t, ok := w.(*termTee); ok; t, ok = w.(*termTee) {
		w = t.w
	}
	return &doctorProgress{w: w, style: doctorStyle(w)}
}

func (p *doctorProgress) begin(groups []string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.groups, p.done, p.n = groups, make([]bool, len(groups)), 0
	p.draw()
}

func (p *doctorProgress) finish(i int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done[i] = true
	p.n++
	p.draw()
}

func (p *doctorProgress) draw() {
	group := ""
	for i, d := range p.done {
		if !d {
			group = p.groups[i]
			break
		}
	}
	if group == "" {
		return
	}
	fmt.Fprint(p.w, "\r\x1b[K"+p.style.Dim(fmt.Sprintf("Reading %s %d/%d", group, p.n, len(p.groups))))
	p.drawn = true
}

func (p *doctorProgress) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.drawn {
		fmt.Fprint(p.w, "\r\x1b[K")
		p.drawn = false
	}
}
