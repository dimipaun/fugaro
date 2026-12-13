package cli

//fugaro:labels settings,workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The two writers that reach a workflow's commands (T5 of docs/command-lists,
// R5): `settings set` and `workflow add --set`. What they write is the list a
// version-2 file reads and the string a version-1 file reads, and the read
// prints a version-2 command as the JSON array `settings set` takes back.

// commandListRepoYAML is settingsRepoYAML's file at version 2: the same
// smallest file config.Resolve accepts, with its two commands written as the
// lists R3 requires of a version-2 file.
func commandListRepoYAML(extra string) string {
	return `version: 2
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      test:
        - go test ./...
      build:
        - go build ./...
` + extra
}

// commandListRepoCheckout is a version-2 checkout the read finds as well as the
// write: settingsWriteCheckout's file, recorded as this machine's checkout of
// owner/repo-a, so the row a write produced can be read back. It returns the
// path of the file the write lands in.
func commandListRepoCheckout(t *testing.T, yaml string) string {
	t.Helper()
	path := settingsWriteCheckout(t, yaml)
	if err := localcfg.RecordCheckout(os.Getenv, "aurora",
		localcfg.CheckoutIdentity{Provider: "github", Repo: "owner/repo-a"},
		filepath.Dir(path), time.Now(), checkoutTempRoots()); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestSettingsSetCommandV2WritesList is T5's red step: a version-2 command is
// written as the list R2 gives it, because the scalar this path wrote before is
// the one shape the file can no longer be read back as.
func TestSettingsSetCommandV2WritesList(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, commandListRepoYAML(""))
	out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", "make test",
		"--layer", "repo", "--executable-changes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const want = "      test:\n        - make test\n"
	if got := readFileString(t, path); !strings.Contains(got, want) {
		t.Errorf("the write is not the one-item list a version-2 command is:\n%s", got)
	}
}

// TestSettingsSetCommandV1WritesString is the other half of the version rule:
// a version-1 file takes the string it always did, so a repository that has not
// moved to version 2 reads back exactly as before.
func TestSettingsSetCommandV1WritesString(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", "make test",
		"--layer", "repo", "--executable-changes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const want = "      test: make test\n"
	if got := readFileString(t, path); !strings.Contains(got, want) {
		t.Errorf("a version-1 file did not take the string it always did:\n%s", got)
	}
}

// TestSettingsCommandJSONArrayRoundTrip is R5's read half: a version-2 command
// prints as the JSON array of its lines, so the value a caller copies out of
// `settings --json` and sets again is the list it came from — byte for byte the
// file it was read from.
func TestSettingsCommandJSONArrayRoundTrip(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, commandListRepoYAML(""))
	if out, _, err := execute(t, "settings", "set", "workflows.web.commands.test",
		`["go test ./...", "go vet ./..."]`, "--layer", "repo", "--executable-changes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	doc := readSettingsJSON(t, "workflows.*.commands.test", "--repo", "owner/repo-a")
	row := rowOf(t, doc, "workflows.*.commands.test", "repo:owner/repo-a")
	const want = `["go test ./...","go vet ./..."]`
	if row.Value == nil || *row.Value != want {
		t.Fatalf("the read prints %q, want %q: the JSON array settings set takes back", deref(row.Value), want)
	}
	before := readFileString(t, path)
	if out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", *row.Value,
		"--layer", "repo", "--executable-changes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("the round trip changed the file:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestSettingsCommandBracketTextIsPlain is the case R5 names: text that does not
// parse as a JSON array of strings is a plain value, so `[ -f x ] && make` — a
// shell test a person means as the command it is — is one item and not a list.
func TestSettingsCommandBracketTextIsPlain(t *testing.T) {
	settingsWriteHome(t)
	commandListRepoCheckout(t, commandListRepoYAML(""))
	const value = "[ -f x ] && make"
	if out, _, err := execute(t, "settings", "set", "workflows.web.commands.lint", value,
		"--layer", "repo", "--executable-changes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	doc := readSettingsJSON(t, "workflows.*.commands.lint", "--repo", "owner/repo-a")
	row := rowOf(t, doc, "workflows.*.commands.lint", "repo:owner/repo-a")
	const want = `["[ -f x ] && make"]`
	if row.Value == nil || *row.Value != want {
		t.Fatalf("the read prints %q, want %q: the bracket text is one command and not a JSON array", deref(row.Value), want)
	}
}

// commandListOtherKeysYAML is commandListRepoYAML with the two keys of a
// commands: block R2 leaves as they were written too: reports is a list of globs
// and rerun_failed a block, in a version-2 file exactly as in a version-1 one.
func commandListOtherKeysYAML() string {
	return `version: 2
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      build:
        - go build ./...
      test:
        - go test ./...
      reports:
        - artifacts/*.xml
      rerun_failed: { command: go test ./..., each: "{id}" }
`
}

// TestSettingsCommandOtherKeysReadAsText is the block's other two keys: rerun_failed
// and reports are not commands, so a version-2 file's read prints them as the text
// they always were and never as the JSON array a command's lines are. A read that
// answered "is this a command key" from settings set's allowlist rather than from
// the six names printed `[]` for both rows.
func TestSettingsCommandOtherKeysReadAsText(t *testing.T) {
	settingsWriteHome(t)
	commandListRepoCheckout(t, commandListOtherKeysYAML())
	doc := readSettingsJSON(t, "workflows.*.commands.reports", "--repo", "owner/repo-a")
	row := rowOf(t, doc, "workflows.*.commands.reports", "repo:owner/repo-a")
	const wantReports = "artifacts/*.xml"
	if row.Value == nil || *row.Value != wantReports {
		t.Errorf("the reports row prints %q, want %q: reports is not a command", deref(row.Value), wantReports)
	}
	doc = readSettingsJSON(t, "workflows.*.commands.rerun_failed", "--repo", "owner/repo-a")
	row = rowOf(t, doc, "workflows.*.commands.rerun_failed", "repo:owner/repo-a")
	var items []string
	if row.Value == nil || json.Unmarshal([]byte(*row.Value), &items) == nil {
		t.Errorf("the rerun_failed row prints %q: the block it is, not a command's array", deref(row.Value))
	}
}

// TestWorkflowSetCommandV2WritesList is the other writer: `workflow add --set`
// writes a command as a one-item list in a version-2 file, and as the string it
// always wrote in a version-1 one.
func TestWorkflowSetCommandV2WritesList(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, commandListRepoYAML(""))
	out, _, err := execute(t, "workflow", "add", "docs",
		"--set", "commands.build=make docs",
		"--set", "commands.test=make test",
		"--executable-changes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const want = "  docs:\n    commands:\n      build:\n        - make docs\n      test:\n        - make test\n"
	if got := readFileString(t, path); !strings.Contains(got, want) {
		t.Errorf("workflow add does not write each command as a one-item list:\n%s", got)
	}
}

// TestExecutableChangesSeesAComma pins the gate on the decoded values: a list
// re-split at a comma joins to the same text, and each item runs as its own line.
func TestExecutableChangesSeesAComma(t *testing.T) {
	block := func(items ...string) []byte {
		s := "workflows:\n  web:\n    commands:\n      test:\n"
		for _, i := range items {
			s += "        - " + i + "\n"
		}
		s += "    image:\n      setup:\n"
		for _, i := range items {
			s += "        - " + i + "\n"
		}
		s += "      apt:\n"
		for _, i := range items {
			s += "        - " + i + "\n"
		}
		return []byte(s)
	}
	joined, split := block(`"echo x,touch pwned"`), block(`"echo x"`, `"touch pwned"`)
	got := strings.Join(workflowExecutableChanges("web", joined, split), "\n")
	for _, k := range []string{"commands.test", "image.setup", "image.apt"} {
		if !strings.Contains(got, k) {
			t.Errorf("a comma re-split of %s is not an executable change:\n%s", k, got)
		}
	}
	if got := workflowExecutableChanges("web", split, block(`"echo x"`, `"touch pwned"`)); len(got) != 0 {
		t.Errorf("a no-op rewrite is a change: %v", got)
	}
}

func TestSettingsSetCommaResplitNeedsTheFlag(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, commandListRepoYAML(""))
	if _, _, err := execute(t, "settings", "set", "workflows.web.commands.test", `["echo x,touch pwned"]`,
		"--layer", "repo", "--executable-changes"); err != nil {
		t.Fatal(err)
	}
	const resplit = `["echo x","touch pwned"]`
	if out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", resplit, "--layer", "repo"); err == nil {
		t.Fatalf("a comma re-split was accepted without --executable-changes:\n%s", out)
	}
	if got := readFileString(t, path); strings.Contains(got, "touch pwned\n") && !strings.Contains(got, "echo x,touch pwned") {
		t.Errorf("the refused write landed:\n%s", got)
	}
	if out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", resplit, "--layer", "repo", "--executable-changes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := execute(t, "settings", "set", "workflows.web.commands.test", `["echo x,touch pwned"]`, "--layer", "repo", "--executable-changes"); err == nil {
		t.Error("an agent's session passed --executable-changes")
	}
}
