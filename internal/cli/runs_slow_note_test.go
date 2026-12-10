package cli

//fugaro:labels runs

// The slow-listing note (Do 4): a listing that took longer than lsSlowNote
// says, in one line on stderr, what it read and how many runs. Which path
// answered is the thing the line is for -- a --pr listing reads the pull
// request's index and the last day, not the window a --pr listing without an
// index falls back to -- and the count and the moment are read off the read,
// so the wording is pinned here rather than left to a person to notice.

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runview"
)

func TestRunsLsSlowNoteSaysWhatItRead(t *testing.T) {
	rows := make([]runview.Row, 30)
	for _, c := range []struct {
		name      string
		read      lsRead
		o         *lsOptions
		prIndexed bool
		took      time.Duration
		want      string // the line's own words, or "" for no line at all
	}{
		{"index", lsRead{rows: rows, index: &lsIndexState{}}, &lsOptions{}, false,
			lsSlowNote + time.Second, "read the run index: 30 runs in 11s"},
		{"window", lsRead{rows: rows}, &lsOptions{}, false,
			lsSlowNote + time.Second, "read the runs bucket's window: 30 runs in 11s"},
		{"pr index", lsRead{rows: rows}, &lsOptions{pr: 7}, true,
			lsSlowNote + time.Second, "read the pull request's index and the last day's runs: 30 runs in 11s"},
		{"pr fallback", lsRead{rows: rows}, &lsOptions{pr: 7}, false,
			lsSlowNote + time.Second, "read the runs bucket's window: 30 runs in 11s"},
		{"at the threshold", lsRead{rows: rows}, &lsOptions{}, false, lsSlowNote, ""},
		{"under it", lsRead{rows: rows, index: &lsIndexState{}}, &lsOptions{}, false, time.Second, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			noteSlowListing(&buf, c.read, c.o, c.prIndexed, c.took)
			got := buf.String()
			if c.want == "" {
				if got != "" {
					t.Fatalf("a listing of %s printed %q, want nothing", c.took, got)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("the note is %q, want it to say %q", got, c.want)
			}
			// The project's own rule: a line a person reads stays under about
			// 140 characters.
			if n := len(strings.TrimSuffix(got, "\n")); n > 140 {
				t.Errorf("the note is %d characters, want at most 140: %q", n, got)
			}
		})
	}
}
