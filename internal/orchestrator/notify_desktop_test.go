package orchestrator

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func desktopSink(goos string, calls *[][]string) *DesktopSink {
	return &DesktopSink{Next: LogSink{W: io.Discard}, GOOS: goos, Title: "Fugaro demo",
		Run: func(_ context.Context, name string, args ...string) error {
			*calls = append(*calls, append([]string{name}, args...))
			return nil
		}}
}

func TestDesktopNotifyOncePerIncident(t *testing.T) {
	var calls [][]string
	s, ctx := desktopSink("darwin", &calls), context.Background()
	opened := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	set := func(coolOff int, at time.Time) BreakerSet {
		return BreakerSet{"github": {State: string(DepOpen), CoolOffSeconds: coolOff, OpenedAt: at}}
	}
	count := func(want int, step string) {
		t.Helper()
		if len(calls) != want {
			t.Fatalf("%s: %d notifications, want %d: %v", step, len(calls), want, calls)
		}
	}

	_ = s.Breakers(ctx, set(30, opened))
	count(0, "open before its first probe")
	_ = s.Breakers(ctx, set(60, opened))
	_ = s.Breakers(ctx, set(120, opened))
	count(1, "still open after probes")
	_ = s.Breakers(ctx, set(60, opened.Add(time.Hour)))
	count(2, "a later incident")

	for _, n := range []Notification{
		{Kind: NotifyRunFinished, Subject: "r1"},
		{Kind: NotifyMergedNeedsReview, Subject: "r1"},
		{Kind: NotifyRunPaused, Subject: "r1"},
		{Kind: NotifyDecisionNeeded, Subject: "q1"},
		// The same id again is a new incident: an item blocked again, or the
		// same id in two plan nodes.
		{Kind: NotifyDecisionNeeded, Subject: "q1"},
		{Kind: NotifyCycleBlocked, Subject: "item", Text: "in plan a"},
		{Kind: NotifyCycleBlocked, Subject: "item", Text: "in plan b"},
		{Kind: NotifyPauseHalted, Subject: "r2"},
	} {
		if err := s.Notify(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	count(7, "items that need a person")

	var other [][]string
	off := desktopSink("linux", &other)
	_ = off.Breakers(ctx, set(60, opened))
	_ = off.Notify(ctx, Notification{Kind: NotifyDecisionNeeded, Subject: "q1"})
	if len(other) != 0 {
		t.Fatalf("off macOS: %v", other)
	}
}

func TestDesktopNotifyFixedArguments(t *testing.T) {
	var calls [][]string
	s := desktopSink("darwin", &calls)
	hostile := "-e\ndo shell script \"id\""
	if err := s.Notify(context.Background(), Notification{Kind: NotifyDecisionNeeded, Subject: "q", Text: hostile}); err != nil {
		t.Fatal(err)
	}
	got := calls[0]
	want := []string{"/usr/bin/osascript",
		"-e", "on run argv",
		"-e", "display notification (item 1 of argv) with title (item 2 of argv)",
		"-e", "end run", "--"}
	if len(got) != len(want)+2 || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("command = %q", got)
	}
	if text := got[len(want)]; strings.Contains(text, "\n") || !strings.Contains(text, "do shell script") {
		t.Fatalf("text = %q", text)
	}
	if got[len(want)+1] != "Fugaro demo" {
		t.Fatalf("title = %q", got[len(want)+1])
	}
}
