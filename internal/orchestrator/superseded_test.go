package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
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
	pubs[1].Version, pubs[2].Version = long("a"), long("a")
	wantNote(t, h, pair("one")+"; the release bump will replace it")
}

// An optional note must cost a nearly full node neither a question a person
// needs nor a warning every cycle.
func TestSupersededNoteYieldsToADeadUpstream(t *testing.T) {
	// The first size leaves the notes no room at all, the second only past the
	// target every cycle warns of.
	for name, size := range map[string]int{
		"by the cap":    orchestrator.MaxStateBytes - 700,
		"by the target": orchestrator.CompactTarget - 100,
	} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			a, ai := o6OpenItem("a", upRun, now, now)
			gone := workItemOf("gone")
			gone.Phase = orchestrator.PhaseCancelled
			items, intents := []orchestrator.WorkItem{a, gone}, []orchestrator.Intent{ai}
			reports := []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}}
			for i := range 8 {
				id, run := fmt.Sprintf("b%d", i), fmt.Sprintf("20261107-09000%d-bbbb", i)
				b, bi := o6OpenItem(id, run, now, now)
				byPublication(&b)
				bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0.0-abc", Run: upRun}}
				items, intents = append(items, b), append(intents, bi)
				reports = append(reports, orchestrator.RunReport{RunID: run, Started: true})
			}
			c := workItemOf("c")
			c.Context = []string{"owner/repo@item:gone"}
			s := tickState(t, now, append(items, c), intents)
			padTo(&s, size)
			h := newHarness(t, s, now)
			h.reader.reports = reports
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
				return runningRecord(libVersion("1.0.0-def")), nil
			}
			for range 2 {
				if rep := h.step(); len(rep.Overflow) != 0 || rep.Outcome == orchestrator.CycleFailed {
					t.Fatalf("the cycle ended %q, overflow %+v", rep.Outcome, rep.Overflow)
				}
			}
			got := h.state()
			if len(got.Decisions) != 1 || itemPhase(t, got, "c") != orchestrator.PhaseBlocked {
				t.Fatalf("decisions %+v, c is %s, want the question asked", got.Decisions, itemPhase(t, got, "c"))
			}
			if b, _ := got.Item("b0"); b.Note != "" {
				t.Errorf("the note took the node's last room: %q", b.Note)
			}
		})
	}
}

func TestSupersededNoteStandsWhileAnUpstreamIsUnread(t *testing.T) {
	now := o6Now()
	a, ai := o6OpenItem("a", upRun, now, now)
	a2, a2i := o6OpenItem("a2", "20261107-080000-cccc", now, now)
	a2.Repo = "owner/second"
	b, bi := o6OpenItem("b", downRun, now, now)
	b.PublicationsFrom = []string{"a:lib", "a2:other"}
	bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0", Run: upRun}, {Name: "other", Version: "2.0", Run: upRun}}
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, a2, b}, []orchestrator.Intent{ai, a2i, bi}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true}, {RunID: a2.RunID, Started: true}, {RunID: downRun, Started: true}}
	second := func() (*runstore.Record, error) {
		return runningRecord(runstore.Publication{Name: "other", Version: "2.1", Status: runstore.PublicationPublished}), nil
	}
	read := second
	h.tick.Upstream = func(_ context.Context, repo string, _ []string) (*runstore.Record, error) {
		if repo == "owner/second" {
			return read()
		}
		return runningRecord(libVersion("1.1")), nil
	}
	const both = "lib 1.0 is superseded by 1.1, other 2.0 is superseded by 2.1; the release bump will replace it"
	wantNote(t, h, both)
	rev := h.rev()
	for name, answer := range map[string]func() (*runstore.Record, error){
		"a failed read":           func() (*runstore.Record, error) { return nil, errors.New("bucket unavailable") },
		"no record":               func() (*runstore.Record, error) { return nil, nil },
		"a run not yet published": func() (*runstore.Record, error) { return runningRecord(), nil },
	} {
		read = answer
		wantNote(t, h, both)
		if h.rev() != rev {
			t.Errorf("%s: the note was written again", name)
		}
	}
}

func TestSupersededNoteIsCleared(t *testing.T) {
	bumped := func(w *orchestrator.WorkItem) {
		w.Phase, w.Bump = orchestrator.PhaseReview, &orchestrator.BumpState{Done: true, Bumped: true}
	}
	for name, tc := range map[string]struct {
		edit func(*orchestrator.WorkItem)
		now  string
		note string
		want string
	}{
		"after a bump":                {bumped, "1.0.0-def", noteSecond, ""},
		"on the newer version":        {func(*orchestrator.WorkItem) {}, "1.0.0-abc", "lib 0.9 is superseded by 1.0.0-abc; the release bump will replace it", ""},
		"another's note after a bump": {bumped, "1.0.0-def", "ask Ann first", "ask Ann first"},
	} {
		t.Run(name, func(t *testing.T) {
			h, publish := supersededHarness(t, func(w *orchestrator.WorkItem) { tc.edit(w); w.Note = tc.note })
			publish(libVersion(tc.now))
			wantNote(t, h, tc.want)
		})
	}
}

// padTo fills s with held items until it stands at size bytes.
func padTo(s *orchestrator.State, size int) {
	for i := 0; size-orchestrator.StateBytes(*s) > 600; i++ {
		held := workItemOf(fmt.Sprintf("held-%02d", i))
		held.Phase, held.Brief = orchestrator.PhaseBlocked, "f"
		s.WorkItems = append(s.WorkItems, held)
		s.WorkItems[len(s.WorkItems)-1].Brief += strings.Repeat("f", min(size-orchestrator.StateBytes(*s), 1000))
	}
	s.WorkItems[len(s.WorkItems)-1].Brief += strings.Repeat("f", size-orchestrator.StateBytes(*s))
}

// Past the target a note may not grow, but what it says must stay true.
func TestSupersededNoteAboveTheTargetIsNeverStale(t *testing.T) {
	const end = "; the release bump will replace it"
	for name, tc := range map[string]struct{ note, lib, other, want string }{
		"a longer version":        {"lib 1.0 is superseded by 1.1" + end, "1.1.0-longer", "2.0", ""},
		"a second pair":           {"lib 1.0 is superseded by 1.1" + end, "1.1", "2.1", "lib 1.0 is superseded by 1.1" + end},
		"a longer second version": {"lib 1.0 is superseded by 1.1, other 2.0 is superseded by 2.1" + end, "1.1", "2.1.0-longer", "lib 1.0 is superseded by 1.1" + end},
	} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			a, ai := o6OpenItem("a", upRun, now, now)
			b, bi := o6OpenItem("b", downRun, now, now)
			b.PublicationsFrom, b.Note = []string{"a:lib", "a:other"}, tc.note
			bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0", Run: upRun}, {Name: "other", Version: "2.0", Run: upRun}}
			s := tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ai, bi})
			padTo(&s, orchestrator.CompactTarget+1000)
			h := newHarness(t, s, now)
			h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}, {RunID: downRun, Started: true}}
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
				return runningRecord(libVersion(tc.lib), runstore.Publication{Name: "other", Version: tc.other, Status: runstore.PublicationPublished}), nil
			}
			wantNote(t, h, tc.want)
			rev := h.rev()
			wantNote(t, h, tc.want)
			if h.rev() != rev {
				t.Error("a note that does not fit is written every cycle")
			}
		})
	}
}

// One upstream that does not tell holds back only what is said of itself.
func TestSupersededNoteNamesTheOthersWhileOneIsUnread(t *testing.T) {
	const end = "; the release bump will replace it"
	for name, tc := range map[string]struct{ note, want string }{
		"nothing said yet":     {"", "lib 1.0 is superseded by 1.1" + end},
		"both said before":     {"lib 1.0 is superseded by 1.0.5, other 2.0 is superseded by 2.1" + end, "lib 1.0 is superseded by 1.1, other 2.0 is superseded by 2.1" + end},
		"said of an older pin": {"other 1.9 is superseded by 2.0" + end, "lib 1.0 is superseded by 1.1" + end},
	} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			a, ai := o6OpenItem("a", upRun, now, now)
			a2, a2i := o6OpenItem("a2", "20261107-080000-cccc", now, now)
			a2.Repo = "owner/second"
			b, bi := o6OpenItem("b", downRun, now, now)
			b.PublicationsFrom, b.Note = []string{"a:lib", "a2:other"}, tc.note
			bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0", Run: upRun}, {Name: "other", Version: "2.0", Run: upRun}}
			h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, a2, b}, []orchestrator.Intent{ai, a2i, bi}), now)
			h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true}, {RunID: a2.RunID, Started: true}, {RunID: downRun, Started: true}}
			h.tick.Upstream = func(_ context.Context, repo string, _ []string) (*runstore.Record, error) {
				if repo == "owner/second" {
					return nil, errors.New("bucket unavailable")
				}
				return runningRecord(libVersion("1.1")), nil
			}
			wantNote(t, h, tc.want)
			rev := h.rev()
			wantNote(t, h, tc.want)
			if h.rev() != rev {
				t.Error("an unchanged note was written again")
			}
		})
	}
}

// A clear is what makes room for the question the full node refused.
func TestSupersededNoteClearMakesRoomForTheQuestion(t *testing.T) {
	now := o6Now()
	a, ai := o6OpenItem("a", upRun, now, now)
	b, bi := o6OpenItem("b", downRun, now, now)
	byPublication(&b)
	version := "1." + strings.Repeat("a", 120)
	bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: version, Run: upRun}}
	b.Note = "lib " + strings.Repeat("0", 120) + " is superseded by " + version + "; the release bump will replace it"
	gone, c := workItemOf("gone"), workItemOf("c")
	gone.Phase, c.Context = orchestrator.PhaseCancelled, []string{"owner/repo@item:gone"}
	s := tickState(t, now, []orchestrator.WorkItem{a, gone, b, c}, []orchestrator.Intent{ai, bi})
	padTo(&s, orchestrator.MaxStateBytes-100)
	h := newHarness(t, s, now)
	h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}, {RunID: downRun, Started: true}}
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
		return runningRecord(libVersion(version)), nil
	}
	if rep := h.step(); len(rep.Overflow) == 0 || len(h.state().Decisions) != 0 {
		t.Fatalf("the question fitted at once, so this proves nothing: %+v", h.state().Decisions)
	}
	if b, _ := h.state().Item("b"); b.Note != "" {
		t.Fatalf("the refused question skipped the clear: %q", b.Note)
	}
	h.step()
	if got := h.state(); len(got.Decisions) != 1 || itemPhase(t, got, "c") != orchestrator.PhaseBlocked {
		t.Fatalf("decisions %+v, c is %s, want the question asked", got.Decisions, itemPhase(t, got, "c"))
	}
}

// Near the target the first pair may not fit: the one that does is kept, and
// the text is the same whether or not the first upstream is read.
func TestSupersededNoteDropsThePairThatDoesNotFit(t *testing.T) {
	const end = "; the release bump will replace it"
	const second = "other 2.0 is superseded by 2.1" + end
	long := "1." + strings.Repeat("a", 120)
	for name, tc := range map[string]struct {
		note, lib string
		over      int // bytes past the target
	}{
		"the first is too long":       {"", long, -90},
		"the second is said above it": {second, "1.1", 1000},
	} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			a, ai := o6OpenItem("a", upRun, now, now)
			a2, a2i := o6OpenItem("a2", "20261107-080000-cccc", now, now)
			a2.Repo = "owner/second"
			b, bi := o6OpenItem("b", downRun, now, now)
			b.PublicationsFrom, b.Note = []string{"a:lib", "a2:other"}, tc.note
			bi.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0", Run: upRun}, {Name: "other", Version: "2.0", Run: upRun}}
			s := tickState(t, now, []orchestrator.WorkItem{a, a2, b}, []orchestrator.Intent{ai, a2i, bi})
			padTo(&s, orchestrator.CompactTarget+tc.over)
			h := newHarness(t, s, now)
			h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true}, {RunID: a2.RunID, Started: true}, {RunID: downRun, Started: true}}
			down := false
			h.tick.Upstream = func(_ context.Context, repo string, _ []string) (*runstore.Record, error) {
				if repo == "owner/second" {
					return runningRecord(runstore.Publication{Name: "other", Version: "2.1", Status: runstore.PublicationPublished}), nil
				}
				if down {
					return nil, errors.New("bucket unavailable")
				}
				return runningRecord(libVersion(tc.lib)), nil
			}
			wantNote(t, h, second)
			rev := h.rev()
			for range 4 {
				down = !down
				wantNote(t, h, second)
			}
			if h.rev() != rev {
				t.Error("the note is written again as the first upstream's reads fail")
			}
		})
	}
}
