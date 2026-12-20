package cli

//fugaro:labels report

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fileLog is a report.Sink over a real file, so Discard has one to remove.
type fileLog struct{ f *os.File }

func (l fileLog) Write(p []byte) (int, error) { return l.f.Write(p) }
func (l fileLog) Path() string                { return l.f.Name() }
func (l fileLog) Close() error                { return l.f.Close() }

func newTestSink(t *testing.T) (*invocationSink, *lineFilter, *lineFilter, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "log-*.log")
	if err != nil {
		t.Fatal(err)
	}
	s, out, errw := newInvocationSink(fileLog{f})
	return s, out.(*lineFilter), errw.(*lineFilter), f.Name()
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func shape(parts ...string) string { return strings.Join(parts, "") }

func TestSinkRedactsATokenSplitAcrossWrites(t *testing.T) {
	s, out, _, path := newTestSink(t)
	tok := shape("ghp_", strings.Repeat("A1b2C3d4", 5))
	fmt.Fprint(out, "remote: "+tok[:9])
	fmt.Fprint(out, tok[9:]+" refused\n")
	s.Close()
	got := readLog(t, path)
	if strings.Contains(got, tok[:9]) || !strings.Contains(got, "[REDACTED]") {
		t.Errorf("log = %q: want the token redacted", got)
	}
}

func TestSinkKeepsOutAndErrApart(t *testing.T) {
	s, out, errw, path := newTestSink(t)
	tok := shape("ghp_", strings.Repeat("A1b2C3d4", 5))
	fmt.Fprint(out, "a "+tok[:9])
	fmt.Fprint(errw, "other\n")
	fmt.Fprint(out, tok[9:]+"\n")
	s.Close()
	got := readLog(t, path)
	if strings.Contains(got, tok[:9]) || !strings.Contains(got, "other") {
		t.Errorf("log = %q: want the token redacted and the err line kept", got)
	}
}

func TestSinkDropsAKeyBlock(t *testing.T) {
	s, out, _, path := newTestSink(t)
	fmt.Fprint(out, "before\n"+shape("-----BEGIN ", "RSA PRIVATE KEY-----\n")+"Ym9keQ==\n"+shape("-----END ", "RSA PRIVATE KEY-----\n")+"after\n")
	s.Close()
	if got := readLog(t, path); got != "before\nafter\n" {
		t.Errorf("log = %q", got)
	}
}

func TestSinkUnterminatedKeyBlockStopsAtStreamEnd(t *testing.T) {
	s, out, errw, path := newTestSink(t)
	fmt.Fprint(out, shape("-----BEGIN ", "PRIVATE KEY-----\n")+"Ym9keQ==\nmore")
	fmt.Fprint(errw, "err line\n")
	s.Raw("# exit 1")
	s.Close()
	got := readLog(t, path)
	if strings.Contains(got, "Ym9keQ") || strings.Contains(got, "more") || !strings.Contains(got, "err line\n") || !strings.HasSuffix(got, "# exit 1\n") {
		t.Errorf("log = %q", got)
	}
}

func TestRawLinePassesTheFilter(t *testing.T) {
	s, out, _, path := newTestSink(t)
	tok := shape("ghp_", strings.Repeat("A1b2C3d4", 5))
	fmt.Fprint(out, "tail "+tok)
	s.Raw("# exit 0")
	s.Close()
	got := readLog(t, path)
	if strings.Contains(got, tok) || !strings.HasSuffix(got, "[REDACTED]\n# exit 0\n") {
		t.Errorf("log = %q: want the partial line redacted and flushed before the exit line", got)
	}
}

func TestDiscardRemovesTheFileAndSilencesWrites(t *testing.T) {
	s, out, _, path := newTestSink(t)
	fmt.Fprint(out, "x\n")
	s.Discard()
	fmt.Fprint(out, "y\n")
	s.Raw("# exit 0")
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file still there: %v", err)
	}
}

func TestSinkSurvivesConcurrentStreams(t *testing.T) {
	s, out, errw, path := newTestSink(t)
	var wg sync.WaitGroup
	for _, w := range []*lineFilter{out, errw} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				fmt.Fprint(w, "line\n")
			}
		}()
	}
	wg.Wait()
	s.Close()
	if n := strings.Count(readLog(t, path), "line\n"); n != 400 {
		t.Errorf("lines = %d, want 400", n)
	}
}

func TestSinkCloseFlushesThePartialLine(t *testing.T) {
	s, out, _, path := newTestSink(t)
	fmt.Fprint(out, "no newline")
	s.Close()
	if got := readLog(t, path); got != "no newline\n" {
		t.Errorf("log = %q", got)
	}
}

func TestSinkDropsAConcatenatedSecondKey(t *testing.T) {
	for name, in := range map[string]string{
		"end then begin":  shape("-----END ", "PRIVATE KEY----------BEGIN ", "PRIVATE KEY-----\n") + "Ym9keUI=\n" + shape("-----END ", "PRIVATE KEY-----\n") + "after\n",
		"begin end begin": shape("-----BEGIN ", "PRIVATE KEY-----x-----END ", "PRIVATE KEY----------BEGIN ", "PRIVATE KEY-----\n") + "Ym9keUM=\n" + shape("-----END ", "PRIVATE KEY-----\n") + "after\n",
	} {
		s, out, _, path := newTestSink(t)
		if name == "end then begin" {
			fmt.Fprint(out, shape("-----BEGIN ", "PRIVATE KEY-----\n")+"Ym9keQ==\n")
		}
		fmt.Fprint(out, in)
		s.Close()
		if got := readLog(t, path); got != "after\n" {
			t.Errorf("%s: log = %q", name, got)
		}
	}
}

func TestSinkIgnoresWritesAfterRaw(t *testing.T) {
	s, out, _, path := newTestSink(t)
	s.Raw("# exit 0")
	fmt.Fprint(out, "late\n")
	s.Close()
	if got := readLog(t, path); got != "# exit 0\n" {
		t.Errorf("log = %q", got)
	}
}

func TestSinkDropsAMidLineKeyBegin(t *testing.T) {
	s, out, _, path := newTestSink(t)
	fmt.Fprint(out, "key: "+shape("-----BEGIN ", "PRIVATE KEY-----\n")+"Ym9keQ==\n"+shape("-----END ", "PRIVATE KEY-----\n")+"after\n")
	s.Close()
	if got := readLog(t, path); got != "after\n" {
		t.Errorf("log = %q", got)
	}
}

func TestSinkCutsAnOverlongLine(t *testing.T) {
	s, out, _, path := newTestSink(t)
	tok := shape("ghp_", strings.Repeat("A1b2C3d4", 5))
	pad := strings.Repeat("a", maxLine+10)
	fmt.Fprint(out, pad+" "+tok+"\nafter\n")
	s.Close()
	if got := readLog(t, path); got != cutLine+"\nafter\n" {
		t.Errorf("log = %q", got)
	}
}

func TestSinkCutsInSmallWritesWithoutRescanning(t *testing.T) {
	s, out, _, path := newTestSink(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := []byte("a")
		for range maxLine + 1000 {
			out.Write(b)
		}
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("one-byte writes without a newline are quadratic")
	}
	s.Close()
	if got := readLog(t, path); got != cutLine+"\n" {
		t.Errorf("log = %q", got)
	}
}

func TestSinkDropsAKeyBlockStartingAfterTheCut(t *testing.T) {
	for name, parts := range map[string][2]string{
		"whole": {strings.Repeat("a", maxLine+1) + shape("-----BEGIN ", "PRIVATE KEY-----"), "\nYm9keQ==\n" + shape("-----END ", "PRIVATE KEY-----\n") + "after\n"},
		"split": {strings.Repeat("a", maxLine-1) + shape("-----BEGIN ", "PRIVATE KEY-----")[:7], shape("-----BEGIN ", "PRIVATE KEY-----")[7:] + "\nYm9keQ==\n" + shape("-----END ", "PRIVATE KEY-----\n") + "after\n"},
	} {
		s, out, _, path := newTestSink(t)
		fmt.Fprint(out, parts[0])
		fmt.Fprint(out, parts[1])
		s.Close()
		if got := readLog(t, path); got != cutLine+"\nafter\n" {
			t.Errorf("%s: log = %q", name, got)
		}
	}
}

func TestSinkLogsPlainTextWhileTheScreenKeepsCodes(t *testing.T) {
	s, out, _, path := newTestSink(t)
	var screen strings.Builder
	tee := newTermTee(&screen, out)
	line := "\x1b[33m!\x1b[0m token-signers\x1b[K\n"
	fmt.Fprint(tee, line)
	fmt.Fprint(tee, "50%\r\x1b[K\x1b[1;34m==>\x1b[0m done\r\n")
	fmt.Fprint(tee, "step one\x1b[2A\r\x1b[K\n")
	fmt.Fprint(tee, "spinner\r\x1b[K\n")
	fmt.Fprint(tee, "\x1b[H\x1b[2Jtop\n")
	s.Close()
	if !strings.HasPrefix(screen.String(), line) {
		t.Errorf("screen = %q: want the codes kept", screen.String())
	}
	if got := readLog(t, path); got != "! token-signers\n==> done\n\n\ntop\n" {
		t.Errorf("log = %q: want plain text", got)
	}
}

// A key's BEGIN line a redraw overwrote still drops the block: the log is
// fail-closed on keys whatever the screen last showed.
func TestSinkDropsAKeyWhoseBeginWasRedrawn(t *testing.T) {
	s, out, _, path := newTestSink(t)
	tee := newTermTee(&strings.Builder{}, out)
	fmt.Fprint(tee, "-----BEGIN RSA PRIVATE KEY-----\rprogress\nMIIBOGUSBODY\n-----END RSA PRIVATE KEY-----\nafter\n")
	s.Close()
	got := readLog(t, path)
	if strings.Contains(got, "MIIBOGUSBODY") || !strings.Contains(got, "after") {
		t.Fatalf("log = %q: want the key block dropped and the line after it kept", got)
	}
}
