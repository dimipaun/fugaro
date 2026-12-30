package cli

//fugaro:labels write, models

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// write_output_test.go pins what a one-key write and its publish print (D4569)
// on the real command path: the plan's own lines, counted, so a later change
// that brings the stage table or the diff back fails here and not in a person's
// terminal.

// writeOutputLayer is block style on purpose: a one-edit writer refuses a flow
// collection it cannot splice into.
const writeOutputLayer = `version: 1
project: aurora
gcp_project: proj-1234
defaults:
  git:
    provider: github
  agent:
    model: claude-sonnet-5-5
    models:
      reviewer: claude-opus-5
      background: claude-haiku-4-5
templates:
  svc:
    commands:
      build: sh build.sh
      test: sh test.sh
default_template: svc
`

const writeOutputKey = "layer.defaults.agent.models.vision"

var writeOutputANSI = regexp.MustCompile("\x1b\\[[0-9;]*[mK]")

// writeOutputWorld is a managed fake project whose published layer equals the
// local file, so the one key is the only thing the publish has to say.
func writeOutputWorld(t *testing.T) *layerRig {
	t.Helper()
	r := newLayerRig(t, writeOutputLayer)
	r.managedRuns(t, initProjectName, initProject)
	fakeTerminal(t)
	recordLayer(t, writeOutputLayer, "0")
	return r
}

// writeOutputUse runs `models use vision <id> --layer project` and returns its
// non-blank lines, stdout then stderr, and the error.
func writeOutputUse(t *testing.T) ([]string, error) {
	t.Helper()
	out, errOut, err := execute(t, "models", "use", "vision", "claude-opus-5", "--layer", "project")
	var lines []string
	for _, l := range strings.Split(out+errOut, "\n") {
		// A spinner frame is redrawn over the last by a carriage return: a
		// person reads what is left after the last one.
		if i := strings.LastIndex(l, "\r"); i >= 0 {
			l = l[i+1:]
		}
		if strings.TrimSpace(writeOutputANSI.ReplaceAllString(l, "")) != "" {
			lines = append(lines, l)
		}
	}
	return lines, err
}

// writeOutputTerminal makes the command's writer a terminal for the test, with
// or without colour.
func writeOutputTerminal(t *testing.T, noColor bool) {
	t.Helper()
	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = old })
	if noColor {
		t.Setenv("NO_COLOR", "1")
	} else {
		t.Setenv("NO_COLOR", "")
	}
}

func writeOutputStrip(lines []string) []string {
	var out []string
	for _, l := range lines {
		out = append(out, writeOutputANSI.ReplaceAllString(l, ""))
	}
	return out
}

func TestModelsUseOneKeyIsThreeLines(t *testing.T) {
	check := func(t *testing.T, lines []string) {
		t.Helper()
		if len(lines) != 3 {
			t.Fatalf("a one-key write printed %d lines, want 3:\n%s", len(lines), strings.Join(lines, "\n"))
		}
		layer := localLayerPath(t)
		if lines[0] != "vision → claude-opus-5" ||
			!strings.HasPrefix(lines[1], "  ✔ saved") || !strings.Contains(lines[1], layer) ||
			!strings.HasPrefix(lines[2], "✔ Publishing the repo settings") {
			t.Errorf("the three lines are not What, saved, publish:\n%s", strings.Join(lines, "\n"))
		}
	}
	t.Run("a terminal", func(t *testing.T) {
		writeOutputWorld(t)
		writeOutputTerminal(t, false)
		lines, err := writeOutputUse(t)
		if err != nil {
			t.Fatal(err)
		}
		check(t, writeOutputStrip(lines))
	})
	t.Run("no colour", func(t *testing.T) {
		writeOutputWorld(t)
		writeOutputTerminal(t, true)
		lines, err := writeOutputUse(t)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(lines, "\n"), "\x1b") {
			t.Errorf("NO_COLOR printed escapes:\n%q", lines)
		}
		check(t, lines)
	})
	t.Run("off a terminal", func(t *testing.T) {
		writeOutputWorld(t)
		lines, err := writeOutputUse(t)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(lines, "\n"), "\x1b") {
			t.Errorf("a pipe got escapes:\n%q", lines)
		}
		check(t, lines)
	})
}

// writeOutputFailing is the same world with the runs bucket read-only, so the
// layer publish fails after the write was saved.
func writeOutputFailing(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	r := writeOutputWorld(t)
	dir := filepath.Join(r.runs, "fugaro")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func TestModelsUseFailedPublishHasNoTable(t *testing.T) {
	writeOutputFailing(t)
	lines, err := writeOutputUse(t)
	if err == nil {
		t.Fatalf("the publish did not fail:\n%s", strings.Join(lines, "\n"))
	}
	all := strings.Join(lines, "\n")
	if want := ErrorText(afterWriteNotLive(afterWriteChange{Key: writeOutputKey})); ErrorText(err) != want {
		t.Errorf("the command ends on %q, want %q", ErrorText(err), want)
	}
	if lines[0] != "vision → claude-opus-5" || !strings.HasPrefix(lines[1], "  ✔ saved") {
		t.Errorf("the failure does not open on What and saved:\n%s", all)
	}
	for _, want := range []string{"✖ Publishing the repo settings", "Error: ", "stopped at layer"} {
		if !strings.Contains(all, want) {
			t.Errorf("the failure block lacks %q:\n%s", want, all)
		}
	}
	// Once each: a refusal inside the write that prints its collected lines
	// and then hands them on prints them twice.
	for _, once := range []string{"✔ saved", "✖ Publishing the repo settings", "Error: ", "stopped at layer"} {
		if n := strings.Count(all, once); n != 1 {
			t.Errorf("%q printed %d times, want once:\n%s", once, n, all)
		}
	}
	if len(lines) != 7 {
		t.Errorf("the failure printed %d lines, want 7 (What, saved, failed step, Error, Log, Help, stopped):\n%s", len(lines), all)
	}
	for _, bad := range []string{": result", "will do", "✔ done", "(GCP ", "replacing the repo settings", "note: this rewrites"} {
		if strings.Contains(all, bad) {
			t.Errorf("a failed publish prints the stage table (%q):\n%s", bad, all)
		}
	}
}

func TestWriteOutputLinesAreShort(t *testing.T) {
	// The reporter's own Error and Log lines carry a path the host decides;
	// the hook's lines are the ones this plan owns.
	short := func(t *testing.T, lines []string) {
		t.Helper()
		// The temporary directory's length is the host's, not the line's.
		layer := localLayerPath(t)
		for _, l := range lines {
			l = strings.ReplaceAll(l, layer, "~/aurora.repos.yaml")
			if strings.HasPrefix(l, "Error: ") || strings.HasPrefix(strings.TrimSpace(l), "Log:") {
				continue
			}
			if n := utf8.RuneCountInString(writeOutputANSI.ReplaceAllString(l, "")); n > 140 {
				t.Errorf("a line is %d characters:\n%s", n, l)
			}
		}
	}
	t.Run("success", func(t *testing.T) {
		writeOutputWorld(t)
		writeOutputTerminal(t, false)
		lines, err := writeOutputUse(t)
		if err != nil {
			t.Fatal(err)
		}
		short(t, lines)
	})
	t.Run("failure", func(t *testing.T) {
		writeOutputFailing(t)
		lines, _ := writeOutputUse(t)
		short(t, lines)
		if all := strings.Join(lines, "\n"); strings.Contains(all, "will do") || strings.Contains(all, "✔ done") {
			t.Errorf("the failure prints the stage table:\n%s", all)
		}
		if sentence := ErrorText(afterWriteNotLive(afterWriteChange{Key: writeOutputKey})); utf8.RuneCountInString(sentence) > 140 {
			t.Errorf("the owed sentence is %d characters", utf8.RuneCountInString(sentence))
		}
	})
}

// writeOutputUpdateLayerLines are the lines `fugaro update` printed for its
// layer stage before this plan, from a clean commit before the first task of it
// (acbca4a08b); %s is the local layer file. The update screen around them was
// rewritten by update-output, so these are what is left to hold byte for byte.
var writeOutputUpdateLayerLines = []string{
	"replacing the repo settings (sha256 734eef36067d364e65147ec7cec7307ac16d96941dcc426b8471040a84029490 -> 8b34e583bef6cf56784dfbfd684cb69fe35f8caf92cf941245a8b2b9703587fd):",
	"  + governance: { review_ratio: 20 }",
	"note: this rewrites the published project layer from your local layer file: every repository of the project resolves against it, and so does every run of them",
	"published the project layer of aurora (generation 0, sha256 8b34e583bef6cf56784dfbfd684cb69fe35f8caf92cf941245a8b2b9703587fd) from %s",
	"  acme/sandbox: copied to builds/acme-sandbox-100024cb41873d4e/project-repos.yaml",
}

func TestWriteOutputLeavesUpdateAlone(t *testing.T) {
	r := newLayerRig(t, writeOutputLayer)
	r.managedRuns(t, initProjectName, initProject)
	fakeTerminal(t)
	recordLayer(t, writeOutputLayer+"governance: { review_ratio: 20 }\n", "0")
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	screen := out + errOut
	layer := localLayerPath(t)
	for _, want := range writeOutputUpdateLayerLines {
		want = strings.Replace(want, "%s", layer, 1)
		if !strings.Contains(screen, want+"\n") {
			t.Errorf("the update's screen lost the line %q:\n%s", want, screen)
		}
	}
	for _, not := range []string{"✔ saved", "read it at"} {
		if strings.Contains(screen, not) {
			t.Errorf("the update printed the write's line %q:\n%s", not, screen)
		}
	}
}

// A write that fails after its diff was collected prints the diff once: the
// failure helper prints and empties the collector, and a caller that printed it
// again would show the change twice.
func TestModelsUseFailedWritePrintsItsDetailsOnce(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	writeOutputWorld(t)
	dir := filepath.Dir(localLayerPath(t))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	lines, err := writeOutputUse(t)
	all := strings.Join(lines, "\n")
	if err == nil {
		t.Fatalf("the write did not fail:\n%s", all)
	}
	t.Log("\n" + all)
	if n := strings.Count(all, "+       vision: claude-opus-5"); n != 1 {
		t.Errorf("the diff printed %d times, want once:\n%s", n, all)
	}
	if strings.Contains(all, "✔ saved") || strings.Contains(all, "Publishing") {
		t.Errorf("a refused write prints a saved line or a publish:\n%s", all)
	}
}
