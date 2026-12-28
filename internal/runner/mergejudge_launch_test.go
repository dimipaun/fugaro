package runner_test

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// namedJudge runs a judge whose task names these pull requests, as the sign
// route requires (F44).
func namedJudge(t *testing.T, prs []int, stage ...step) (*gw, *runstore.Record, error) {
	t.Helper()
	g := newGWFiles(t, gwConfig(t, ""), "observe", "", nil)
	ctx := context.Background()
	spec := judgeSpec(t)
	spec.ReviewPRs = prs
	if err := g.store.WriteTask(ctx, g.taskWithLayer(spec)); err != nil {
		t.Fatal(err)
	}
	if err := g.store.PutFile(ctx, runstore.MergeJudgeInputName, judgeBriefOf(t, "+x\n"), "application/json"); err != nil {
		t.Fatal(err)
	}
	rec, err := g.run(t, stage...)
	return g, rec, err
}

func TestJudgeTaskNamingItsPullRequestReachesTheJudge(t *testing.T) {
	runner.SetSigner(t, testSign)
	_, rec, err := namedJudge(t, []int{42}, judging(func(t *testing.T, _ string) agent.Result { return judgeMerge(t, "sound") }))
	if err != nil || rec == nil || rec.MergeJudge == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("record = %+v, err %v, want a verdict", rec, err)
	}
	if rec.PR != nil {
		t.Errorf("the judge checked a pull request out: %+v", rec)
	}
}

func TestJudgeTaskNamingTwoPullRequestsIsRefused(t *testing.T) {
	for name, prs := range map[string][]int{"two": {42, 43}, "another": {43}} {
		t.Run(name, func(t *testing.T) {
			// No stage is scripted: a judge call fails the test.
			_, rec, _ := namedJudge(t, prs)
			if rec == nil || rec.MergeJudge != nil || rec.Status == runstore.StatusSucceeded {
				t.Fatalf("record = %+v, want a refusal", rec)
			}
		})
	}
}
