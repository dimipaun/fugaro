package runner_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	skillWords       = "Before anything else, load these skills with the Skill tool, unless this conversation already has them, and follow them: "
	skillGoOn        = ". If one is not available, go on without it."
	skillReviewWords = " Use them to review only: change no file, start no fix loop, and give your answer in the format asked for above, whatever a skill says."
)

// withSkills is s in a session whose init lists has (nil: no such list) and
// whose main session loads loads.
func withSkills(s step, has []string, loads ...string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		init := map[string]any{"type": "system", "subtype": "init", "session_id": req.SessionID}
		if has != nil {
			init["skills"] = has
		}
		enc := json.NewEncoder(req.Transcript)
		if err := enc.Encode(init); err != nil {
			t.Fatal(err)
		}
		for _, l := range loads {
			use := map[string]any{"type": "tool_use", "name": "Skill", "input": map[string]any{"skill": l}}
			if err := enc.Encode(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{use}}}); err != nil {
				t.Fatal(err)
			}
		}
		return s(t, ctx, req)
	}
}

func logsOf(h *harness) *lockedBuf {
	logs := &lockedBuf{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	return logs
}

func skillsOf(t *testing.T, rec *runstore.Record, i int, stage string) runstore.StageSkills {
	t.Helper()
	if i >= len(rec.Stages) || rec.Stages[i].Name != stage || rec.Stages[i].Skills == nil {
		t.Fatalf("stage %d is no %s with skills: %+v", i, stage, rec.Stages)
	}
	return *rec.Stages[i].Skills
}

// TestCraftSkillsReachTheirStage: each craft's stage is told its own list and
// no other's, and triage, which runs on the senior review's craft, none.
func TestCraftSkillsReachTheirStage(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{
		config.CraftCoder:          {"project:go-style", "go-tests"},
		config.CraftReview:         {"first-look"},
		config.CraftSeniorReview:   {"edge-review"},
		config.CraftSecurityReview: {"threat-model"},
	})
	h := newHarnessFiles(t, startupCfg(t, 2, "  first_line_review: on\n  recipe: security\n"), nil, securityLoopFiles)
	byStage := map[string][]agent.Request{}
	seniors := 0
	serve := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		rec, err := h.store.ReadRecord(ctx)
		if err != nil {
			t.Fatal(err)
		}
		byStage[rec.Stage] = append(byStage[rec.Stage], req)
		switch rec.Stage {
		case "implement":
			return implementOnAListedPath(t, ctx, req)
		case "fix":
			return implement("more")(t, ctx, req)
		case "triage":
			return triageStep("block")(t, ctx, req)
		case "review":
			if seniors++; seniors == 1 {
				return reviewScored("changes", blockingFinding())(t, ctx, req)
			}
		}
		return review("ship", 0)(t, ctx, req)
	}
	steps := make([]step, 20)
	for i := range steps {
		steps[i] = serve
	}
	if _, err := h.run(t, steps...); err != nil {
		t.Fatal(err)
	}
	for stage, names := range map[string]string{
		"implement": "project:go-style, go-tests", "fix": "project:go-style, go-tests",
		"review_first": "first-look", "review": "edge-review", "adversarial": "threat-model", "triage": "",
	} {
		if len(byStage[stage]) == 0 {
			t.Errorf("stage %s never ran", stage)
		}
		for _, req := range byStage[stage] {
			coder := stage == "implement" || stage == "fix"
			told, other := req.Prompt, req.AppendSystemPrompt
			want := skillWords + names + skillGoOn + skillReviewWords
			if coder {
				told, other = other, told
				want = skillWords + names + skillGoOn
			}
			if names == "" {
				if strings.Contains(told+other, skillWords) {
					t.Errorf("%s is told to load skills", stage)
				}
				continue
			}
			if !strings.HasSuffix(told, "\n\n"+want) || strings.Count(told+other, skillWords) != 1 {
				t.Errorf("%s does not end on %q once:\n%s", stage, want, told)
			}
		}
	}
}

func TestCraftSkillsNotInAnArtifactRun(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{config.CraftCoder: {"go-style"}})
	h := newHarnessFiles(t, renderCfg(t, "", ""), artifactSpec(sizzlePlanRenderYAML), renderScript(sizzleScript))
	rec, err := h.run(t, planStage)
	if err != nil {
		t.Fatal(err)
	}
	if req := h.agent.calls[0]; strings.Contains(req.Prompt+req.AppendSystemPrompt, skillWords) || rec.Stages[0].Skills != nil {
		t.Errorf("the plan stage has skills: %+v, prompt %q", rec.Stages[0], req.Prompt)
	}
}

func TestCraftSkillsKeepTheReviewCommandFirst(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{config.CraftSeniorReview: {"edge-review"}})
	h := newHarness(t, agentReviewSlashCfg(t, "/x"), nil)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	p := h.agent.calls[1].Prompt
	if !strings.HasPrefix(p, "/x") || !strings.HasSuffix(p, skillReviewWords) {
		t.Errorf("the review prompt does not lead with its command and end on the skills:\n%s", p)
	}
}

func TestCraftSkillsNotInAReviewRun(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{config.CraftSeniorReview: {"edge-review"}})
	h := newHarness(t, "", reviewTaskSpec("reviewonly", reviewOnlyYAML, 7))
	pushReviewBranch(t, h, "feature", func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"other.txt": "x\n"}) })
	addPR(h, 7, "feature", "")
	var prompt string
	rec, err := h.run(t, reviewVerdictStep("ship", &prompt))
	if err != nil {
		t.Fatal(err)
	}
	if prompt == "" || strings.Contains(prompt, skillWords) {
		t.Errorf("the review run's prompt:\n%s", prompt)
	}
	for _, s := range rec.Stages {
		if s.Skills != nil {
			t.Errorf("stage %s records skills %+v", s.Name, *s.Skills)
		}
	}
}

// TestCraftSkillsRecorded: the row tells listed, loaded and missing apart in
// the list's order, a called name nobody listed is not in it,
// and an init that lists no skills calls none missing.
func TestCraftSkillsRecorded(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{
		config.CraftCoder:        {"go-style", "gone", "unused", "go-tests"},
		config.CraftSeniorReview: {"edge-review", "other"},
	})
	h := newHarness(t, "", nil)
	logs := logsOf(h)
	rec, err := h.run(t,
		// A call that names a skill the session does not have loads nothing.
		withSkills(implement("feature"), []string{"go-style", "go-tests", "unused", "unlisted"}, "unlisted", "gone", "go-tests", "go-style"),
		withSkills(review("ship", 0), nil, "edge-review"))
	if err != nil {
		t.Fatal(err)
	}
	want := runstore.StageSkills{Listed: []string{"go-style", "gone", "unused", "go-tests"}, Loaded: []string{"go-style", "go-tests"}, Missing: []string{"gone"}}
	if got := skillsOf(t, rec, 0, "implement"); !reflect.DeepEqual(got, want) {
		t.Errorf("implement skills = %+v, want %+v", got, want)
	}
	want = runstore.StageSkills{Listed: []string{"edge-review", "other"}, Loaded: []string{"edge-review"}}
	if got := skillsOf(t, rec, 1, "review"); !reflect.DeepEqual(got, want) {
		t.Errorf("review skills = %+v, want %+v", got, want)
	}
	for _, line := range []string{"craft=coder skills=unused", "craft=senior-review skills=other"} {
		if n := strings.Count(logs.String(), line); n != 1 {
			t.Errorf("the log has %q %d times, want once:\n%s", line, n, logs)
		}
	}
	assertStoredRecordValidates(t, h.store)
}

// TestCraftSkillsLoadedOncePerSession: a fix resumes the session implement
// loaded its skill in.
func TestCraftSkillsLoadedOncePerSession(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{config.CraftCoder: {"go-style"}})
	h := newHarness(t, "", nil)
	logs := logsOf(h)
	has := []string{"go-style"}
	rec, err := h.run(t, withSkills(implement("feature"), has, "go-style"), review("changes", 1),
		withSkills(fixStep, has), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := skillsOf(t, rec, 2, "fix"); !reflect.DeepEqual(got.Loaded, has) {
		t.Errorf("fix loaded = %v, want %v", got.Loaded, has)
	}
	if strings.Contains(logs.String(), "were not loaded") {
		t.Errorf("a skill the session has is logged as not loaded:\n%s", logs)
	}
}

// TestCraftSkillsUnknownInARestoredSession: what a session of an earlier run
// loaded is unknown, so neither the stage that resumes it nor the fix after
// it says a skill went unused.
func TestCraftSkillsUnknownInARestoredSession(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{config.CraftCoder: {"go-style"}})
	has := []string{"go-style"}
	h := followUpHarness(t, "", nil, sessionFirst(firstSession)...)
	h.followUp(t, followID, runID, "More")
	logs := logsOf(h.harness)
	rec, err := h.run(t, withSkills(implement("tidy"), has), review("changes", 1), withSkills(fixStep, has), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if !h.agent.calls[0].Resume {
		t.Fatal("the follow-up resumed no session")
	}
	skillsOf(t, rec, 0, "implement")
	skillsOf(t, rec, 2, "fix")
	if strings.Contains(logs.String(), "were not loaded") {
		t.Errorf("an unknown load is logged as none:\n%s", logs)
	}
}

// TestCraftSkillsMissingStillReady: a missing skill is one warning and one
// line of the pull request, however many stages miss it.
func TestCraftSkillsMissingStillReady(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{
		config.CraftCoder:        {"go_style"},
		config.CraftSeniorReview: {"edge-review"},
	})
	h := newHarness(t, "", nil)
	logs := logsOf(h)
	none := []string{}
	rec, err := h.run(t, withSkills(implement("feature"), none), withSkills(review("changes", 1), none),
		withSkills(fixStep, none), withSkills(review("ship", 0), none))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	body := h.provider.State.PRs[0].Body
	for _, line := range []string{
		"Skill `go_style` (coder) was not found; the stage ran without it.",
		"Skill `edge-review` (senior-review) was not found; the stage ran without it.",
	} {
		if n := strings.Count(body, line); n != 1 {
			t.Errorf("the pull request has %q %d times, want once:\n%s", line, n, body)
		}
	}
	for _, line := range []string{"craft=coder skill=go_style", "craft=senior-review skill=edge-review"} {
		if n := strings.Count(logs.String(), line); n != 1 {
			t.Errorf("the log has %q %d times, want once:\n%s", line, n, logs)
		}
	}
}

// fenceNonce is the random tail of a prompt's data fence.
var fenceNonce = regexp.MustCompile(`\b[0-9a-f]{16}\b`)

func TestCraftSkillsNoneChangesNothing(t *testing.T) {
	prompts := func(lists map[string][]string) []string {
		runner.SetCraftSkills(t, lists)
		h := newHarness(t, "", nil)
		rec, err := h.run(t, implement("feature"), review("ship", 0))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range h.agent.calls {
			p := strings.ReplaceAll(c.Prompt+"\n--\n"+c.AppendSystemPrompt, filepath.Dir(h.deps.StateDir), "/tmp")
			out = append(out, fenceNonce.ReplaceAllString(p, "NONCE"))
		}
		for _, s := range rec.Stages {
			if s.Skills != nil {
				t.Errorf("stage %s records skills with no list", s.Name)
			}
		}
		if strings.Contains(strings.Join(out, ""), "Skill tool") || strings.Contains(h.provider.State.PRs[0].Body, "Skill `") {
			t.Error("a run with no list speaks of skills")
		}
		return out
	}
	without := prompts(nil)
	// A list on a craft no stage of this run has.
	other := prompts(map[string][]string{config.CraftSecurityReview: {"threat-model"}})
	if len(without) != len(other) {
		t.Fatalf("%d calls and %d", len(without), len(other))
	}
	for i := range without {
		if without[i] != other[i] {
			t.Errorf("call %d differs:\n%s\n----\n%s", i+1, without[i], other[i])
		}
	}
}

func TestCraftSkillsOnceOnRetry(t *testing.T) {
	runner.SetCraftSkills(t, map[string][]string{config.CraftCoder: {"go-style"}, config.CraftSeniorReview: {"edge-review"}})
	g := newGW(t, gwConfig(t, ""), "observe", "", cutStream(3), out4k())
	var st []int
	if _, err := g.run(t, closedStream(""), calling(&st, implement("feature"), call{sonnet, 4000}), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	for i, req := range g.agent.calls {
		if n := strings.Count(req.Prompt+req.AppendSystemPrompt, skillWords); n != 1 {
			t.Errorf("call %d says the sentence %d times, want once", i+1, n)
		}
	}
	if !g.agent.calls[1].Resume {
		t.Fatal("the stage was not retried")
	}
}
