package task

import (
	"strings"
	"testing"
	"unicode/utf8"
)

const id1 = "20260926-221530-a1b2"

func TestRunBranchSlugRules(t *testing.T) {
	for title, want := range map[string]string{
		"Add a --draft flag!":   "fugaro/" + id1 + "--add-a-draft-flag",
		"  ":                    "fugaro/" + id1,
		"日本語":                   "fugaro/" + id1,
		"Fix: café menu":        "fugaro/" + id1 + "--fix-caf-menu",
		strings.Repeat("a", 60): "fugaro/" + id1 + "--" + strings.Repeat("a", 40),
		"aaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbb cc": "fugaro/" + id1 + "--aaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbbbbb",
	} {
		if got := RunBranch(id1, title); got != want {
			t.Errorf("RunBranch(%q) = %q, want %q", title, got, want)
		}
	}
}

func FuzzRunBranchSlugIsAlwaysAValidRef(f *testing.F) {
	for _, s := range []string{"", "a b", "--", "x/../y", "日本", "a.lock", "-", strings.Repeat("ab ", 50)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, title string) {
		b := RunBranch(id1, title)
		if !BranchRE.MatchString(b) || len(b) > len("fugaro/")+len(id1)+2+maxSlugLen {
			t.Fatalf("RunBranch(%q) = %q", title, b)
		}
		if id, ok := BranchRunID(b); !ok || id != id1 || !utf8.ValidString(b) {
			t.Fatalf("BranchRunID(%q) = %q, %v", b, id, ok)
		}
	})
}

func TestRunBranchSlugIsAlwaysAValidRef(t *testing.T) {
	for _, title := range []string{"", "a/../b", "x.lock", "-lead", "tail-", "@{", "a  b"} {
		if b := RunBranch(id1, title); !BranchRE.MatchString(b) {
			t.Errorf("RunBranch(%q) = %q", title, b)
		}
	}
}

func TestBranchRunIDReadsBothForms(t *testing.T) {
	for _, b := range []string{"fugaro/" + id1, "fugaro/" + id1 + "--x-y"} {
		if id, ok := BranchRunID(b); !ok || id != id1 {
			t.Errorf("BranchRunID(%q) = %q, %v", b, id, ok)
		}
	}
}

func TestBranchRERefusesADoubleSlugOrAShortID(t *testing.T) {
	for _, bad := range []string{
		"fugaro/" + id1 + "--a--b", "fugaro/" + id1 + "--", "fugaro/" + id1 + "--a-", "fugaro/" + id1 + "--A",
		"fugaro/" + id1 + "-a", "fugaro/20260926-221530-a1--x", "fugaro/" + id1 + "--a/b",
	} {
		if BranchRE.MatchString(bad) {
			t.Errorf("BranchRE accepts %q", bad)
		}
		if _, ok := BranchRunID(bad); ok {
			t.Errorf("BranchRunID accepts %q", bad)
		}
	}
}

func TestValidateAcceptsASluggedFollowUpBranch(t *testing.T) {
	s := &Spec{Version: 1, RunID: id1, Repo: "acme/app", Ref: "main", PR: 3, PreviousRun: "20260925-000000-0000", Branch: "fugaro/20260925-000000-0000--add-a-flag"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRefusesARunBranchOfAnotherRun(t *testing.T) {
	s := &Spec{Version: 1, RunID: id1, Repo: "acme/app", Ref: "main", Task: "x", RunBranch: "fugaro/" + id1 + "--x"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"fugaro/20260925-000000-0000--x", "fugaro/" + id1, "main", "fugaro/" + id1 + "--"} {
		s.RunBranch = bad
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "run_branch") {
			t.Errorf("run_branch %q: %v", bad, err)
		}
	}
}

func TestValidateRefusesARunBranchOnAFollowUp(t *testing.T) {
	s := &Spec{Version: 1, RunID: id1, Repo: "acme/app", Ref: "main", Task: "x", PR: 3, PreviousRun: "20260925-000000-0000", Branch: "fugaro/20260925-000000-0000", RunBranch: "fugaro/" + id1 + "--x"}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "run_branch") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateRefusesARunBranchOnAReview(t *testing.T) {
	for _, mode := range []string{"review", "artifact", "evaluate"} {
		s := &Spec{Version: 1, RunID: id1, Repo: "acme/app", Ref: "main", Task: "x", Mode: mode, RunBranch: "fugaro/" + id1 + "--x"}
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "run_branch") {
			t.Errorf("mode %s: err = %v", mode, err)
		}
	}
	s := &Spec{Version: 1, RunID: id1, Repo: "acme/app", Ref: "main", Task: "x", ReviewPRs: []int{3}, RunBranch: "fugaro/" + id1 + "--x"}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "run_branch") {
		t.Errorf("review_prs: err = %v", err)
	}
}
