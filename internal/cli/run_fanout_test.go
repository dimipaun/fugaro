package cli

//fugaro:labels run

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/task"
)

func fanOutRun(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return execute(t, append([]string{"run", "--fan-out"}, args...)...)
}

func TestFanOutLaunchesOneIndependentRunPerRepositoryUnderOneBatch(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	_, errOut, err := fanOutRun(t, "--repo-glob", "acme/*", "# Task: Bump the lib\n\nDo it")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 2 {
		t.Fatalf("%d executions, want one per repository", n)
	}
	label := "fanout-" + changeSetRunIDs[0]
	for i, repo := range changeSetRepos {
		spec := readSpecOf(t, f.cloudFixture, mustSlug("github", repo), changeSetRunIDs[i])
		if spec.Batch != label || spec.ChangeSet != nil || spec.PreviousRun != "" || spec.PR != 0 {
			t.Errorf("%s: batch %q, change set %v, link %q/%d: want the label alone", repo, spec.Batch, spec.ChangeSet, spec.PreviousRun, spec.PR)
		}
		if spec.TitleLine() != "Bump the lib" {
			t.Errorf("%s stores no title: %q", repo, spec.TitleLine())
		}
	}
	if !strings.Contains(errOut, "batch "+label) {
		t.Errorf("the label is not printed: %q", errOut)
	}
}

func TestFanOutHonoursAUserBatchAndTakesRepoForms(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	_, _, err := fanOutRun(t, "--repo", "Acme/App.git", "--repo", "acme/other", "--batch", "mine", "# Task: T")
	if err != nil {
		t.Fatal(err)
	}
	for i, repo := range changeSetRepos {
		if b := readSpecOf(t, f.cloudFixture, mustSlug("github", repo), changeSetRunIDs[i]).Batch; b != "mine" {
			t.Errorf("%s: batch %q, want mine", repo, b)
		}
	}
}

func TestFanOutRefusesTheFlagsThatNameARun(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	for _, extra := range [][]string{{"--change-set"}, {"--pr", "5"}, {"--attempts", "2"}, {"--run-id", "20261116-140000-a1b2"},
		{"--retry", "20261116-140000-a1b2"}, {"--continues", "20261116-140000-a1b2"}, {"--plan-task", "plan/T1"}} {
		_, _, err := fanOutRun(t, append([]string{"--repo-glob", "acme/*"}, append(extra, "# Task: T")...)...)
		if err == nil || !strings.Contains(err.Error(), extra[0]) || (extra[0] != "--retry" && !strings.Contains(err.Error(), "fresh independent runs")) {
			t.Errorf("%v: err = %v, want the fan-out's own refusal naming the flag", extra, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

func TestFanOutRefusesAboveTheParallelLimit(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 1)
	fixedRunIDs(t)
	_, _, err := fanOutRun(t, "--repo-glob", "acme/*", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "max_parallel is 1") {
		t.Fatalf("err = %v, want the limit named", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

func TestFanOutARefusedMemberStopsTheLaunchBeforeTheFirstRun(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	// acme/other is the second member: the allow-list refuses it, and the first
	// member, which passes, must not have started.
	publishAllowOnly(t, f, "github/acme/app", "github/acme/third")
	_, _, err := fanOutRun(t, "--repo", "acme/app", "--repo", "acme/other", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "acme/other") {
		t.Fatalf("err = %v, want the second member refused", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
	if storedTaskFor(t, f.cloudFixture, appSlug) {
		t.Error("a refused fan-out stored a task")
	}
}

func TestFanOutResolvesEachContextRefOnce(t *testing.T) {
	f := changeSetFixture(t)
	publishAllowOnly(t, f, "github/acme/app", "github/acme/other", "github/acme/lib")
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	calls := 0
	real := contextRefResolve
	contextRefResolve = func(context.Context, string, string, string, contextRead) (string, error) {
		calls++
		return strings.Repeat(string(rune('a'+calls)), 40), nil
	}
	t.Cleanup(func() { contextRefResolve = real })
	if _, _, err := fanOutRun(t, "--repo", "acme/app", "--repo", "acme/other", "--context", "acme/lib@main", "# Task: T"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("the ref was resolved %d times, want once", calls)
	}
	want := "acme/lib@" + strings.Repeat("b", 40)
	for i, repo := range changeSetRepos {
		if got := readSpecOf(t, f.cloudFixture, mustSlug("github", repo), changeSetRunIDs[i]).ContextRepos; len(got) != 1 || got[0] != want {
			t.Errorf("%s stores %v, want [%s]", repo, got, want)
		}
	}
}

func TestFanOutRefusesAConsumerThatIsAContextRepository(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	contextRefResolve = func(context.Context, string, string, string, contextRead) (string, error) {
		t.Fatal("a refused launch resolved a ref")
		return "", nil
	}
	t.Cleanup(func() { contextRefResolve = resolveContextRef })
	_, _, err := fanOutRun(t, "--repo-glob", "acme/*", "--context", "Acme/Other@main", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "github/acme/other") {
		t.Fatalf("err = %v, want the consumer named", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

func TestFanOutEveryStoredTaskHasATitle(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	// A brief whose "# Task:" line is empty and no --title is refused before the first run, by the
	// fan-out's own assertion and naming the member.
	env, err := openCloud(context.Background(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	cmd := newRunCmd()
	err = runFanOut(context.Background(), cmd, env, &runOptions{repoGlobs: []string{"acme/*"}, fanOut: true}, "# Task:\nbody", 0)
	if err == nil || !strings.Contains(err.Error(), "fan-out member github/acme/app has no title") {
		t.Fatalf("err = %v, want the title refusal", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
	fixedRunIDs(t)
	if _, _, err := fanOutRun(t, "--repo-glob", "acme/*", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	for i, repo := range changeSetRepos {
		if readSpecOf(t, f.cloudFixture, mustSlug("github", repo), changeSetRunIDs[i]).TitleLine() == "" {
			t.Errorf("%s stored a task with no title", repo)
		}
	}
}

func TestFanOutAFailureAfterTheFirstRunNamesWhatLaunched(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	real := launchFanOutMember
	n := 0
	launchFanOutMember = func(ctx context.Context, env *cloudEnv, o *runOptions, slug string, spec *task.Spec, warn io.Writer) (launchResult, error) {
		if n++; n == 2 {
			return launchResult{}, userErr("boom")
		}
		return real(ctx, env, o, slug, spec, warn)
	}
	t.Cleanup(func() { launchFanOutMember = real })
	_, _, err := fanOutRun(t, "--repo-glob", "acme/*", "# Task: T")
	if err == nil {
		t.Fatal("the failing member did not fail the launch")
	}
	for _, want := range []string{"member 2 of 2", task.ShortRun(changeSetRunIDs[0]), "none cancelled"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure lacks %q: %v", want, err)
		}
	}
	if got := len(f.run.Executions()); got != 1 {
		t.Fatalf("%d executions, want the first alone, left running", got)
	}
}

func TestFanOutChangeSetWithAGlobIsRefused(t *testing.T) {
	changeSetFixture(t)
	_, _, err := execute(t, "run", "--change-set", "--repo", "acme/app", "--repo", "acme/other", "--repo-glob", "acme/*", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "--repo-glob") {
		t.Fatalf("err = %v, want --repo-glob refused with --change-set", err)
	}
}

func TestFanOutRefusesOneOwnerNameOnTwoProviders(t *testing.T) {
	if err := fanOutDistinct([]string{"github/x/a", "bitbucket/x/a"}); err == nil || !strings.Contains(err.Error(), "bitbucket/x/a") {
		t.Fatalf("err = %v, want the two providers named", err)
	}
	if err := fanOutDistinct([]string{"github/x/a", "github/x/b"}); err != nil {
		t.Fatal(err)
	}
}

func TestFanOutBudgetRefusalStopsTheLaunch(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	f.db.Set(budget.PathKillRepo(mustSlug("github", "acme/other")), map[string]any{"on": true, "by": "boss@example.com", "reason": "incident", "at": time.Now().UnixMilli()})
	_, _, err := fanOutRun(t, "--repo", "acme/app", "--repo", "acme/other", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "github/acme/other") || !strings.Contains(err.Error(), "kill switch") {
		t.Fatalf("err = %v, want the second member's kill switch, naming it", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

func TestFanOutAChainLimitRefusalStopsTheLaunchBeforeTheFirstRun(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	// Only the second member has a checkout whose file caps the chain at 5.
	baseBranchCheckout(t, "acme/other", limitsYAML, "main")
	_, _, err := fanOutRun(t, "--repo", "acme/app", "--repo", "acme/other", "--max-tokens", "1000000", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "chain token limit") {
		t.Fatalf("err = %v, want the chain limit refused", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

func TestFanOutNoCompressionOverAnUnreadableMemberStopsTheLaunch(t *testing.T) {
	f := changeSetFixture(t)
	setMaxParallel(t, 5)
	fixedRunIDs(t)
	// The first member has a readable file; the second has no checkout here.
	baseBranchCheckout(t, "acme/app", limitsYAML, "main")
	_, _, err := fanOutRun(t, "--repo", "acme/app", "--repo", "acme/other", "--no-compression", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "--no-compression") {
		t.Fatalf("err = %v, want --no-compression refused", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}
