package cli

//fugaro:labels settings

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func settingsLinesFixture(t *testing.T, doc string) (path string, lc *localcfg.Config) {
	t.Helper()
	settingsWriteHome(t)
	path = filepath.Join(t.TempDir(), "doc.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cfg, err := settingsSelection()
	if err != nil {
		t.Fatal(err)
	}
	return path, cfg
}

func settingsLinesWrite(t *testing.T, path string, lc *localcfg.Config, e settingsEdit) string {
	t.Helper()
	cmd := NewRootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	e.Path, e.What, e.Command = path, "write a", "fugaro settings set a 2"
	if err := applySettingsEdit(cmd, lc, e); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String()
}

func TestSettingsWriteCollectsDetails(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	var details []string
	got := settingsLinesWrite(t, path, lc, settingsEdit{Old: []byte("a: 1\n"), New: []byte("a: 2\n"), Collect: &details})
	if lines := strings.Split(strings.TrimSpace(got), "\n"); len(lines) != 2 || lines[0] != "write a" {
		t.Errorf("the screen is not the sentence and the saved line:\n%s", got)
	}
	if !strings.Contains(got, "saved") || !strings.Contains(got, path) {
		t.Errorf("no saved line naming the file:\n%s", got)
	}
	for _, bare := range []string{"+ a: 2", "wrote ", "backup at"} {
		if strings.Contains(got, bare) {
			t.Errorf("the screen carries %q:\n%s", bare, got)
		}
	}
	all := strings.Join(details, "")
	for _, want := range []string{path + "\n", "+ a: 2", "wrote " + path + " (backup at "} {
		if !strings.Contains(all, want) {
			t.Errorf("the collector lacks %q:\n%s", want, all)
		}
	}
	if readFileString(t, path) != "a: 2\n" {
		t.Error("the write did not land")
	}
}

func TestSettingsWriteSavedLineShowsTheHomeAsATilde(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	home := filepath.Dir(path)
	t.Setenv("HOME", home)
	var details []string
	got := settingsLinesWrite(t, path, lc, settingsEdit{Old: []byte("a: 1\n"), New: []byte("a: 2\n"), Collect: &details})
	if !strings.Contains(got, "saved      ~/doc.yaml") || strings.Contains(got, home) {
		t.Errorf("the saved line does not use ~:\n%s", got)
	}
}

func TestSettingsWriteKeepsTheWideningDiff(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	var details []string
	got := settingsLinesWrite(t, path, lc, settingsEdit{
		Old: []byte("a: 1\n"), New: []byte("a: 2\n"), Collect: &details,
		Typed: true, TypedWhy: "this widens a",
	})
	for _, want := range []string{"+ a: 2", "this widens a", "saved"} {
		if !strings.Contains(got, want) {
			t.Errorf("a widening's screen lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(strings.Join(details, ""), "+ a: 2") {
		t.Errorf("the diff is on screen and in the collector both: %q", details)
	}
}

func TestSettingsWriteKeepsTheDiffForMoreKeys(t *testing.T) {
	for _, tc := range []struct{ name, old, new string }{
		{"two keys", "a: 1\nb: 1\n", "a: 2\nb: 2\n"},
		{"two keys added", "a: 1\n", "a: 1\nb: 2\nc: 3\n"},
		{"a removal", "a: 1\nb: 1\n", "a: 1\n"},
		{"a nested removal", "x:\n  a: 1\n  b: 1\n", "x:\n  a: 1\n"},
		{"an unparsable document", "a: [\n", "a: 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, lc := settingsLinesFixture(t, tc.old)
			var details []string
			got := settingsLinesWrite(t, path, lc, settingsEdit{Old: []byte(tc.old), New: []byte(tc.new), Collect: &details})
			if !strings.Contains(got, "\n  - ") && !strings.Contains(got, "\n  + ") {
				t.Errorf("the screen has no diff:\n%s", got)
			}
			if strings.Contains(strings.Join(details, ""), "\n  - ") || strings.Contains(strings.Join(details, ""), "\n  + ") {
				t.Errorf("the diff is in the collector too: %q", details)
			}
		})
	}
}

func TestSettingsWriteOneKeyHidesTheDiff(t *testing.T) {
	for _, tc := range []struct{ name, old, new string }{
		{"nested change", "x:\n  a: 1\n  b: 1\n", "x:\n  a: 1\n  b: 2\n"},
		{"one key added", "a: 1\n", "a: 1\nb: 2\n"},
		{"a list grown", "l:\n  - x\n", "l:\n  - x\n  - y\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, lc := settingsLinesFixture(t, tc.old)
			var details []string
			got := settingsLinesWrite(t, path, lc, settingsEdit{Old: []byte(tc.old), New: []byte(tc.new), Collect: &details})
			if strings.Contains(got, "\n  + ") || strings.Contains(got, "\n  - ") {
				t.Errorf("a one-key edit shows its diff:\n%s", got)
			}
		})
	}
}

func TestSettingsWriteSavedLineObeysNoColor(t *testing.T) {
	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = old })
	for _, tc := range []struct {
		name, noColor string
		colour        bool
	}{{"a terminal", "", true}, {"NO_COLOR", "1", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			path, lc := settingsLinesFixture(t, "a: 1\n")
			var details []string
			got := settingsLinesWrite(t, path, lc, settingsEdit{Old: []byte("a: 1\n"), New: []byte("a: 2\n"), Collect: &details})
			if strings.Contains(got, "\x1b") != tc.colour {
				t.Errorf("colour escapes = %v, want %v: %q", !tc.colour, tc.colour, got)
			}
			if !strings.Contains(got, "saved") {
				t.Errorf("no saved line:\n%s", got)
			}
		})
	}
}

func TestSettingsWriteWithoutCollectorIsUnchanged(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	got := settingsLinesWrite(t, path, lc, settingsEdit{Old: []byte("a: 1\n"), New: []byte("a: 2\n")})
	for _, want := range []string{path + "\n  + a: 2\n", "write a\n", "wrote " + path + " (backup at "} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "saved") {
		t.Errorf("a saved line without a collector:\n%s", got)
	}
}

func TestSettingsWriteRefusalPrintsAsToday(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	t.Setenv("CLAUDECODE", "1")
	terminal(t, false)
	cmd := NewRootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	var details []string
	err := applySettingsEdit(cmd, lc, settingsEdit{
		Path: path, Old: []byte("a: 1\n"), New: []byte("a: 2\n"), What: "write a",
		Typed: true, Collect: &details,
	})
	if err == nil {
		t.Fatal("the agent session was not refused")
	}
	if !strings.Contains(out.String(), path+"\n  + a: 2") || len(details) != 0 {
		t.Errorf("a refusal does not print its path and diff:\n%s\n%q", out.String(), details)
	}
}

func TestSettingsWriteKeepsTheDiffForWhatThePersonReadsFirst(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit settingsEdit
	}{
		{"an agent refusal's class", settingsEdit{AgentRefusal: "raises a ceiling", AgentWrite: true}},
		{"--ask", settingsEdit{Ask: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, lc := settingsLinesFixture(t, "a: 1\n")
			var details []string
			e := tc.edit
			e.Old, e.New, e.Collect = []byte("a: 1\n"), []byte("a: 2\n"), &details
			got := settingsLinesWrite(t, path, lc, e)
			if !strings.Contains(got, "  + a: 2") {
				t.Errorf("the diff is not on screen:\n%s", got)
			}
		})
	}
}

func TestSettingsWriteGateStandingInStillPrintsTheSentence(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	terminal(t, true)
	var details []string
	got := settingsLinesWrite(t, path, lc, settingsEdit{
		Old: []byte("a: 1\n"), New: []byte("a: 2\n"), Collect: &details,
		Managed: initflow.Managed{Managed: true, Admitted: true},
	})
	if !strings.Contains(got, "write a\n") || !strings.Contains(got, "saved") {
		t.Errorf("the screen lacks the sentence or the saved line:\n%s", got)
	}
}

func TestSettingsWriteFailureAfterCollectingPrintsTheDetails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(path string)
		want  string
	}{
		{"the file moved", func(p string) { _ = os.WriteFile(p, []byte("a: 9\n"), 0o600) }, "changed since it was read"},
		{"the file is gone", func(p string) { _ = os.Remove(p) }, "re-reading"},
		{"no backup possible", func(p string) {
			_ = os.Chmod(filepath.Dir(p), 0o500)
		}, "backing up"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, lc := settingsLinesFixture(t, "a: 1\n")
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o700) })
			tc.setup(path)
			if tc.want == "backing up" && os.Geteuid() == 0 {
				t.Skip("root writes anywhere")
			}
			cmd := NewRootCmd()
			var out strings.Builder
			cmd.SetOut(&out)
			var details []string
			err := applySettingsEdit(cmd, lc, settingsEdit{
				Path: path, Old: []byte("a: 1\n"), New: []byte("a: 2\n"), What: "write a", Collect: &details,
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if !strings.Contains(out.String(), path+"\n  + a: 2") {
				t.Errorf("the failure does not print the path and diff first:\n%s", out.String())
			}
		})
	}
}

func TestSettingsWriteDetailsPrintHelper(t *testing.T) {
	var out strings.Builder
	printSettingsDetails(&out, []string{"p\n", "  + a\n"})
	if out.String() != "p\n  + a\n" {
		t.Errorf("got %q", out.String())
	}
}
