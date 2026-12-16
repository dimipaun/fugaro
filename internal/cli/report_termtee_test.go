package cli

//fugaro:labels report

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/creack/pty"
)

func TestTermTeeWritesBoth(t *testing.T) {
	var out, sink bytes.Buffer
	tee := newTermTee(&out, &sink)
	if _, err := tee.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hello" || sink.String() != "hello" {
		t.Fatalf("out %q sink %q", out.String(), sink.String())
	}
}

func TestOutputFileSeesThroughTheTee(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "o")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for name, w := range map[string]*termTee{"one": newTermTee(f, &bytes.Buffer{}), "nested": newTermTee(newTermTee(f, &bytes.Buffer{}), &bytes.Buffer{})} {
		if got, ok := outputFile(w); !ok || got != f {
			t.Errorf("%s: got %v %v", name, got, ok)
		}
	}
	if got, ok := outputFile(f); !ok || got != f {
		t.Errorf("bare file: %v %v", got, ok)
	}
	if _, ok := outputFile(newTermTee(&bytes.Buffer{}, &bytes.Buffer{})); ok {
		t.Error("a buffer behind the tee is not a file")
	}
}

func TestWriterIsTerminalThroughTheTee(t *testing.T) {
	master, tty, err := pty.Open()
	if err != nil {
		t.Skip("no pseudo-terminal:", err)
	}
	defer master.Close()
	defer tty.Close()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()
	tee := func(w *os.File) *termTee { return newTermTee(w, &bytes.Buffer{}) }
	checks := map[string]func(w *termTee) bool{
		"writerIsTerminal": func(w *termTee) bool { return writerIsTerminal(w) },
		"realTerminal":     func(w *termTee) bool { return realTerminal(w) },
		"isTTY":            func(w *termTee) bool { return isTTY(w) },
	}
	for name, check := range checks {
		if !check(tee(tty)) {
			t.Errorf("%s: a terminal behind the tee must be a terminal", name)
		}
		if check(tee(pw)) {
			t.Errorf("%s: a pipe behind the tee must not be a terminal", name)
		}
	}
	if writerIsTerminal(newTermTee(&bytes.Buffer{}, &bytes.Buffer{})) {
		t.Error("a buffer behind the tee is not a terminal")
	}
	// Some platforms answer a size query for a pseudo-terminal with 0: skip only the width pins there.
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 97}); err != nil || terminalWidth(tty) != 97 {
		return
	}
	if got := terminalWidth(tee(tty)); got != 97 {
		t.Errorf("terminalWidth through the tee = %d, want 97", got)
	}
	if got := pairTerminalColumns(tee(tty)); got != 97 {
		t.Errorf("pairTerminalColumns through the tee = %d, want 97", got)
	}
}

type shortWriter struct{ n int }

func (s shortWriter) Write(p []byte) (int, error) { return s.n, errors.New("short") }

type failingSink struct{}

func (failingSink) Write([]byte) (int, error) { return 0, errors.New("x") }

func TestTermTeeWriteSemantics(t *testing.T) {
	var out bytes.Buffer
	p := []byte("hello")
	if n, err := newTermTee(&out, failingSink{}).Write(p); n != len(p) || err != nil {
		t.Fatalf("a failing sink changed the result: %d %v", n, err)
	}
	var sink bytes.Buffer
	n, err := newTermTee(shortWriter{n: 2}, &sink).Write(p)
	if n != 2 || err == nil || err.Error() != "short" {
		t.Fatalf("w's result not returned: %d %v", n, err)
	}
	if sink.String() != "he" {
		t.Fatalf("sink got %q, want only what w took", sink.String())
	}
}
