package cli

//fugaro:labels unplaced

// docs_no_anchor_flag_test.go is U9d of docs/update-from-anywhere: no live
// document names the flag the anchor left behind.
//
// `update --anchor` and `setup --anchor` are gone (U9b, D3345, D3351). The
// `gcp_project:` line a checkout's `fugaro.yaml` needs is written by `fugaro
// project repos add`, run in that checkout, and by no other command (U9a, R8,
// R14). A live document that still sends a reader to the retired flag names a
// command that refuses, so the whole tree is scanned for both spellings and the
// walk must come back empty.
//
// Two classes stay as written (R14). `docs/releases/` records what shipped,
// including the releases that shipped the flag. And a plan directory under
// `docs/` — its spec, reconciliation, implementation-plan, README, audit and
// contract — records what was decided on its own date, and rewriting one to say
// what the tree says now is the edit the repository's dated-record rule forbids.
// The two classes are read as the acceptance names them (the three record file
// names) plus the plan directory that holds them, because the flag's own
// removal is decided in one such directory: docs/update-from-anywhere/ names
// the flag in its README, its plan and its reconciliation, and the two audits
// (docs/config-ownership/audit.md, docs/settings-commands/audit.md) name the
// command that writes `gcp_project` as the flag it was. Stepping over the plan
// directory rather than over its three record files by name is what keeps those
// records as written; the alternative, editing them, is the thing R14's dated
// rule forbids.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// anchorRetired are the spellings the flag was invoked with, both removed by
// U9b. A mention is matched over flattened text (docs_base_test.go's
// flattenDoc), so a command wrapped across a line break counts.
var anchorRetired = []string{"update --anchor", "setup --anchor"}

// anchorRecordFile is the acceptance's record class: each plan's spec,
// reconciliation and implementation-plan, wherever it sits under docs/, plus
// the releases directory the records live in.
var anchorRecordFile = regexp.MustCompile(`^docs/[^/]+/(spec|reconciliation|implementation-plan)\.md$`)

// anchorGuardFiles are the files whose text IS the retired spelling: this
// guard, whose pattern is the phrase it bans (the census's retirementText
// idiom). Its own comment has to spell both flags to say what it retires.
var anchorGuardFiles = map[string]bool{
	"internal/cli/docs_no_anchor_flag_test.go": true,
}

// TestDocsNoAnchorFlagNamed greps the tree for `update --anchor` and
// `setup --anchor` and finds none.
//
// Mutation (verified, run and restored): put `fugaro update --anchor` back into
// docs/how-to/teammates.md → FAIL, naming the file; drop the plan directories
// from anchorRecordExempt → FAIL on docs/update-from-anywhere/README.md, which
// is the record the wide exclusion is for.
func TestDocsNoAnchorFlagNamed(t *testing.T) {
	root := testutil.ModuleRoot()
	planDirs := docsPlanDirs(t, root)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if rel == ".git" {
			return fs.SkipDir
		}
		if censusOutput(rel) || censusVendored(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || anchorRecordExempt(rel, planDirs) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.IndexByte(string(data), 0) >= 0 {
			return nil
		}
		line := flattenDoc(string(data))
		for _, phrase := range anchorRetired {
			if i := strings.Index(line, phrase); i >= 0 {
				t.Errorf("%s names %q: the `gcp_project:` line is written by `fugaro project repos add` alone now, and `update` and `setup` declare no `--anchor` (D3345, D3351). The sentence: …%s…", rel, phrase, anchorSnippet(line, i, len(phrase)))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
}

// docsPlanDirs is every `docs/<dir>/` that holds an implementation-plan.md: a
// plan's own record, which stays as written.
func docsPlanDirs(t *testing.T, root string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "docs"))
	if err != nil {
		t.Fatalf("reading docs/: %v", err)
	}
	dirs := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, "docs", e.Name(), "implementation-plan.md")); err == nil {
			dirs["docs/"+e.Name()] = true
		}
	}
	return dirs
}

// anchorRecordExempt is the two record classes, applied by path: the releases,
// the three record files, the plan directory that holds them, and the guard
// itself.
func anchorRecordExempt(rel string, planDirs map[string]bool) bool {
	if anchorGuardFiles[rel] || strings.HasPrefix(rel, "docs/releases/") || anchorRecordFile.MatchString(rel) {
		return true
	}
	for dir := range planDirs {
		if rel == dir || strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return false
}

// anchorSnippet is the sentence the failure is about, so the message points at
// the text rather than only at the file.
func anchorSnippet(line string, i, n int) string {
	lo, hi := i-160, i+n+160
	if lo < 0 {
		lo = 0
	}
	if hi > len(line) {
		hi = len(line)
	}
	return line[lo:hi]
}

// TestNewReleaseSkillStatesThePinNotice is the acceptance's other half: the
// release skill's line loses its pin sentence ("offered its removal as a diff"),
// which the notice replaces — `doctor` and `update` name a leftover plugin pin,
// with the line to delete (U7a's clause, D3340, R11). U7a pinned that clause in
// CLAUDE.md, the update skill and README.md; this line is the same fact and is
// pinned here.
func TestNewReleaseSkillStatesThePinNotice(t *testing.T) {
	const path = ".claude/skills/new-release/SKILL.md"
	doc := readRepoFile(t, path)
	if strings.Contains(doc, "offered its removal as a diff") {
		t.Errorf("%s still offers a leftover pin's removal as a diff: nothing writes a working tree any more (D3340)", path)
	}
	if !strings.Contains(doc, "the line to delete") {
		t.Errorf("%s does not name a leftover pin with the line to delete (D3340)", path)
	}
}
