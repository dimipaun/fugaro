package cli

//fugaro:labels accounts

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// accountsAfterWriteRun runs one accounts write with the hook stubbed and
// returns what the command printed and what it handed the hook.
func accountsAfterWriteRun(t *testing.T, args ...string) (screen string, handed []afterWriteChange, err error) {
	t.Helper()
	old := runAfterWrite
	t.Cleanup(func() { runAfterWrite = old })
	runAfterWrite = func(_ context.Context, _ *cobra.Command, c afterWriteChange) error {
		handed = append(handed, c)
		return nil
	}
	screen, _, err = execute(t, args...)
	return screen, handed, err
}

func accountsAfterWriteTwoLines(t *testing.T, screen string, handed []afterWriteChange, value, path string) {
	t.Helper()
	if len(handed) != 1 {
		t.Fatalf("the hook ran %d time(s), want once", len(handed))
	}
	lines := strings.Split(strings.TrimSpace(screen), "\n")
	if len(lines) != 2 {
		t.Fatalf("the screen is %d lines, want the sentence and the saved line:\n%s", len(lines), screen)
	}
	if !strings.Contains(lines[0], value) {
		t.Errorf("the sentence does not name the new value %q:\n%s", value, lines[0])
	}
	if !strings.Contains(lines[1], "saved") {
		t.Errorf("the second line is not the saved line:\n%s", lines[1])
	}
	for _, bare := range []string{"+ ", "wrote ", "backup at"} {
		if strings.Contains(screen, bare) {
			t.Errorf("the screen carries %q:\n%s", bare, screen)
		}
	}
	d := handed[0].Details
	for _, want := range []string{path + "\n", "+ ", "wrote " + path + " (backup at "} {
		if !strings.Contains(d, want) {
			t.Errorf("the details handed to the hook lack %q:\n%s", want, d)
		}
	}
}

func TestAccountsPoolAfterWriteIsTwoLines(t *testing.T) {
	path := accountsPoolOwnerHome(t)
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "pool", "add", "--shared", "claude", "--owner", "owner@example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	accountsAfterWriteTwoLines(t, screen, handed, "pools.claude.members = [", path)
}

func TestAccountsCascadeAfterWriteIsTwoLines(t *testing.T) {
	path := accountsCascadeHome(t)
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "cascade", "set", "--backoff-cap", "1h")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	accountsAfterWriteTwoLines(t, screen, handed, "= 1h", path)
}

// A removal keeps its diff on screen (more than the one-key change), and the
// sentence still names the key it removes.
func TestAccountsCraftRmAfterWriteKeepsTheRemovalDiff(t *testing.T) {
	path := accountsCraftHome(t, "")
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "craft", "rm", "coder")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if len(handed) != 1 {
		t.Fatalf("the hook ran %d time(s), want once", len(handed))
	}
	if !strings.Contains(screen, "remove crafts.coder") || !strings.Contains(screen, "- ") || !strings.Contains(screen, "saved") {
		t.Errorf("the screen lacks the sentence, the removal diff or the saved line:\n%s", screen)
	}
	if strings.Contains(screen, "backup at") {
		t.Errorf("the screen carries the backup line:\n%s", screen)
	}
	d := handed[0].Details
	if !strings.Contains(d, "wrote "+path+" (backup at ") || strings.Contains(d, "- ") {
		t.Errorf("the details should hold the wrote line and not a second copy of the diff:\n%s", d)
	}
}

// A widening is the owner's own step and keeps its diff and its value on screen.
func TestAccountsCascadeWideningKeepsItsDiff(t *testing.T) {
	accountsCascadeHome(t)
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "cascade", "set", "--concurrency-per-token", "0")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	for _, want := range []string{"+   concurrency_per_token: 0", "concurrency_per_token = 0", "saved"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the screen lacks %q:\n%s", want, screen)
		}
	}
	if len(handed) != 1 || strings.Contains(handed[0].Details, "+ ") {
		t.Errorf("the diff is on screen, so the hook is not handed a second copy: %+v", handed)
	}
}

// A write that fails after the lines were collected has printed them already,
// so the command prints nothing again and never reaches the hook.
func TestAccountsPoolFailedWriteDoesNotPrintTheDetailsTwice(t *testing.T) {
	path := accountsPoolOwnerHome(t)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "pool", "add", "--shared", "claude", "--owner", "owner@example.com")
	if err == nil {
		t.Fatal("the write into a read-only directory succeeded")
	}
	if len(handed) != 0 {
		t.Errorf("the hook ran after a failed write: %+v", handed)
	}
	if got := strings.Count(screen, path+"\n"); got != 1 {
		t.Errorf("the path line printed %d times, want once:\n%s", got, screen)
	}
	if got := strings.Count(screen, "owner@example.com\n"); got != 2 {
		t.Errorf("the diff and the sentence should each print once:\n%s", screen)
	}
}

func TestAccountsPoolAddWithAMemberAfterWriteIsTwoLines(t *testing.T) {
	path := accountsPoolOwnerHome(t)
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "pool", "add", "--shared", "fresh", "oauth-one", "--owner", "owner@example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	accountsAfterWriteTwoLines(t, screen, handed, "pools.fresh.members = [oauth-one", path)
}

// The publish after the write takes the pool off the node, so the sentence must
// not say the node keeps serving it.
func TestAccountsPoolRmSaysThePublishTakesItOffTheNode(t *testing.T) {
	accountsPoolOwnerHome(t)
	screen, handed, err := accountsAfterWriteRun(t, "accounts", "pool", "rm", "claude", "--shared")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if len(handed) != 1 {
		t.Fatalf("the hook ran %d time(s), want once", len(handed))
	}
	if !strings.Contains(screen, "so the publish takes it off the node") || strings.Contains(screen, "goes on serving") {
		t.Errorf("the sentence misstates what happens to the node:\n%s", screen)
	}
}
