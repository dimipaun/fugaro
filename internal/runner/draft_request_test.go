package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func draftSpec() *task.Spec {
	return &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app",
		Task: "Add a feature", Draft: true}
}

func TestDraftRunEndsDraftWithItsReason(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), draftSpec())
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusSucceeded || rec.Outcome != runstore.OutcomeDraft ||
		rec.Reason != "kept a draft on request" || !rec.DraftOnRequest || rec.FailureClass != "" {
		t.Fatalf("record = %+v", rec)
	}
	pr := onlyPR(t, h.provider)
	if !pr.Draft || !strings.Contains(pr.Body, "Kept a draft on request (`--draft`).") {
		t.Fatalf("PR = %+v", pr)
	}
}

func TestDraftRunRequestsNoReviewers(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), draftSpec())
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if pr := onlyPR(t, h.provider); len(pr.Reviewers) != 0 || len(pr.Labels) != 0 {
		t.Fatalf("a kept draft got reviewers %v and labels %v", pr.Reviewers, pr.Labels)
	}
}

func TestDraftRunThatFailsKeepsItsEnding(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), draftSpec())
	rec, err := h.run(t, implement("feature"), review("changes", 1), fixVerified, review("changes", 1))
	if err != nil || rec.Outcome != runstore.OutcomeDraft || rec.DraftOnRequest || rec.Reason == "kept a draft on request" {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

func TestDraftRunOnBitbucketMarksTheTitle(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), draftSpec())
	h.provider.NoDrafts = true
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if pr := onlyPR(t, h.provider); !strings.HasPrefix(pr.Title, gitprov.DraftPrefix) {
		t.Fatalf("title = %q", pr.Title)
	}
}

// TestDraftRunEndToEndFromALaunchedTask reads the task as the launcher stores
// it (Marshal, then the runner's own Parse), so the field travels the real wire.
func TestDraftRunEndToEndFromALaunchedTask(t *testing.T) {
	data, err := draftSpec().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	spec, err := task.Parse(data)
	if err != nil || !spec.Draft {
		t.Fatalf("parsed draft = %v, err = %v", spec != nil && spec.Draft, err)
	}
	h := newHarness(t, prCfg(t, 2, ""), spec)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeDraft || !rec.DraftOnRequest {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}
