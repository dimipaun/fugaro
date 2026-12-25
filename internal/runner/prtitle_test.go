package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
)

const (
	titleNote = "the pull request title does not match git.pr.title_pattern; it was opened as written"
	titleKeys = `, title_pattern: '^\[ACME-\d+\] [^!]*$', title_fallback_prefix: '[ACME-1] '`
)

// titled is s, after writing pr.md with title.
func titled(title string, s step) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := s(t, ctx, req)
		if werr := os.WriteFile(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "pr.md"), []byte("# "+title+"\n\nBody."), 0o644); werr != nil {
			t.Fatal(werr)
		}
		return res, err
	}
}

// untitled commits and verifies like implement, and writes no pr.md.
func untitled(name string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo "+name+" > "+name+".txt && git add -A && git commit -qm 'Add "+name+"'")
		verifyTest(t, ctx, req)
		return agent.Result{CostUSD: 1}, nil
	}
}

// titleRun runs with an agent title under the given git.pr extras and returns
// the sent title and whether the report and the status section carry the note.
func titleRun(t *testing.T, prExtra, title string) (got string, report, section bool) {
	t.Helper()
	h := prHarness(t, prCfg(t, 2, prExtra))
	if _, err := h.run(t, titled(title, implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	return pr.Title, strings.Contains(strings.Join(pr.Comments, "\n"), titleNote), strings.Contains(pr.Body, titleNote)
}

func TestTitleRuleKeepsAMatch(t *testing.T) {
	if got, report, section := titleRun(t, titleKeys, "[ACME-1234] Add it"); got != "[ACME-1234] Add it" || report || section {
		t.Fatalf("title %q, report note %v, section note %v", got, report, section)
	}
}

func TestTitleRulePrefixesAMiss(t *testing.T) {
	if got, report, section := titleRun(t, titleKeys, "Add it"); got != "[ACME-1] Add it" || report || section {
		t.Fatalf("title %q, report note %v, section note %v", got, report, section)
	}
}

func TestTitleRuleStillFailingIsANote(t *testing.T) {
	if got, report, section := titleRun(t, titleKeys, "Add it!"); got != "Add it!" || !report || !section {
		t.Fatalf("title %q, report note %v, section note %v", got, report, section)
	}
}

func TestTitleRuleNoteNamesTheKey(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, titleKeys))
	if _, err := h.run(t, titled("Add it!", implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	for _, text := range []string{strings.Join(pr.Comments, "\n"), pr.Body} {
		if !strings.Contains(text, "git.pr.title_pattern") || strings.Contains(text, `ACME-\d`) {
			t.Fatalf("want the key and never the pattern: %q", text)
		}
	}
}

// The placeholder misses (the brief has a "!"), the final pr.md title matches.
func TestTitleRuleLastWriteWins(t *testing.T) {
	spec := draftSpec()
	spec.Draft, spec.Task = false, "Add a feature!"
	h := newHarness(t, prCfg(t, 2, titleKeys), spec)
	if _, err := h.run(t, untitled("feature"), titled("[ACME-2] Add it", review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	if pr.Title != "[ACME-2] Add it" || strings.Contains(pr.Body+strings.Join(pr.Comments, "\n"), titleNote) {
		t.Fatalf("title %q, body %q, comments %q", pr.Title, pr.Body, pr.Comments)
	}
}

func TestTitleRuleAbsentChangesNothing(t *testing.T) {
	for _, extra := range []string{"", `, title_fallback_prefix: '[ACME-1] '`} {
		if got, report, section := titleRun(t, extra, "Add it!"); got != "Add it!" || report || section {
			t.Fatalf("%q: title %q, report note %v, section note %v", extra, got, report, section)
		}
	}
}

func TestTitleRulePrefixSurvivesTheClip(t *testing.T) {
	got, _, _ := titleRun(t, titleKeys, strings.Repeat("a", 300))
	if !strings.HasPrefix(got, "[ACME-1] aaa") || len([]rune(got)) != 200 {
		t.Fatalf("title %q (%d runes)", got, len([]rune(got)))
	}
}

// No pr.md: the brief's line, and the run ID when the title is only markers.
func TestTitleRuleFallbackTitles(t *testing.T) {
	for _, extra := range []string{titleKeys, titleKeys + ", early_draft: false"} {
		h := prHarness(t, prCfg(t, 2, extra))
		if _, err := h.run(t, untitled("feature"), review("ship", 0)); err != nil {
			t.Fatal(err)
		}
		if got := onlyPR(t, h.provider).Title; !strings.HasPrefix(got, "[ACME-1] ") {
			t.Fatalf("%q: title %q", extra, got)
		}
	}
	if got, _, _ := titleRun(t, titleKeys, "<!-- fugaro:status -->"); !strings.HasPrefix(got, "[ACME-1] Fugaro run ") {
		t.Fatalf("title %q", got)
	}
}

func TestTitleRuleBeforeDraftMarker(t *testing.T) {
	spec := draftSpec()
	h := newHarness(t, prCfg(t, 2, titleKeys), spec)
	h.provider.NoDrafts = true
	if _, err := h.run(t, titled("Add it", implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	if pr.Title != gitprov.DraftPrefix+"[ACME-1] Add it" || strings.Contains(pr.Body, titleNote) {
		t.Fatalf("title %q, body %q", pr.Title, pr.Body)
	}
}

func titleFollowYAML(t *testing.T) string {
	t.Helper()
	return strings.Replace(followUpYAML(t, ""), "  base_branch: main\n", "  base_branch: main\n  pr: { labels: [fugaro]"+titleKeys+" }\n", 1)
}

func TestTitleRuleFollowUpSendsNoTitle(t *testing.T) {
	h := followUpHarness(t, titleFollowYAML(t), nil)
	h.editState(t, func(st *fake.State) { st.PRs[0].Title = "A person's title!" })
	h.followUp(t, followID, runID, "")
	rec, err := h.run(t, implement("again"), review("ship", 0))
	mustReady(t, rec, err)
	pr := h.state(t).PRs[0]
	if pr.Title != "A person's title!" || strings.Contains(strings.Join(afterBrief(t, pr.Comments, runID)[1:], "\n")+pr.Body, titleNote) {
		t.Fatalf("title %q, body %q", pr.Title, pr.Body)
	}
}

func TestTitleRuleFollowUpWithNoPRApplies(t *testing.T) {
	h := followUpHarness(t, titleFollowYAML(t), nil)
	pausedNoPR(t, h)
	noPRResumeTask(t, h)
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	st := h.provider.Snapshot()
	if len(st.PRs) != 1 || !strings.HasPrefix(st.PRs[0].Title, "[ACME-1] ") {
		t.Fatalf("PRs = %+v", st.PRs)
	}
}
