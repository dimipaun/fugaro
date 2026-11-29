package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
)

// TestClaudeDirTampered: the check before every stage covers the read-only
// claude install a run fetched as it covers the binary an upgrade left (F33).
// The job runs as one non-root user, which can undo the mode and write its own
// tool beside the install — or write over the filled-in binary itself — and
// either of those is what the stage that follows would run.
func TestClaudeDirTampered(t *testing.T) {
	body := []byte("#!/bin/sh\necho claude\n")
	sum := sha256.Sum256(body)
	clean := hex.EncodeToString(sum[:])

	install := func(t *testing.T) (dir, exe string) {
		t.Helper()
		dir = t.TempDir()
		exe = filepath.Join(dir, selfupgrade.ClaudeName)
		if err := os.WriteFile(exe, body, 0o555); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		// The install is read-only, and so is what holds it: the test undoes
		// its own mode so the temp directory can be removed.
		t.Cleanup(func() {
			os.Chmod(dir, 0o755)
			os.Chmod(exe, 0o644)
		})
		return dir, exe
	}
	// writable undoes what the install's own mode holds back, which is what a
	// job's single user does before it writes.
	writable := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(t *testing.T, path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o555); err != nil {
			t.Fatal(err)
		}
	}

	dir, _ := install(t)
	if err := selfupgrade.Check(dir, clean, selfupgrade.ClaudeName); err != nil {
		t.Fatalf("the install the run fetched was refused: %v", err)
	}
	for _, tc := range []struct {
		what   string
		tamper func(t *testing.T, dir, exe string)
	}{
		{"a tool planted beside it", func(t *testing.T, dir, _ string) {
			writable(t, dir)
			write(t, filepath.Join(dir, selfupgrade.BinaryName), []byte("#!/bin/sh\n"))
		}},
		{"the binary written over", func(t *testing.T, _, exe string) {
			writable(t, exe)
			write(t, exe, []byte("#!/bin/sh\necho mine\n"))
		}},
	} {
		dir, exe := install(t)
		tc.tamper(t, dir, exe)
		// The stage's own entry point, so what this reads is the check the
		// next stage runs and not a copy of it. The empty budget ends the
		// run at its first bound after the check, so a check that is gone
		// shows up as a stage that started rather than as a panic.
		r := &run{d: Deps{ClaudeDir: dir, ClaudeSum: clean}, budget: Budget{Now: time.Now}}
		_, _, err := r.stageOnce(context.Background(), "implement", agent.Request{}, stageOpts{})
		if err == nil || !strings.Contains(err.Error(), "the upgraded claude binary changed") {
			t.Fatalf("%s: stageOnce = %v, want the run ended on its claude install", tc.what, err)
		}
		if got := r.failure(); !strings.Contains(got, "the upgraded claude binary changed") {
			t.Fatalf("%s: the run recorded %q", tc.what, got)
		}
	}
}
