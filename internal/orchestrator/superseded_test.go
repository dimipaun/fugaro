package orchestrator_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	downRun    = "20261107-090000-bbbb"
	noteSecond = "lib 1.0.0-abc is superseded by 1.0.0-def; the release bump will replace it"
)

func libVersion(v string) runstore.Publication {
	return runstore.Publication{Name: "lib", Version: v, Status: runstore.PublicationPublished}
}

// supersededHarness is b's run going on the lib its running upstream a made
// first; publish is what a's record shows from then on, and edit changes b.
func supersededHarness(t *testing.T, edit func(*orchestrator.WorkItem)) (h *harness, publish func(...runstore.Publication)) {
	t.Helper()
	now := o6Now()
	a, ai := o6OpenItem("a", upRun, now, now)
	b, bi := o6OpenItem("b", downRun, now, now)
	byPublication(&b)
	bi.SpecDigest = orchestrator.SpecDigest(b)
	bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0.0-abc", Run: upRun, Repo: "owner/repo", PR: 7}}
	if edit != nil {
		edit(&b)
	}
	h = newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ai, bi}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}, {RunID: downRun, Started: true, PRNumber: 8}}
	rec := runningRecord(libVersion("1.0.0-abc"))
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return rec, nil }
	return h, func(pubs ...runstore.Publication) { rec = runningRecord(pubs...) }
}

func wantNote(t *testing.T, h *harness, want string) {
	t.Helper()
	h.step()
	if b, _ := h.state().Item("b"); b.Note != want {
		t.Fatalf("b's note is %q, want %q", b.Note, want)
	}
}

func TestSupersededNoteOnce(t *testing.T) {
	h, publish := supersededHarness(t, nil)
	wantNote(t, h, "")
	before, _ := h.state().Item("b")
	publish(libVersion("1.0.0-def"))
	wantNote(t, h, noteSecond)

	got := h.state()
	after, _ := got.Item("b")
	if orchestrator.SpecDigest(after) != orchestrator.SpecDigest(before) || after.Phase != before.Phase {
		t.Errorf("the note changed the item: %+v, was %+v", after, before)
	}
	if len(got.Decisions) != 0 || len(h.sink.got) != 0 {
		t.Errorf("the note asked a person: %+v, %+v", got.Decisions, h.sink.got)
	}
	rev := h.rev()
	wantNote(t, h, noteSecond)
	if h.rev() != rev {
		t.Error("an unchanged note was written again")
	}
}

func TestSupersededNoteFollowsAThirdVersion(t *testing.T) {
	h, publish := supersededHarness(t, nil)
	publish(libVersion("1.0.0-def"))
	wantNote(t, h, noteSecond)
	publish(libVersion("1.0.0-ghi"))
	wantNote(t, h, strings.Replace(noteSecond, "def", "ghi", 1))
}

func TestSupersededKeepsAnotherNote(t *testing.T) {
	for _, note := range []string{"ask Ann first", "read this: " + noteSecond, noteSecond + ", says Ann"} {
		h, publish := supersededHarness(t, func(w *orchestrator.WorkItem) { w.Note = note })
		publish(libVersion("1.0.0-ghi"))
		wantNote(t, h, note)
	}
}

func TestSupersededNotAfterBump(t *testing.T) {
	for name, edit := range map[string]func(*orchestrator.WorkItem){
		"bumped": func(w *orchestrator.WorkItem) {
			w.Phase, w.Bump = orchestrator.PhaseReview, &orchestrator.BumpState{Done: true, Bumped: true}
		},
		"done": func(w *orchestrator.WorkItem) { w.Phase, w.Approved = orchestrator.PhaseDone, nil },
	} {
		t.Run(name, func(t *testing.T) {
			h, publish := supersededHarness(t, edit)
			publish(libVersion("1.0.0-def"))
			wantNote(t, h, "")
		})
	}
}

// What the record holds is no newer version: nothing is said of it.
func TestSupersededNotByWhatIsNoVersion(t *testing.T) {
	failed := libVersion("1.0.0-def")
	failed.Status = runstore.PublicationFailed
	for name, pubs := range map[string][]runstore.Publication{
		"failed":        {failed},
		"missing":       {},
		"not a version": {libVersion("1.0.0\n\x1b[31mapproved")},
	} {
		t.Run(name, func(t *testing.T) {
			h, publish := supersededHarness(t, nil)
			publish(pubs...)
			wantNote(t, h, "")
		})
	}
	t.Run("an older run", func(t *testing.T) {
		h, _ := supersededHarness(t, nil)
		h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
			rec := runningRecord(libVersion("0.9.0"))
			rec.RunID = "20261107-070000-aaaa"
			return rec, nil
		}
		wantNote(t, h, "")
	})
}

// Every pair is named while the note's limit holds them, and what is left is
// still this rule's own text.
func TestSupersededNoteFitsItsLimit(t *testing.T) {
	long := func(c string) string { return "1." + strings.Repeat(c, 126) }
	now := o6Now()
	a, ai := o6OpenItem("a", upRun, now, now)
	b, bi := o6OpenItem("b", downRun, now, now.Add(time.Second))
	var pubs []runstore.Publication
	for _, name := range []string{"one", "two", "three"} {
		b.PublicationsFrom = append(b.PublicationsFrom, "a:"+name)
		bi.PublicationInputs = append(bi.PublicationInputs, orchestrator.PublicationInput{Name: name, Version: long("a"), Run: upRun})
		pubs = append(pubs, runstore.Publication{Name: name, Version: long("b"), Status: runstore.PublicationPublished})
	}
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ai, bi}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}, {RunID: downRun, Started: true}}
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return runningRecord(pubs...), nil }
	pair := func(name string) string { return name + " " + long("a") + " is superseded by " + long("b") }
	wantNote(t, h, pair("one")+", "+pair("two")+"; the release bump will replace it")
	pubs = pubs[:1]
	wantNote(t, h, pair("one")+"; the release bump will replace it")
}
