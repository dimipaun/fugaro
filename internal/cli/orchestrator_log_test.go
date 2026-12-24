package cli

//fugaro:labels orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestDaemonLogStampsAndNamesEveryLine(t *testing.T) {
	var out, warn strings.Builder
	d := &orchestratorDaemon{lc: &localcfg.Config{Name: "aurora"}, id: "aurora~docs", out: &out, warn: &warn}
	d.sealOutput()
	if err := (orchestrator.LogSink{W: d.out}).Notify(context.Background(),
		orchestrator.Notification{Kind: orchestrator.NotifyRunFinished, Subject: "a1b2", Text: "ready"}); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(d.warn, "one\ntwo\n")
	for _, got := range []string{out.String(), warn.String()} {
		for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
			stamp, rest, _ := strings.Cut(line, " ")
			if at, err := time.Parse(time.RFC3339, stamp); err != nil || at.Location() != time.UTC {
				t.Errorf("line %q does not start with a UTC time", line)
			}
			if !strings.HasPrefix(rest, "aurora: ") {
				t.Errorf("line %q does not name the project", line)
			}
		}
	}
	if !strings.Contains(out.String(), "aurora: run-finished a1b2: ready\n") {
		t.Errorf("notification line: %q", out.String())
	}
}

func TestDaemonLogCollapsesRepeatsPerStep(t *testing.T) {
	var out strings.Builder
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	w := newDaemonLog("p", func() time.Time { return now }).writer(&out)
	say := func(line string) {
		t.Helper()
		out.Reset()
		fmt.Fprintln(w, line)
	}
	want := func(lines ...string) {
		t.Helper()
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(now.Format(time.RFC3339) + " p: " + l + "\n")
		}
		if out.String() != b.String() {
			t.Errorf("wrote %q, want %q", out.String(), b.String())
		}
	}
	a, b := "orchestrator p: labels of one: refused", "orchestrator p: labels of two: refused"
	say(a)
	want(a)
	say(b)
	want(b)
	// Interleaved steps do not break each other's count.
	for range 2 {
		say(a)
		want()
		say(b)
		want()
	}
	changed := "orchestrator p: labels of one: gone"
	say(changed)
	want(a+" (repeated 2 times, last at "+now.Format(time.RFC3339)+")", changed)
	say(a)
	want(a)
	// An hour on, the held count of a line nobody repeats again is written.
	held := now.Format(time.RFC3339)
	now = now.Add(time.Hour)
	say("orchestrator p: other")
	want(b+" (repeated 2 times, last at "+held+")", "orchestrator p: other")
}

func TestDaemonLogCollapsesRepeatsButNotASwitchTurnedOffAgain(t *testing.T) {
	var out strings.Builder
	d := &orchestratorDaemon{id: "p", out: &out, warn: &out}
	d.sealOutput()
	for _, on := range []bool{false, true, false} {
		d.noteOrchestratorSwitch(on)
	}
	if n := strings.Count(out.String(), "turned its orchestrator off"); n != 2 {
		t.Errorf("turned off twice, said %d times: %q", n, out.String())
	}
}
