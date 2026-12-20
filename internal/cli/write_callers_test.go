package cli

//fugaro:labels secrets

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// writeCallerRun runs a real command with the screen and the error stream on
// one buffer: the after-write hook moves the command's stdout onto stderr.
func writeCallerRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	out := &syncBuf{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(NormalizeArgs(args))
	err := cmd.Execute()
	return out.String(), err
}

func writeCallerLines(screen string) []string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(screen), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func writeCallerNoDetails(t *testing.T, screen string) {
	t.Helper()
	for _, bare := range []string{"wrote ", "\n+ ", "\n- "} {
		if strings.Contains(screen, bare) {
			t.Errorf("the screen carries %q:\n%s", bare, screen)
		}
	}
}

func TestSecretsExpiryAfterWriteIsTwoLines(t *testing.T) {
	secretsClock(t, secretsTestToday)
	t.Run("a key that owes a step", func(t *testing.T) {
		afterWriteFixture(t)
		screen, err := writeCallerRun(t, "secrets", "set", "--rotation-days", "90")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		lines := writeCallerLines(screen)
		if len(lines) < 2 || lines[0] != "secret_rotation_days → 90" || !strings.Contains(lines[1], "saved") {
			t.Errorf("the screen is not the key and value, then the saved line:\n%s", screen)
		}
		writeCallerNoDetails(t, screen)
		if !strings.Contains(afterWriteLogs(t), "wrote ") {
			t.Error("the write's detail lines are in no log")
		}
	})
	t.Run("an API root", func(t *testing.T) {
		afterWriteFixture(t)
		screen, err := writeCallerRun(t, "secrets", "set", "--bitbucket-api-root", "https://bb.example.com")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		if lines := writeCallerLines(screen); lines[0] != "bitbucket_api_roots → add https://bb.example.com" {
			t.Errorf("the first line does not name the root:\n%s", screen)
		}
		writeCallerNoDetails(t, screen)
	})
	t.Run("an API root removal", func(t *testing.T) {
		// Seeded by hand: two commands of one process in one second would
		// share a log name, and the second would print its details.
		r, _ := afterWriteFixture(t)
		r.appendConfig(t, "bitbucket_api_roots:\n  - https://bb.example.com\n  - https://bb2.example.com\n")
		screen, err := writeCallerRun(t, "secrets", "set", "--remove-bitbucket-api-root", "https://bb.example.com")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		if lines := writeCallerLines(screen); lines[0] != "bitbucket_api_roots → remove https://bb.example.com" {
			t.Errorf("the first line does not name the removed root:\n%s", screen)
		}
		writeCallerNoDetails(t, screen)
	})
	t.Run("an expiry", func(t *testing.T) {
		afterWriteFixture(t)
		screen, err := writeCallerRun(t, "secrets", "set", "github-app-key", "--expires", "2027-01-01")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		lines := writeCallerLines(screen)
		if lines[0] != "secret_expires.github-app-key → 2027-01-01" || !strings.Contains(lines[1], "saved") {
			t.Errorf("the screen is not the name and the date, then the saved line:\n%s", screen)
		}
		writeCallerNoDetails(t, screen)
	})
	t.Run("a dry run prints no saved line", func(t *testing.T) {
		afterWriteFixture(t)
		screen, err := writeCallerRun(t, "secrets", "set", "--rotation-days", "30", "--dry-run")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		if strings.Contains(screen, "✔ saved") || strings.Contains(screen, "wrote ") {
			t.Errorf("a dry run reports a write:\n%s", screen)
		}
	})
}

func TestSecretsExpiryHandsTheDetailsToTheHook(t *testing.T) {
	_, path := settingsWriteHome(t)
	secretsClock(t, secretsTestToday)
	var got []afterWriteChange
	old := runAfterWrite
	runAfterWrite = func(_ context.Context, _ *cobra.Command, change afterWriteChange) error {
		got = append(got, change)
		return nil
	}
	t.Cleanup(func() { runAfterWrite = old })
	if _, err := writeCallerRun(t, "secrets", "set", "--rotation-days", "90"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains((got)[0].Details, "wrote "+path) || !strings.Contains((got)[0].Details, "+ secret_rotation_days: 90") {
		t.Errorf("the hook was not handed the write's lines: %+v", got)
	}
}

func TestSecretsExpiryFailedWritePrintsItsLinesOnce(t *testing.T) {
	_, path := settingsWriteHome(t)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	screen, err := writeCallerRun(t, "secrets", "set", "--rotation-days", "90")
	if err == nil {
		t.Skip("the directory stayed writable")
	}
	if n := strings.Count(screen, "+ secret_rotation_days: 90"); n != 1 {
		t.Errorf("the diff is on the screen %d times after a failed write, want once:\n%s", n, screen)
	}
}

func TestBinariesAfterWriteIsTwoLines(t *testing.T) {
	fresh := func(t *testing.T, cap string) {
		r, _ := afterWriteFixture(t)
		r.appendConfig(t, "binaries:\n  allow:\n    - brand/*.png\n  max_bytes: "+cap+"\n")
	}
	t.Run("a lowered cap", func(t *testing.T) {
		fresh(t, "2097152")
		screen, err := writeCallerRun(t, "project", "binaries", "max-bytes", "1048576")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		lines := writeCallerLines(screen)
		if len(lines) < 2 || lines[0] != "binaries.max_bytes → 1048576" || !strings.Contains(lines[1], "saved") {
			t.Errorf("the screen is not the key and value, then the saved line:\n%s", screen)
		}
		writeCallerNoDetails(t, screen)
		if !strings.Contains(afterWriteLogs(t), "wrote ") {
			t.Error("the write's detail lines are in no log")
		}
	})
	t.Run("a raised cap keeps its diff", func(t *testing.T) {
		fresh(t, "1048576")
		screen, err := writeCallerRun(t, "project", "binaries", "max-bytes", "2097152")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		for _, want := range []string{"binaries.max_bytes → 2097152", "+   max_bytes: 2097152", "widens", "saved"} {
			if !strings.Contains(screen, want) {
				t.Errorf("the screen lacks %q:\n%s", want, screen)
			}
		}
		if strings.Contains(screen, "wrote ") {
			t.Errorf("the screen carries the wrote line:\n%s", screen)
		}
	})
	t.Run("an allow keeps its diff", func(t *testing.T) {
		fresh(t, "2097152")
		screen, err := writeCallerRun(t, "project", "binaries", "allow", "assets/*.webp")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		for _, want := range []string{"binaries.allow → add assets/*.webp", "+     - assets/*.webp", "widens", "saved"} {
			if !strings.Contains(screen, want) {
				t.Errorf("the screen lacks %q:\n%s", want, screen)
			}
		}
		if strings.Contains(screen, "wrote ") {
			t.Errorf("the screen carries the wrote line:\n%s", screen)
		}
	})
	t.Run("a deny names the pattern", func(t *testing.T) {
		fresh(t, "2097152")
		screen, err := writeCallerRun(t, "project", "binaries", "deny", "brand/*.png")
		if err != nil {
			t.Fatalf("%v\n%s", err, screen)
		}
		if !strings.Contains(screen, "binaries.allow → remove brand/*.png") {
			t.Errorf("the screen does not name the pattern:\n%s", screen)
		}
	})
}

func TestBinariesFailedWritePrintsItsLinesOnce(t *testing.T) {
	_, path := settingsWriteHomeWith(t, "binaries:\n  allow:\n    - brand/*.png\n  max_bytes: 2097152\n")
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	screen, err := writeCallerRun(t, "project", "binaries", "max-bytes", "1048576")
	if err == nil {
		t.Skip("the directory stayed writable")
	}
	if n := strings.Count(screen, "+   max_bytes: 1048576"); n != 1 {
		t.Errorf("the diff is on the screen %d times after a failed write, want once:\n%s", n, screen)
	}
}
