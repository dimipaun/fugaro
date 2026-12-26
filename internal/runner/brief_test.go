package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// firstTask is the brief newHarness gives the first run.
const firstTask = "Add a feature"

// briefsOf are the runs whose brief comments holds, in order.
func briefsOf(comments []string) []string {
	var ids []string
	for _, c := range comments {
		if id, ok := gitprov.BriefRun(c); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// afterBrief checks that comments opens with run id's brief, its only one, and
// returns the rest.
func afterBrief(t *testing.T, comments []string, id string) []string {
	t.Helper()
	if len(comments) == 0 || !slices.Equal(briefsOf(comments[:1]), []string{id}) || len(briefsOf(comments[1:])) != 0 {
		t.Fatalf("comments = %q, want run %s's brief first and no other", comments, id)
	}
	return comments[1:]
}

// firstReport is the report of a first run: what follows its brief.
func firstReport(t *testing.T, p *fake.Provider) string {
	t.Helper()
	rest := afterBrief(t, onlyPR(t, p).Comments, runID)
	if len(rest) == 0 {
		t.Fatal("the run posted its brief and no report")
	}
	return rest[0]
}

func wantBriefs(t *testing.T, comments []string, ids ...string) {
	t.Helper()
	if got := briefsOf(comments); !slices.Equal(got, ids) {
		t.Fatalf("briefs of runs %q, want %q:\n%s", got, ids, strings.Join(comments, "\n=====\n"))
	}
}

// failPosts is a provider whose next n comments are refused.
type failPosts struct {
	*fake.Provider
	n int
}

func (p *failPosts) Comment(ctx context.Context, pr gitprov.PR, body string) error {
	if p.n > 0 {
		p.n--
		return context.DeadlineExceeded
	}
	return p.Provider.Comment(ctx, pr, body)
}

func TestTheDraftCarriesTheBriefAsAComment(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ""))
	var during []string
	_, err := h.run(t, implement("feature"), probe(func(t *testing.T) {
		during = slices.Clone(onlyPR(t, h.provider).Comments)
	}, review("ship", 0)))
	if err != nil {
		t.Fatal(err)
	}
	if len(during) != 1 {
		t.Fatalf("the draft carries %d comments while the run works, want its brief: %q", len(during), during)
	}
	want := "### Task brief\n\n_A copy. The run's task in the runs bucket is the original; editing this changes nothing._\n\n" +
		firstTask + "\n\n" + gitprov.BriefMarker(runID) + "\n"
	if during[0] != want {
		t.Fatalf("brief = %q\nwant %q", during[0], want)
	}
	if rest := afterBrief(t, onlyPR(t, h.provider).Comments, runID); len(rest) != 1 || !strings.Contains(rest[0], "ready for review") {
		t.Fatalf("after the brief: %q, want the report alone", rest)
	}
}

func TestEarlyDraftOffPostsTheBriefAtFinalize(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ", early_draft: false"))
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if rest := afterBrief(t, onlyPR(t, h.provider).Comments, runID); len(rest) != 1 {
		t.Fatalf("after the brief: %q, want the report alone", rest)
	}
}

func TestAFollowUpPostsItsBriefAndItsReport(t *testing.T) {
	h := followUpHarness(t, "", nil)
	h.followUp(t, followID, runID, "Tidy up.")
	before := len(h.posted(t))
	var during []string
	rec, err := h.run(t, implement("tidy"), probe(func(t *testing.T) { during = h.posted(t)[before:] }, review("ship", 0)))
	mustReady(t, rec, err)
	if len(during) != 1 || !strings.Contains(during[0], "Tidy up.") {
		t.Fatalf("while the follow-up works: %q, want its brief", during)
	}
	rest := afterBrief(t, h.posted(t)[before:], followID)
	if len(rest) != 1 {
		t.Fatalf("after the brief: %q, want the report alone", rest)
	}
	if id, ok := gitprov.ReportRun(rest[0]); !ok || id != followID {
		t.Fatalf("not run %s's report:\n%s", followID, rest[0])
	}
}

func TestAFollowUpWithNoInstructionsPostsNoBrief(t *testing.T) {
	h := followUpHarness(t, "", nil)
	h.comment(t, "alice", aliceID, "Rename it.")
	h.followUp(t, followID, runID, "")
	rec, err := h.run(t, implement("rename"), review("ship", 0))
	mustReady(t, rec, err)
	wantBriefs(t, h.posted(t), runID)
}

func TestARefusedFollowUpPostsNoBrief(t *testing.T) {
	refused := func(t *testing.T, h *fuHarness) {
		t.Helper()
		h.followUp(t, followID, runID, "Tidy up.")
		before := h.posted(t)
		if rec, _ := h.run(t); rec == nil || rec.Outcome != runstore.OutcomeNone || len(h.agent.calls) != 0 {
			t.Fatalf("the follow-up was not refused before its first stage: %+v", rec)
		}
		if got := h.posted(t); !slices.Equal(got, before) {
			t.Fatalf("a refused follow-up commented: %q", got[len(before):])
		}
	}
	t.Run("bootstrap", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.pushedRun(t, follow2ID)
		h.selfComment(t, "### Fugaro run\n"+gitprov.ReportMarker(follow2ID))
		refused(t, h)
	})
	t.Run("preflight", func(t *testing.T) {
		broken := filepath.Join(t.TempDir(), "broken")
		h := followUpHarness(t, preflightIn(t, followUpYAML(t, ""), "test ! -e "+broken), nil)
		if err := os.WriteFile(broken, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, h)
	})
}

// A rebase run whose resolution stage runs an agent still leaves the pull
// request alone: nothing it does is a round of work a reader follows.
func TestARebaseRunPostsNoEarlyBrief(t *testing.T) {
	h := followUpHarness(t, "", nil)
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t))
	if rec, err := h.run(t, resolveTheConflict); err != nil || rec.Status != runstore.StatusSucceeded || len(h.agent.calls) != 1 {
		t.Fatalf("rec = %+v, err = %v, %d stages", rec, err, len(h.agent.calls))
	}
	wantBriefs(t, h.posted(t), runID)
}

func TestARetriedExecutionPostsOneBrief(t *testing.T) {
	h := followUpHarness(t, "", nil)
	for _, attempt := range []string{"first", "second"} {
		h.followUp(t, followID, runID, "Tidy up.")
		// The harness names no execution, so a record left by the first attempt
		// would make the second a duplicate instead of a retry.
		if err := h.bucket.Delete(context.Background(), h.store.Prefix()+"result.json"); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
			t.Fatal(err)
		}
		rec, err := h.run(t, implement(attempt), review("ship", 0))
		if err != nil || rec == nil || len(h.agent.calls) == 0 {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
	}
	wantBriefs(t, h.posted(t), runID, followID)
}

func TestAFailedBriefIsRetriedAtFinalize(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), nil)
	h.deps.OpenProvider = gitprov.Static(&failPosts{Provider: h.provider, n: 1})
	var during int
	rec, err := h.run(t, implement("feature"), probe(func(t *testing.T) { during = len(onlyPR(t, h.provider).Comments) }, review("ship", 0)))
	mustReady(t, rec, err)
	if during != 0 {
		t.Fatalf("%d comments before finalize: the first post did not fail", during)
	}
	if rest := afterBrief(t, onlyPR(t, h.provider).Comments, runID); len(rest) != 1 {
		t.Fatalf("after the brief: %q, want the report alone", rest)
	}
}

// The early post is the first agent stage's alone: a host that refuses it is
// asked again at finalize and not at every stage.
func TestAFollowUpTriesTheEarlyBriefOnce(t *testing.T) {
	h := followUpHarness(t, "", nil)
	h.deps.OpenProvider = gitprov.Static(&failPosts{Provider: h.provider, n: 1})
	h.followUp(t, followID, runID, "Tidy up.")
	var during []string
	rec, err := h.run(t, implement("tidy"), probe(func(t *testing.T) { during = h.posted(t) }, review("ship", 0)))
	mustReady(t, rec, err)
	wantBriefs(t, during, runID)
	wantBriefs(t, h.posted(t), runID, followID)
}

// spentReserve is a host whose opening of the pull request takes all of
// finalize's reserve.
type spentReserve struct{ *fake.Provider }

func (p spentReserve) EnsurePR(ctx context.Context, spec gitprov.PRSpec) (gitprov.PR, error) {
	pr, err := p.Provider.EnsurePR(ctx, spec)
	<-ctx.Done()
	return pr, err
}

func (p spentReserve) Comment(ctx context.Context, pr gitprov.PR, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.Provider.Comment(ctx, pr, body)
}

func TestTheBriefIsPostedAfterTheReserveRanOut(t *testing.T) {
	cfg := strings.Replace(prCfg(t, 2, ", early_draft: false"), "finalize_reserve: 30s", "finalize_reserve: 3s", 1)
	h := newHarness(t, cfg, nil)
	h.deps.OpenProvider = gitprov.Static(spentReserve{h.provider})
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if pr := onlyPR(t, h.provider); len(afterBrief(t, pr.Comments, runID)) != 1 || !strings.Contains(pr.Body, linkedTask) {
		t.Fatalf("PR = %+v", pr)
	}
}

func TestAResumePostsNoSecondBrief(t *testing.T) {
	h := followUpHarness(t, "", nil)
	paused(t, h, "implement")
	h.followUpSpec(t, resumeTask(h, firstTask))
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	wantBriefs(t, h.posted(t), runID)
}

func TestAResumePostsTheBriefItsPausedRunCouldNot(t *testing.T) {
	h := followUpHarness(t, "", nil)
	paused(t, h, "implement")
	h.editState(t, func(st *fake.State) {
		pr := &st.PRs[0]
		pr.Comments, pr.CommentTimes = pr.Comments[1:], pr.CommentTimes[1:]
	})
	wantBriefs(t, h.posted(t))
	h.followUpSpec(t, resumeTask(h, firstTask))
	rec, err := h.run(t, implement("resumed"), review("ship", 0))
	mustReady(t, rec, err)
	wantBriefs(t, h.posted(t), resumeID)
}

func TestAResumeThatOpensThePullRequestPostsTheBrief(t *testing.T) {
	h := followUpHarness(t, "", nil)
	pausedNoPR(t, h)
	noPRResumeTask(t, h)
	// The listing fails at finalize, so only "the pull request did not exist at
	// bootstrap" lets the run post.
	fail := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		h.provider.FailComments = 1
		return review("ship", 0)(t, ctx, req)
	}
	rec, err := h.run(t, implement("resumed"), fail)
	mustReady(t, rec, err)
	wantBriefs(t, h.posted(t), resumeID)
}

func TestAChallengerArmPostsNoBrief(t *testing.T) {
	g, _ := armGW(t, armPRCfg(t, 2, ", early_draft: true"), "50", challengerModel, armLayer)
	if _, err := g.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got := publishes(g.harness); len(got) != 0 {
		t.Fatalf("a challenger arm called the provider: %v", got)
	}
}

func TestABriefSecretIsRedactedOnThePullRequest(t *testing.T) {
	h := followUpHarness(t, "", nil)
	h.followUp(t, followID, runID, "Use "+plantedSecret+" to log in.")
	rec, err := h.run(t, implement("tidy"), review("ship", 0))
	mustReady(t, rec, err)
	wantBriefs(t, h.posted(t), runID, followID)
	if all := strings.Join(h.posted(t), "\n"); strings.Contains(all, plantedSecret) || !strings.Contains(all, "Use [REDACTED] to log in.") {
		t.Fatalf("comments:\n%s", all)
	}
}
