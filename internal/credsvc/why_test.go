package credsvc

// The cause a suspension carries (contract-pause.md, "why"): the credential's
// name, the upstream status and error type, and the reset source, in one short
// closed line. It rides with the action under the stage header's rule (R24,
// F57), so a gateway of a release behind — which decodes the refusal strictly —
// meets exactly today's answer and never a member it would refuse.

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestPauseAnswerWhy is the cause the exhausted answer carries: the reset source
// each reader names is normalized onto the contract's closed set, the line names
// the credential and its upstream status and never a value, and the answer
// carries the cause exactly when it carries the action a caller that sent the
// stage meets.
func TestPauseAnswerWhy(t *testing.T) {
	t.Run("the reset source is one of the four", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			source string
			quota  bool
			want   string
		}{
			{"the 5h unified header", "Anthropic-Ratelimit-Unified-5h-Reset", false, WhySourceUnifiedHeader},
			{"the 7d unified header", "Anthropic-Ratelimit-Unified-7d-Reset", false, WhySourceUnifiedHeader},
			{"a retry-after", "Retry-After", false, WhySourceRetryAfter},
			{"the backed-off case", "backoff", false, WhySourceBackoff},
			{"a probe window", "window", false, WhySourceBackoff},
			{"no source at all", "", false, WhySourceBackoff},
			{"something this release cannot place", "X-Whatever", false, WhySourceBackoff},
			{"vertex quota", "Retry-After", true, WhySourceQuota},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := resetSourceWord(tc.source, tc.quota); got != tc.want {
					t.Errorf("the source %q (quota %v) reads as %q, want %q", tc.source, tc.quota, got, tc.want)
				}
			})
		}
	})

	t.Run("the line names the credential, the status and the source", func(t *testing.T) {
		why := usageLimitWhy("bmb", 503, "overloaded_error", "Anthropic-Ratelimit-Unified-5h-Reset", false)
		for _, want := range []string{"bmb", "503", "overloaded_error", WhySourceUnifiedHeader} {
			if !strings.Contains(why, want) {
				t.Errorf("the cause %q does not name %q", why, want)
			}
		}
		if !ValidWhy(why) {
			t.Errorf("the cause this service built is not one its own reader carries: %q", why)
		}
		if len(why) > maxWhyBytes {
			t.Errorf("the cause is %d bytes, over the bound %d", len(why), maxWhyBytes)
		}
		// An answer with no error type still names the credential and the source
		// and stays one line.
		for _, why := range []string{
			usageLimitWhy("bmb", 429, "", "Retry-After", false),
			usageLimitWhy("acct", 403, "permission_error", "", true),
		} {
			if !ValidWhy(why) {
				t.Errorf("the cause %q is not one this contract carries", why)
			}
			if strings.ContainsAny(why, "\n\r") {
				t.Errorf("the cause %q is more than one line", why)
			}
		}
	})

	t.Run("the answer carries it with the action and only for a staged caller", func(t *testing.T) {
		s := newPauses(t, nil)
		reset := s.now.Add(2 * time.Hour)
		why := usageLimitWhy("bmb", 503, "overloaded_error", "Anthropic-Ratelimit-Unified-5h-Reset", false)
		binding := &slipBinding{
			id: anIdNobodyWrote, owner: testLauncherSub, allowed: []string{testSlipCredential},
			slip: &creds.Slip{
				ID: anIdNobodyWrote, Owner: testLauncherSub, Slug: s.slug, Run: s.run,
				Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub},
			},
		}
		id := Identity{Slug: s.slug, Run: s.run, Job: s.job, JobAccount: testJobSA, JobClass: ClassRepository}

		asked := func(stage string, at time.Time) ExhaustedUntil {
			t.Helper()
			rec := httptest.NewRecorder()
			ctx := withCallSlip(context.Background(), binding)
			s.server.refuseSelection(ctx, rec, nil, id, &creds.ExhaustedUntil{At: at}, nil, stage, why)
			if rec.Code != StatusExhaustedUntil {
				t.Fatalf("the answer is %d, want the typed wait (%d): %s", rec.Code, StatusExhaustedUntil, rec.Body)
			}
			eu, ok, err := ReadExhaustedUntil(rec.Code, rec.Body.Bytes())
			if err != nil || !ok {
				t.Fatalf("the answer is not one this contract reads (ok %v): %v %s", ok, err, rec.Body)
			}
			return eu
		}

		staged := asked("implement", reset)
		if staged.Action != runstore.ActionPause || staged.Why != why {
			t.Errorf("the staged answer carries action %q and cause %q, want %q and %q", staged.Action, staged.Why, runstore.ActionPause, why)
		}
		// The cause rides with every action and not a pause alone: a halt's own
		// detail is built from it (the runner's exhaustedError.cause), so the
		// account that ran out reaches a halted run as it does a paused one. A
		// reset beyond max_pause is what the service halts for.
		halted := asked("implement", s.now.Add(48*time.Hour))
		if halted.Action != runstore.ActionHalt || halted.Why != why {
			t.Errorf("the halting answer carries action %q and cause %q, want %q and %q", halted.Action, halted.Why, runstore.ActionHalt, why)
		}
		// A gateway of a release behind decodes the refusal strictly, so a cause
		// must be absent for a caller that sent no stage (R24, F57).
		if unstaged := asked("", reset); unstaged.Why != "" {
			t.Errorf("the unstaged answer carries the cause %q, want none", unstaged.Why)
		}
	})

	t.Run("a cause rides with an action and never alone", func(t *testing.T) {
		instant := time.UnixMilli(1800000000000).UTC()
		why := usageLimitWhy("bmb", 429, "", "Retry-After", false)
		withAction := ExhaustedUntil{ResetAt: instant, Action: runstore.ActionHalt, Why: why}
		if err := withAction.checkWhy(); err != nil {
			t.Errorf("a cause with an action is refused: %v", err)
		}
		bare := ExhaustedUntil{ResetAt: instant, Why: why}
		if err := bare.checkWhy(); err == nil {
			t.Error("a cause with no action is accepted; a release-behind gateway would refuse it as an unknown member")
		}
	})
}

// TestValidWhyHoldsTheClosedShape is the writer's and the reader's one rule for a
// cause: non-empty, bounded, and one printable line, so nothing a value the
// service did not build can carry a control character into a log line, an answer
// or a run's record.
func TestValidWhyHoldsTheClosedShape(t *testing.T) {
	for _, tc := range []struct {
		name string
		why  string
		ok   bool
	}{
		{"the ordinary line", "usage limit on bmb (http 503; unified-header reset)", true},
		{"empty", "", false},
		{"two lines", "usage limit on bmb\nhttp 503", false},
		{"a control character", "usage limit on bmb \x07", false},
		{"over the bound", strings.Repeat("x", maxWhyBytes+1), false},
		{"exactly the bound", strings.Repeat("x", maxWhyBytes), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidWhy(tc.why); got != tc.ok {
				t.Errorf("ValidWhy(%q) = %v, want %v", tc.why, got, tc.ok)
			}
		})
	}
}
