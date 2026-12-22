package credsvc

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

const rbRun = "20260101-000000-ab12"

func TestLaunchStartMintsTheTasksRunBranch(t *testing.T) {
	want := task.RunBranch(rbRun, "Fix the login page")
	got, ok := launchBranch(task.Spec{RunID: rbRun, RunBranch: want})
	if !ok || got != want {
		t.Fatalf("launchBranch = %q, %v, want %q", got, ok, want)
	}
}

func TestLaunchStartMintsTheBareBranchWithoutOne(t *testing.T) {
	got, ok := launchBranch(task.Spec{RunID: rbRun})
	if !ok || got != "fugaro/"+rbRun {
		t.Fatalf("launchBranch = %q, %v, want the bare branch", got, ok)
	}
}

func TestLaunchStartRefusesARunBranchOfAnotherRun(t *testing.T) {
	for _, rb := range []string{"fugaro/20260101-000000-ffff--x", "fugaro/" + rbRun + "--", "main", "fugaro/" + rbRun + "--A b"} {
		if got, ok := launchBranch(task.Spec{RunID: rbRun, RunBranch: rb}); ok {
			t.Errorf("run_branch %q minted %q, want a refusal", rb, got)
		}
	}
	mode := task.Spec{RunID: rbRun, RunBranch: "fugaro/" + rbRun + "--x", Mode: recipe.ModeArtifact}
	if _, ok := launchBranch(mode); ok {
		t.Error("a run_branch on an artifact task minted a branch")
	}
	review := task.Spec{RunID: rbRun, RunBranch: "fugaro/" + rbRun + "--x", ReviewPRs: []int{1}}
	if _, ok := launchBranch(review); ok {
		t.Error("a run_branch on a review task minted a branch")
	}
}

func TestLaunchStartRefusesARunBranchOnAFollowUp(t *testing.T) {
	spec := task.Spec{RunID: rbRun, Branch: "fugaro/20251231-000000-ab12", RunBranch: "fugaro/" + rbRun + "--x"}
	if got, ok := launchBranch(spec); ok {
		t.Fatalf("a follow-up with a run_branch minted %q", got)
	}
}

func TestLabelRouteAcceptsTheRunsOwnSluggedBranch(t *testing.T) {
	s, gh := labelRouteSvc(t)
	gh.pull = labelPR{number: 7, state: "open", head: task.RunBranch(s.run, "Fix the login page"), repo: testRepoPath, author: labelAppAuthor}
	if resp, body := s.labelWrite(t, creds.LabelActionAdd, wantRunningName); resp.StatusCode != http.StatusOK {
		t.Fatalf("the run's own slugged branch was refused: HTTP %d %s", resp.StatusCode, body)
	}
}

func TestLabelRouteAcceptsTheBareBranch(t *testing.T) {
	s, gh := labelRouteSvc(t)
	gh.pull = labelPR{number: 7, state: "open", head: "fugaro/" + s.run, repo: testRepoPath, author: labelAppAuthor}
	if resp, body := s.labelWrite(t, creds.LabelActionAdd, wantRunningName); resp.StatusCode != http.StatusOK {
		t.Fatalf("the bare branch was refused: HTTP %d %s", resp.StatusCode, body)
	}
}

func TestLabelRouteRefusesAnotherRunsSluggedBranch(t *testing.T) {
	for _, head := range []string{"fugaro/20200101-000000-ffff--fix-it", "fugaro/RUN--", "fugaro/RUN-again", "fugaro/RUN--a/b"} {
		s, gh := labelRouteSvc(t)
		gh.pull = labelPR{number: 7, state: "open", head: strings.Replace(head, "RUN", s.run, 1), repo: testRepoPath, author: labelAppAuthor}
		if resp, body := s.labelWrite(t, creds.LabelActionAdd, wantRunningName); resp.StatusCode != StatusRequestRefused {
			t.Errorf("head %q: HTTP %d %s, want a refusal", head, resp.StatusCode, body)
		}
	}
}

func TestRunBranchLongestSlugFitsTheClaims(t *testing.T) {
	long := task.RunBranch(rbRun, strings.Repeat("a", 60))
	c := token.Claims{
		Slug: strings.Repeat("s", 40), Run: strings.Repeat("r", 40), FX: time.Now().Add(time.Hour),
		FP: "fugaro-project-123456", RB: "launcher@fugaro-project-123456.iam.gserviceaccount.com",
		Branch: long, Repo: "github/some-organization/a-long-repository-name", Workflow: "implement-feature",
		Purpose: string(token.PurposeCode), ProfileJob: "a-profile-job-name",
	}
	if n := token.ClaimsSize(c); n > token.MaxClaimsBytes {
		t.Fatalf("a launch with the longest slug takes %d claim bytes, over %d", n, token.MaxClaimsBytes)
	}
	c.Branch = "fugaro/" + rbRun
	bare := token.ClaimsSize(c)
	c.Branch = long
	if extra := token.ClaimsSize(c) - bare; extra != 42 {
		t.Errorf("the slug adds %d claim bytes, want 42", extra)
	}
}
