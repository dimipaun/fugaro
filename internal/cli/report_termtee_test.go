package cli

//fugaro:labels report

import (
	"bytes"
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
		"terminalWidth": func(w *termTee) bool {
			_ = terminalWidth(w)
			return true
		},
	}
	for name, check := range checks {
		if !check(tee(tty)) {
			t.Errorf("%s: a terminal behind the tee must be a terminal", name)
		}
		if name != "terminalWidth" && check(tee(pw)) {
			t.Errorf("%s: a pipe behind the tee must not be a terminal", name)
		}
	}
	if writerIsTerminal(newTermTee(&bytes.Buffer{}, &bytes.Buffer{})) {
		t.Error("a buffer behind the tee is not a terminal")
	}
}
