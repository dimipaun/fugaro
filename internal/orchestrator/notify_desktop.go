// Desktop notifications on a Mac (docs/orchestrator-reliability/spec.md §11):
// one per incident, and none for a dead daemon, which cannot send it (R2).

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"time"
)

// DesktopSink passes every notification to Next and shows a desktop
// notification for what a person has to act on.
type DesktopSink struct {
	Next  Notifier
	GOOS  string // anything but "darwin" shows nothing
	Title string
	// Run runs the command; nil is the real one.
	Run func(ctx context.Context, name string, args ...string) error

	// Breaker incidents only: a cycle says each other event once, and the same
	// id again is a new one.
	// shortcut: kept in memory, so a restarted daemon may repeat a breaker
	// still open once the set is stored (HL1); keep them in the store then if
	// that is noticed.
	told map[string]bool
}

// Notify forwards n, and shows it if a person has to act.
func (s *DesktopSink) Notify(ctx context.Context, n Notification) error {
	var next error
	if s.Next != nil {
		next = s.Next.Notify(ctx, n)
	}
	switch n.Kind {
	case NotifyDecisionNeeded, NotifyCycleBlocked, NotifyPauseHalted:
		return errors.Join(next, s.show(ctx, "", n.Line()))
	}
	return next
}

// Breakers shows each breaker that is still not closed after a probe failed:
// its cool-off has then doubled.
func (s *DesktopSink) Breakers(ctx context.Context, set BreakerSet) error {
	var errs []error
	for _, dep := range slices.Sorted(maps.Keys(set)) {
		b := set[dep]
		if time.Duration(b.CoolOffSeconds)*time.Second <= depCoolOffFirst {
			continue
		}
		text := fmt.Sprintf("the %s breaker is still open: %s", dep, b.LastError)
		// OpenedAt names the incident: a breaker that closed and opened again
		// is a new one.
		key := fmt.Sprintf("breaker/%s/%d", dep, b.OpenedAt.UnixNano())
		errs = append(errs, s.show(ctx, key, cleanLine(text, maxNotifyLineRunes)))
	}
	return errors.Join(errs...)
}

// show posts a notification, once per key unless it is empty. A post that
// failed is not tried again.
func (s *DesktopSink) show(ctx context.Context, key, text string) error {
	if s.GOOS != "darwin" || s.told[key] {
		return nil
	}
	if key != "" {
		if s.told == nil {
			s.told = map[string]bool{}
		}
		s.told[key] = true
	}
	run := s.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) error {
			return exec.CommandContext(ctx, name, args...).Run()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// The text is an argument of a fixed script, never part of it: it carries
	// words from outside, which AppleScript would otherwise run.
	if err := run(ctx, "/usr/bin/osascript",
		"-e", "on run argv",
		"-e", "display notification (item 1 of argv) with title (item 2 of argv)",
		"-e", "end run",
		"--", text, s.Title); err != nil {
		return fmt.Errorf("orchestrator: the desktop notification was not shown: %w", err)
	}
	return nil
}
