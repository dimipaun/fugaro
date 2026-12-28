package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const ladderNewJudge = "20261108-130000-cccc"

func judgeFixture(t *testing.T) (*ladderMergeFixture, *orchestratorLadderLauncher, orchestrator.LadderRequest) {
	t.Helper()
	f := newLadderMergeFixture(t)
	f.review(t, "ship", issue("minor", "a"))
	// The launch reads the workflow's job from the repository's file, and a
	// mode: evaluate recipe only with the default runs bucket.
	f.file["main"] = ladderRepoYAML
	f.d.env.lc.RunsBucket = "fugaro-runs-proj-1234"
	return f, &orchestratorLadderLauncher{base: f.d.launcher, merge: f.m},
		orchestrator.LadderRequest{Item: f.item, RunID: ladderNewJudge, Recipe: orchestrator.RecipeMergeJudge, HeadSHA: triageHeadSHA}
}

func TestLaunchLadderJudgeWritesTheBriefFirst(t *testing.T) {
	f, l, req := judgeFixture(t)
	store := runstore.Open(f.d.env.bucket.Bucket, appSlug, ladderNewJudge)
	var atStart []byte
	f.daemonFixture.run.SetOnRun(func(gcpfake.RunCall) {
		atStart, _ = store.ReadFile(context.Background(), runstore.MergeJudgeInputName)
	})
	for range 2 {
		if err := l.LaunchLadder(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.daemonFixture.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
	var in runner.MergeJudgeInput
	if err := json.Unmarshal(atStart, &in); err != nil {
		t.Fatalf("no brief when the run started: %v", err)
	}
	if in.Version != 2 || in.PR != triagePRNumber || in.Head != triageHeadSHA || len(in.Rules) != 1 || len(in.Findings) != 1 || in.Diff == "" {
		t.Fatalf("brief = %+v", in)
	}
	// The bytes are the ones the reading digests, so an unchanged head is not
	// BriefChanged.
	f.launched(t, orchestrator.MergeLaunchJudge, ladderJudgeRun)
	f.judge(t, sha256Hex(atStart))
	if f.read(t).BriefChanged {
		t.Error("the launched brief reads as changed")
	}
}

func TestLaunchLadderJudgeRefusesAMovedHead(t *testing.T) {
	f, l, req := judgeFixture(t)
	f.prov.State.PRs[0].Head = "3333333333333333333333333333333333333333"
	if err := l.LaunchLadder(context.Background(), req); !errors.Is(err, orchestrator.ErrFollowUpBusy) || !errors.Is(err, gitprov.ErrHeadMoved) {
		t.Fatalf("err = %v, want busy over a moved head", err)
	}
	if n := len(f.daemonFixture.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}

func TestLaunchLadderJudgeRefusesAnUnscoredReview(t *testing.T) {
	f, l, req := judgeFixture(t)
	f.signedPut(t, ladderReviewRun, ladderJudgeRun, runstore.ArtifactPrefix+runner.ReviewArtifactName, runstore.ArtifactPrefix+runner.ReviewSignName, []byte("{}"))
	if err := l.LaunchLadder(context.Background(), req); !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if n := len(f.daemonFixture.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}

func TestLaunchLadderJudgeRefusals(t *testing.T) {
	for want, set := range map[string]func(*ladderMergeFixture){
		"no merge rules": func(f *ladderMergeFixture) { f.d.lc.Escalation = nil; writeLadderSwitch(t, true) },
		"is not open":    func(f *ladderMergeFixture) { f.prov.State.PRs[0].State = gitprov.PRClosed },
	} {
		t.Run(want, func(t *testing.T) {
			f, l, req := judgeFixture(t)
			set(f)
			err := l.LaunchLadder(context.Background(), req)
			if !errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want a refusal with %q", err, want)
			}
			if n := len(f.daemonFixture.run.Executions()); n != 0 {
				t.Fatalf("%d executions", n)
			}
		})
	}
}

func TestLaunchLadderJudgeIsNoFollowUp(t *testing.T) {
	f, l, req := judgeFixture(t)
	req.Item.PlanTask, req.Item.PublicationsFrom = "wait/F1", []string{"wi-0:sdk"}
	req.Item.Context = []string{"acme/lib@item:wi-0"}
	req.Item.Title = "land the daemon"
	if err := l.LaunchLadder(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, ladderNewJudge)
	if got.Mode != recipe.ModeEvaluate || got.PR != 0 || got.Branch != "" || got.RunBranch != "" || got.PreviousRun != "" ||
		got.PlanTask != "" || len(got.ContextRepos) != 0 || got.Title != "land the daemon" {
		t.Fatalf("task = %+v", got)
	}
}

func TestLaunchLadderJudgeMaySign(t *testing.T) {
	f, l, req := judgeFixture(t)
	if err := l.LaunchLadder(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, ladderNewJudge)
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	branch, err := budgetBranch(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := credsvc.ReviewOf(credsvc.Identity{Branch: branch, PRs: budgetPRs(got)}); err != nil {
		t.Fatal(err)
	}
}

// A recipe of that name that is not the judge's would be a run that pushes.
func TestLaunchLadderJudgeRefusesAShadowedRecipe(t *testing.T) {
	f, l, req := judgeFixture(t)
	text, err := os.ReadFile("../recipe/catalog/default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	repoRecipeCopy(t, f.cloudFixture, "acme/app", "merge-judge", strings.Replace(string(text), "\nname: default\n", "\nname: merge-judge\n", 1))
	err = l.LaunchLadder(context.Background(), req)
	if !errors.Is(err, orchestrator.ErrFollowUpRefused) || !strings.Contains(err.Error(), "shadowed") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.daemonFixture.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}
