package task

import (
	"strings"
	"testing"
)

const resumeRun = "20260926-221530-a1b2"

func resumeSpec() *Spec {
	return &Spec{Version: 1, RunID: "20260927-090000-c3d4", Repo: "acme/app", Ref: "main", Task: "carry it on",
		Branch: "fugaro/" + resumeRun, PreviousRun: resumeRun, Resumes: resumeRun}
}

func TestResumeTaskWithoutPR(t *testing.T) {
	if err := resumeSpec().Validate(); err != nil {
		t.Fatalf("a resume with no pull request: %v", err)
	}
}

func TestResumeTaskWithPRUnchanged(t *testing.T) {
	s := resumeSpec()
	s.PR = 7
	if err := s.Validate(); err != nil {
		t.Fatalf("a resume with a pull request: %v", err)
	}
	s.PR = -1
	if err := s.Validate(); err == nil {
		t.Fatal("a negative pr validated")
	}
}

func TestResumeTaskStillNeedsBranchAndPrevious(t *testing.T) {
	for name, edit := range map[string]func(*Spec){
		"no branch":       func(s *Spec) { s.Branch = "" },
		"no previous_run": func(s *Spec) { s.PreviousRun = "" },
		"other previous":  func(s *Spec) { s.PreviousRun = "20260925-000000-0000" },
		"nothing":         func(s *Spec) { s.Branch, s.PreviousRun = "", "" },
	} {
		s := resumeSpec()
		edit(s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: validated", name)
		}
	}
}

func TestNonResumeFollowUpStillNeedsPR(t *testing.T) {
	s := resumeSpec()
	s.Resumes = ""
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("Validate() = %v, want the set-together refusal", err)
	}
}
