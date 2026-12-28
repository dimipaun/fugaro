package orchestrator_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestR3LaunchLinesCarryTheRun(t *testing.T) {
	for kind, change := range map[orchestrator.MergeKind]func(*orchestrator.MergeReading){
		orchestrator.MergeLaunchReview: func(r *orchestrator.MergeReading) { r.Scored, r.ReviewRun = false, "" },
		orchestrator.MergeLaunchJudge:  func(r *orchestrator.MergeReading) { r.JudgeScored, r.JudgeRun = false, "" },
	} {
		m := landable(t, o6Now(), mergeReviewRun)
		read := m.reader.reads["wi-1"]
		change(&read)
		m.reader.reads["wi-1"] = read
		m.again()
		var run string
		for _, e := range m.stub.lines {
			if orchestrator.EntryID(e.Subject, e.Transition) == orchestrator.MergeEntryID("wi-1", kind, headA) {
				run = e.RunID
			}
		}
		if run != mergeReviewRun {
			t.Errorf("%s: the line carries run %q, want %s: %+v", kind, run, mergeReviewRun, m.stub.lines)
		}
	}
}

// A reading that keeps failing is retried, then asked about once.
func TestR3FailedReadingIsBounded(t *testing.T) {
	now := o6Now()
	m := landable(t, now)
	m.reader.err = errors.New("the verify call could not be made")
	var warned []error
	m.seams.Warn = func(err error) { warned = append(warned, err) }
	act := func() error {
		_, err := m.seams.Beyond()(context.Background(), m.item("wi-1"), r3Step(escalation.CeilingAutoMerge), escalation.ReasonR2Clean, r3Read(headA))
		return err
	}
	for _, at := range []time.Time{now, now.Add(5 * time.Hour)} {
		m.setClock(at)
		if err := act(); !errors.Is(err, m.reader.err) {
			t.Fatalf("the hook ended as %v, want the read's error", err)
		}
		if len(m.state().Decisions) != 0 {
			t.Fatalf("asked %+v before the bound", m.state().Decisions)
		}
	}
	m.setClock(now.Add(7 * time.Hour))
	for range 2 {
		if err := act(); err != nil {
			t.Fatal(err)
		}
	}
	refusedAt(t, m, headA, "ladder-r3-wait-"+headA[:8], string(orchestrator.GateUnreadable))
	if len(warned) != 1 || !errors.Is(warned[0], m.reader.err) || len(m.sink.got) != 1 || len(m.host.beyond()) != 0 {
		t.Fatalf("warned %v, told %v, host %v", warned, m.sink.got, m.host.beyond())
	}
}
