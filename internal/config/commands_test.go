package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// commands_test.go is T1's tests (docs/command-lists/implementation-plan.md):
// fugaro.yaml version 2, where a workflow's command is a list of lines run in
// sequence, stopping at the first failure, and version 1 still reads as one
// string.

// parseV2 is a version-2 repository file with the given workflows: body,
// parsed to its server workflow.
func parseV2(t *testing.T, workflows string) Workflow {
	t.Helper()
	y := "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n" + workflows
	cfg, ps := Parse([]byte(y))
	if len(ps) > 0 {
		t.Fatalf("the version-2 file does not parse: %v", ps)
	}
	return cfg.Workflows["server"]
}

// runJoined runs a joined command the way the runner runs it: /bin/sh -c.
func runJoined(t *testing.T, cmd string) (string, int) {
	t.Helper()
	c := exec.Command("sh", "-c", cmd)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	if err == nil {
		return out.String(), 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.String(), ee.ExitCode()
	}
	t.Fatalf("running the joined command: %v", err)
	return "", 0
}

// TestV1CommandsUnchanged: a version-1 file reads exactly as it always did —
// one string per command, Items reading that string as its one item, and the
// joined text verbatim, so a converted file runs as before (F8, R1).
func TestV1CommandsUnchanged(t *testing.T) {
	cfg, ps := Parse([]byte(minimalYAML))
	if len(ps) > 0 {
		t.Fatalf("the version-1 file does not parse: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Build != "./gradlew assemble" || c.Test != "./gradlew test" {
		t.Errorf("commands = %+v, want the strings the file wrote", c)
	}
	if got := c.Items("build"); !slices.Equal(got, []string{"./gradlew assemble"}) {
		t.Errorf("Items(build) = %q, want the string as its one item", got)
	}
	if got := c.Items("lint"); got != nil {
		t.Errorf("Items(lint) = %q, want nil for a key the file does not write", got)
	}
}

// TestV1ProblemLinesUnchanged: a version-1 file reaches the strict decode as its
// own bytes (F8), so a problem's line is the file's own. A re-marshalled file
// would reorder its keys and move the line.
func TestV1ProblemLinesUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, msg string
	}{
		{"an unknown field", minimalYAML + "    color: blue\n", "field color not found"},
		{"a bad duration", minimalYAML + "    timeouts: { total: soon }\n", "invalid duration"},
	} {
		_, ps := Parse([]byte(tc.yaml))
		if !hasProblem(ps, "", tc.msg, 11) {
			t.Errorf("%s is not reported at its own line 11: %v", tc.name, ps)
		}
	}
}

// TestV2CommandListJoins: a version-2 list joins as R1 says — each item on its
// own line as eval '<item>', with the return check after every item but the
// last — and the items themselves travel for the ./script check (F6, F7).
func TestV2CommandListJoins(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build:\n        - make\n        - make vet\n      test: [make test]\n")
	want := "eval 'make'\n__fugaro_rc=$?; [ \"$__fugaro_rc\" -eq 0 ] || exit \"$__fugaro_rc\"\neval 'make vet'"
	if got := w.Commands.Build; got != want {
		t.Errorf("Build = %q,\nwant %q", got, want)
	}
	if got := w.Commands.Items("build"); !slices.Equal(got, []string{"make", "make vet"}) {
		t.Errorf("Items(build) = %q, want the two items", got)
	}
}

// TestV2OneItemIsVerbatim: a one-item list is its item verbatim, so `x` → `[x]`
// converts with the same meaning and runs exactly as before (R1).
func TestV2OneItemIsVerbatim(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build: [make]\n      test: [make test]\n")
	if got := w.Commands.Build; got != "make" {
		t.Errorf("Build = %q, want the item verbatim", got)
	}
}

// TestV2ListStopsAtFirstFailure: the join runs the items in order and stops at
// the first one that fails (R1).
func TestV2ListStopsAtFirstFailure(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build: [make]\n      test:\n        - echo one\n        - 'false'\n        - echo three\n")
	out, code := runJoined(t, w.Commands.Test)
	if code == 0 {
		t.Errorf("the joined command succeeded, want the second item's failure: %q", out)
	}
	if strings.TrimSpace(out) != "one" {
		t.Errorf("the joined command printed %q, want only the first item's output", out)
	}
}

// TestV2SetEInNonLastItem: an item's own `set -e` is kept, so a failing line
// inside a non-last item stops the run there (R1).
func TestV2SetEInNonLastItem(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build: [make]\n      test:\n        - \"set -e\\nfalse\"\n        - echo after\n")
	out, code := runJoined(t, w.Commands.Test)
	if code == 0 {
		t.Errorf("the joined command succeeded, want the first item's set -e to stop it: %q", out)
	}
	if strings.Contains(out, "after") {
		t.Errorf("the second item ran after the first failed: %q", out)
	}
}

// TestV2ListCarriesShellState: cd, export, functions and set carry across
// items, because each runs in the same shell (R1).
func TestV2ListCarriesShellState(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build: [make]\n      test:\n        - export FUGARO_T1=carried\n        - 'echo \"$FUGARO_T1\"'\n")
	out, code := runJoined(t, w.Commands.Test)
	if code != 0 {
		t.Fatalf("the joined command failed: %q", out)
	}
	if strings.TrimSpace(out) != "carried" {
		t.Errorf("the second item printed %q, want the export the first item set", out)
	}
}

// TestV2UnbalancedQuoteStaysInItsItem: an unbalanced quote fails only its own
// item — the item before it ran, and the shell parsed the script (R1).
func TestV2UnbalancedQuoteStaysInItsItem(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build: [make]\n      test:\n        - echo a\n        - \"echo 'unbalanced\"\n")
	out, code := runJoined(t, w.Commands.Test)
	if code == 0 {
		t.Errorf("the joined command succeeded, want the unbalanced item to fail: %q", out)
	}
	if !strings.Contains(out, "a") {
		t.Errorf("the first item did not run: the unbalanced quote leaked out of its item: %q", out)
	}
}

// TestV2ItemKeepsItsSingleQuote: the shell quote R1 wraps an item in escapes an
// embedded single quote, so an item's own text reaches eval byte for byte and
// its quote does not leak into the item after it. A version of shellQuote
// without the escape makes the whole script an unterminated string, losing both
// items.
func TestV2ItemKeepsItsSingleQuote(t *testing.T) {
	w := parseV2(t, "  server:\n    commands:\n      build: [make]\n      test:\n        - \"echo \\\"it's\\\"\"\n        - echo second\n")
	out, code := runJoined(t, w.Commands.Test)
	if code != 0 {
		t.Fatalf("the joined command failed: %q", out)
	}
	if got := strings.TrimSpace(out); got != "it's\nsecond" {
		t.Errorf("the joined command printed %q, want the item's own quote kept and the item after it run", got)
	}
}

// TestV2StringRefused: a version-2 file refuses a string in the six keys, naming
// the list to write (R3).
func TestV2StringRefused(t *testing.T) {
	y := "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: make\n      test: make test\n"
	_, ps := Parse([]byte(y))
	if !hasProblem(ps, "workflows.server.commands.build", "must be a list of lines", 0) {
		t.Errorf("a version-2 string is not refused: %v", ps)
	}
	if !hasProblem(ps, "workflows.server.commands.test", "write test: [make]", 0) {
		t.Errorf("the refusal does not name the list to write: %v", ps)
	}
}

// TestV2EmptyListClearsTemplateLint: `[]` on lint, fix, render and probe means
// unset, so a version-2 workflow clears a command its template sets (D3954).
func TestV2EmptyListClearsTemplateLint(t *testing.T) {
	const layer = `version: 1
project: acme
gcp_project: acme-fugaro
templates:
  java-service:
    commands: { build: ./gradlew assemble, test: ./gradlew test, lint: ./gradlew check }
`
	l, ps := ParseProjectRepos([]byte(layer), ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("the layer does not parse: %v", ps)
	}
	const repo = `version: 2
project: acme
gcp_project: acme-fugaro
git: { provider: github }
workflows:
  server:
    template: java-service
    commands:
      lint: []
`
	cfg, _, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("the repository does not resolve: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Lint != "" {
		t.Errorf("lint = %q, want the empty list to clear the template's", c.Lint)
	}
	if c.Build != "./gradlew assemble" {
		t.Errorf("build = %q, want the template's value kept", c.Build)
	}
}

// TestV2EmptyBuildAccepted: a workflow may have no build, so an empty list is
// valid and test stays required.
func TestV2EmptyBuildAccepted(t *testing.T) {
	y := "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: []\n      test: [make test]\n"
	cfg, ps := Parse([]byte(y))
	if cfg == nil || len(ps) > 0 {
		t.Errorf("an empty build list is refused: %v", ps)
	}
	y = strings.Replace(y, "test: [make test]", "test: []", 1)
	_, ps = Parse([]byte(y))
	if !hasProblem(ps, "workflows.server.commands.test", "is required", 0) {
		t.Errorf("an empty test list is not refused: %v", ps)
	}
}

// TestTemplateBuildClearedByEmptyList: `build: []` clears a template's build.
func TestTemplateBuildClearedByEmptyList(t *testing.T) {
	const layer = `version: 1
project: acme
gcp_project: acme-fugaro
templates:
  java-service:
    commands: { build: ./gradlew assemble, test: ./gradlew test }
`
	l, ps := ParseProjectRepos([]byte(layer), ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("the layer does not parse: %v", ps)
	}
	const repo = `version: 2
project: acme
gcp_project: acme-fugaro
git: { provider: github }
workflows:
  server:
    template: java-service
    commands:
      build: []
`
	cfg, _, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("the repository does not resolve: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Build != "" || c.Test != "./gradlew test" {
		t.Errorf("build = %q, test = %q, want the build cleared and the test kept", c.Build, c.Test)
	}
}

// TestV2CommandsUnknownKeyRefused: a type with an unmarshaler opts out of
// KnownFields, so the unknown-key refusal is rebuilt by hand and an unknown key
// under commands is still refused (R2).
func TestV2CommandsUnknownKeyRefused(t *testing.T) {
	y := "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: [make]\n      test: [make test]\n      bogus: 1\n"
	cfg, ps := Parse([]byte(y))
	if cfg != nil {
		t.Fatal("a file with an unknown commands key parsed")
	}
	var named bool
	for _, p := range ps {
		if strings.Contains(p.String(), "bogus") {
			named = true
		}
	}
	if !named {
		t.Errorf("the refusal does not name the unknown key: %v", ps)
	}
}

// TestV1ListNamesVersion2: a version-1 file refuses a list in the six keys,
// naming the version that reads it (R3).
func TestV1ListNamesVersion2(t *testing.T) {
	y := "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build: [make]\n      test: [make test]\n"
	_, ps := Parse([]byte(y))
	if !hasProblem(ps, "workflows.server.commands.build", "write version: 2", 0) {
		t.Errorf("a version-1 list is not refused naming version 2: %v", ps)
	}
}

// TestScriptCheckEveryItem: the ./script existence check reads every item of
// build and test, not the joined text's first word (F7).
func TestScriptCheckEveryItem(t *testing.T) {
	root := t.TempDir()
	y := "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      build:\n        - make\n        - ./missing.sh\n      test: [make test]\n"
	cfg, ps := Parse([]byte(y))
	if len(ps) > 0 {
		t.Fatalf("the file does not parse: %v", ps)
	}
	ps = Check(cfg, root)
	if !hasProblem(ps, "workflows.server.commands.build", "./missing.sh", 0) {
		t.Errorf("a later item's ./script is not checked: %v", ps)
	}
	if hasProblem(ps, "workflows.server.commands.build", "make", 0) {
		t.Errorf("the first item, which names no script, is flagged: %v", ps)
	}
	if err := os.WriteFile(filepath.Join(root, "missing.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ps := Check(cfg, root); len(ps) != 0 {
		t.Errorf("the check still complains once the script exists: %v", ps)
	}
}

// Each preflight item runs as its own `sh -c`, so the list is never joined.
func TestPreflightDecodesAsItems(t *testing.T) {
	const wf = "  server:\n    commands:\n      test: [make test]\n"
	w := parseV2(t, wf+"      preflight: [java -version, \"a b\"]\n")
	if want := []string{"java -version", "a b"}; !slices.Equal(w.Commands.Preflight, want) || !slices.Equal(w.Commands.Items("preflight"), want) {
		t.Errorf("Preflight = %q, Items = %q, want %q", w.Commands.Preflight, w.Commands.Items("preflight"), want)
	}
	for _, y := range []string{wf, wf + "      preflight: []\n"} {
		if got := parseV2(t, y).Commands.Preflight; len(got) != 0 {
			t.Errorf("Preflight = %q, want none", got)
		}
	}
}

func TestPreflightNeedsVersion2(t *testing.T) {
	for _, v := range []string{"make", "[make]"} {
		_, ps := Parse([]byte(minimalYAML + "      preflight: " + v + "\n"))
		if !hasProblem(ps, "workflows.server.commands.preflight", "needs version: 2", 0) {
			t.Errorf("preflight: %s at version 1: %v", v, ps)
		}
	}
}

func TestPreflightRefusesBadItems(t *testing.T) {
	for _, v := range []string{"make", `["  "]`} {
		_, ps := Parse([]byte("version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n    commands:\n      test: [make test]\n      preflight: " + v + "\n"))
		if len(ps) == 0 {
			t.Errorf("preflight: %s was accepted", v)
		}
	}
}

// A template's list is replaced by a repository's, so a template may set none.
func TestPreflightRefusedInTemplate(t *testing.T) {
	_, ps := ParseProjectRepos([]byte("version: 2\nproject: aurora\ntemplates:\n  p:\n    commands:\n      test: [make test]\n      preflight: [make]\n"), testAnchor)
	if !hasProblem(ps, "templates.p.commands.preflight", "", 0) {
		t.Errorf("problems = %v, want one at templates.p.commands.preflight", ps)
	}
}

// A config that names no preflight must keep the ConfigSHA256 it had.
func TestConfigHashUnchangedWithoutPreflight(t *testing.T) {
	b, err := json.Marshal(Commands{})
	if err != nil || bytes.Contains(b, []byte("Preflight")) {
		t.Errorf("Commands{} marshals to %s (%v)", b, err)
	}
}
