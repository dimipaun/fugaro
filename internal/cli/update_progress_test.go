package cli

//fugaro:labels update

import (
	"context"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

var ansiRe = regexp.MustCompile(`^\x1b\[([0-9;]*)([A-Za-z])`)

// termText is what a terminal shows after out: carriage returns, line erases
// and cursor-ups applied, colour dropped.
func termText(out string) string {
	lines := [][]rune{nil}
	row, col := 0, 0
	for i := 0; i < len(out); {
		if m := ansiRe.FindStringSubmatch(out[i:]); m != nil {
			switch m[2] {
			case "K":
				lines[row] = lines[row][:min(col, len(lines[row]))]
			case "A":
				n, _ := strconv.Atoi(m[1])
				row = max(row-n, 0)
			}
			i += len(m[0])
			continue
		}
		r := []rune(out[i:])[0]
		i += len(string(r))
		switch r {
		case '\r':
			col = 0
		case '\n':
			row, col = row+1, 0
			if row == len(lines) {
				lines = append(lines, nil)
			}
		default:
			for len(lines[row]) <= col {
				lines[row] = append(lines[row], ' ')
			}
			lines[row][col] = r
			col++
		}
	}
	s := make([]string, len(lines))
	for i, l := range lines {
		s[i] = string(l)
	}
	return strings.Join(s, "\n")
}

var spinLineRe = regexp.MustCompile(`(?m)^[|/\\-] (.*) \(\d+s\)$`)

// spinningUpdate runs one `fugaro update` on a terminal that draws, calling
// probe with the screen at every bucket the run opens.
func spinningUpdate(t *testing.T, probe func(screen string)) string {
	t.Helper()
	newConvergeRig(t, v7Node())
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	oldTerm := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	out := &lockedBuf{}
	sample := func() {
		if probe != nil {
			probe(termText(out.String()))
		}
	}
	oldRec, oldShared := openRecordBucket, sharedBucketOpener
	openRecordBucket = func(ctx context.Context, u string) (*blobx.Bucket, error) { sample(); return oldRec(ctx, u) }
	sharedBucketOpener = func(ctx context.Context, u string) (*blobx.Bucket, error) { sample(); return oldShared(ctx, u) }
	t.Cleanup(func() { writerIsTerminal, openRecordBucket, sharedBucketOpener = oldTerm, oldRec, oldShared })

	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader("aurora\n"))
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"update"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("update: %v\n%s", err, termText(out.String()))
	}
	return out.String()
}

// TestUpdateAlwaysHasAStepBeforeTheFirstStage: every cloud read between the
// reporter's opening and the first stage is made under a line in flight.
func TestUpdateAlwaysHasAStepBeforeTheFirstStage(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	done := false
	raw := spinningUpdate(t, func(screen string) {
		mu.Lock()
		defer mu.Unlock()
		m := spinLineRe.FindStringSubmatch(screen)
		label := ""
		if m != nil {
			label = m[1]
		}
		// The window opens with the first line and closes with the first
		// stage's own step, which is neither of the early lines.
		if done || (len(seen) == 0 && label == "") {
			return
		}
		if label != "" && !strings.HasPrefix(label, "Reading") && !strings.HasPrefix(label, "Checking") {
			done = true
			return
		}
		seen = append(seen, label)
	})
	for _, l := range seen {
		if l == "" {
			t.Fatalf("a read with no step in flight before the first stage: %q", seen)
		}
	}
	at := 0
	for _, want := range []string{"Reading the installation", "Checking for runs in flight", "Reading the installation", "Checking: "} {
		i := strings.Index(raw[at:], want)
		if i < 0 {
			t.Fatalf("%q is not drawn in order:\n%s", want, raw)
		}
		at += i + len(want)
	}
	if len(seen) == 0 {
		t.Fatal("no read was sampled under a line")
	}
}

func TestUpdateEarlyLinesLeaveNothing(t *testing.T) {
	screen := termText(spinningUpdate(t, nil))
	for _, gone := range []string{"Reading the installation", "Checking: ", "Reading repositories"} {
		if strings.Contains(screen, gone) {
			t.Errorf("the final screen still shows %q:\n%s", gone, screen)
		}
	}
}

func progressEngine(door string) (*initEngine, *lockedBuf) {
	out := &lockedBuf{}
	rep := report.New(report.Options{Out: out, IsTerminal: func(io.Writer) bool { return true },
		Getenv: func(string) string { return "" }})
	return &initEngine{r: &initRun{o: &initOptions{door: door}, rep: rep}, lc: &localcfg.Config{}}, out
}

func TestOtherDoorsDrawNoEarlyLineAndNoCount(t *testing.T) {
	for _, door := range []string{"setup", "apply", reposAddDoorName} {
		e, out := progressEngine(door)
		e.openEarly()
		e.readingRepos(1, 3)
		e.showEarly("Building images")()
		e.readingDone()
		if got := out.String(); got != "" {
			t.Errorf("%s drew %q", door, got)
		}
		if e.options().OnChecking != nil {
			t.Errorf("%s asks for the Checking lines", door)
		}
	}
}

// TestReadingCountReplacesTheEarlyLine: the count takes the early line's place
// and gives it back, and where none is open draws a step of its own.
func TestReadingCountReplacesTheEarlyLine(t *testing.T) {
	e, out := progressEngine(updateDoor.name)
	line := func() string {
		var labels []string
		for _, m := range spinLineRe.FindAllStringSubmatch(termText(out.String()), -1) {
			labels = append(labels, m[1])
		}
		return strings.Join(labels, "; ")
	}
	want := func(s string) {
		t.Helper()
		// A step's text changes at the next redraw, which a second step forces.
		e.r.rep.Step("").Abandon()
		if got := line(); got != s {
			t.Errorf("in flight %q, want %q", got, s)
		}
	}
	e.openEarly()
	e.readingRepos(1, 3)
	want("Reading repositories 1/3")
	e.readingRepos(3, 3)
	want("Reading the installation")
	restore := e.showEarly("Building images")
	want("Building images")
	restore()
	want("Reading the installation")
	e.endEarly()
	e.readingRepos(1, 2)
	want("Reading repositories 1/2")
	e.readingDone()
	want("")
}
