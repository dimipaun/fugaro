package credsvc

// The pauses of 2026-12-08 (runs adb9, d00a, 6d17, 28a9) recorded no cause. The
// run's record said only that the credentials service had answered "suspended
// until <t>", and neither the record nor `fugaro diagnose` said which account
// had run out, whether it was a usage window or something else, or what else
// the chain had tried. The cause was empty because the service built its why
// only from a mark the CURRENT call wrote: a call that met an exhaustion an
// earlier call had already marked — which is every call after the first — had
// nothing to build from.
//
// These tests pin the two halves of the fix: the one line the decision writes,
// and the cause the answer carries to the run. Both are driven through the real
// forward path, because the gap was in that path and not in the decision alone.

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// pauseLine is the decision's own record as the fixture wrote it: the sentence
// a person reads, the fields beside it, and the whole line.
type pauseLine struct {
	Msg        string `json:"msg"`
	Repository string `json:"repository"`
	Run        string `json:"run"`
	Stage      string `json:"stage"`
	ResetAt    string `json:"reset_at"`
	Action     string `json:"action"`
	Tried      string `json:"tried"`
	Why        string `json:"why"`
}

// pauseLines is every pause-decision record the service wrote, read out of the
// JSON this fixture's logger is wired with. A line that is not the JSON it was
// asked for fails the test: the fixture's own wiring is what is being read.
func pauseLines(t *testing.T, logs string) []pauseLine {
	t.Helper()
	var out []pauseLine
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var rec pauseLine
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("the service's own line is not the JSON this fixture asked for: %v (%q)", err, line)
		}
		if strings.HasPrefix(rec.Msg, "credsvc: a pause was decided") {
			out = append(out, rec)
		}
	}
	return out
}

// recordLines counts the records in a buffer, for the one-audit-line rule.
func recordLines(s string) int {
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// TestAPauseNamesTheAccountThatRanOut is the incident's own case: a call meets
// an exhaustion an EARLIER call marked, so this call writes no mark and has no
// fresh usage-limit evidence. The selection still knows which credential the
// wait is for, and the answer and the decision's line must say so.
func TestAPauseNamesTheAccountThatRanOut(t *testing.T) {
	s := newPauses(t, func(sv *svc, cfg *Config) {
		cfg.Log = slog.New(slog.NewJSONHandler(sv.logs, nil))
	})
	// Ten minutes: inside the cascade's wait threshold (so the selection waits
	// for it rather than moving to the next tier) and beyond the in-job floor
	// (so the service pauses rather than holds the run in its job).
	reset := s.now.Add(10 * time.Minute)
	// The state already holds the exhaustion: this call marks nothing. Every
	// account the fixture's own admission names is marked, because a selection
	// with one usable candidate fails over to it rather than pausing — and the
	// account that ran out is the one whose reset is EARLIEST, so that the cause
	// has to name the credential the instant belongs to and not merely the first
	// of the offered list (creds.ExhaustedUntil.Earliest).
	for name, until := range map[string]time.Time{
		testAccount:                 reset,
		config.DefaultClaudeAccount: reset.Add(time.Hour),
	} {
		if _, err := s.state.UpdateMark(context.Background(), name, func(creds.Mark, bool) (creds.Mark, error) {
			return creds.Mark{State: creds.StateExhausted, Until: until}, nil
		}); err != nil {
			t.Fatalf("marking %s exhausted: %v", name, err)
		}
	}
	sl := s.claimedSlip(t, 3600, testAccount)
	resp, body := s.slipCall(t, sl, "exhausted", func(r *http.Request) {
		r.Header.Set(HeaderStage, "implement")
	})
	if resp.StatusCode != StatusExhaustedUntil {
		t.Fatalf("the answer is %d, want the typed wait (%d): %s", resp.StatusCode, StatusExhaustedUntil, body)
	}
	eu, ok, err := ReadExhaustedUntil(resp.StatusCode, body)
	if err != nil || !ok {
		t.Fatalf("the answer is not one this contract reads (ok %v): %v %s", ok, err, body)
	}
	if eu.Action != runstore.ActionPause {
		t.Fatalf("the action is %q, want %q: the fixture means to pause", eu.Action, runstore.ActionPause)
	}
	// The cause the run records and `fugaro diagnose` reads back names the
	// account that ran out, the CLASS of hold it is under and the instant it is
	// usable again. The class is the owner's own addition: a cause that named
	// the account alone still could not tell a usage window from something else.
	if eu.Why == "" {
		t.Fatal("the pause answer carries no cause: the run's record and diagnose would say only 'suspended until <t>'")
	}
	for _, want := range []string{"usage limit on " + testAccount, reset.UTC().Format(time.RFC3339)} {
		if !strings.Contains(eu.Why, want) {
			t.Errorf("the answer's cause is %q, want it to name %q", eu.Why, want)
		}
	}

	// The decision's own line: exactly one, and it names the run it was decided
	// for, the stage, the instant and every credential the selection tried with
	// the class it was dropped for.
	got := pauseLines(t, s.logs.String())
	if len(got) != 1 {
		t.Fatalf("the decision wrote %d lines, want exactly 1: %s", len(got), s.logs.String())
	}
	rec := got[0]
	if len(rec.Msg) >= 200 {
		t.Errorf("the decision's sentence is %d bytes, want under 200: %q", len(rec.Msg), rec.Msg)
	}
	for _, want := range []string{s.slug, s.run, "implement", reset.UTC().Format(time.RFC3339), testAccount + " (exhausted)"} {
		if !strings.Contains(rec.Msg, want) {
			t.Errorf("the decision's sentence %q does not name %q", rec.Msg, want)
		}
	}
	// The fields beside it are what a machine reads.
	for _, want := range []struct{ field, value string }{
		{"repository", s.slug},
		{"run", s.run},
		{"stage", "implement"},
		{"reset_at", reset.UTC().Format(time.RFC3339)},
		{"tried", config.DefaultClaudeAccount + " (exhausted), " + testAccount + " (exhausted)"},
	} {
		got := map[string]string{
			"repository": rec.Repository, "run": rec.Run, "stage": rec.Stage,
			"reset_at": rec.ResetAt, "tried": rec.Tried,
		}[want.field]
		if got != want.value {
			t.Errorf("the decision's %s = %q, want %q", want.field, got, want.value)
		}
	}
	// Never a value, and exactly one audit line (the refusal's own rule).
	if v := fakeCred(t, testAccount); strings.Contains(s.logs.String(), v) {
		t.Error("the decision's line carries the credential's value")
	}
	if n := recordLines(s.audit.String()); n != 1 {
		t.Errorf("the refusal wrote %d audit lines, want exactly 1: %s", n, s.audit.String())
	}
}

// TestAPauseCauseNamesEveryCredentialTheSelectionTried is the other half of the
// incident: the run and the operator could not see what else the chain had
// tried. A mark this call wrote names one credential and its own evidence; the
// tried list is what names the rest, and the cause carries it.
func TestAPauseCauseNamesEveryCredentialTheSelectionTried(t *testing.T) {
	s := newPauses(t, nil)
	reset := s.now.Add(10 * time.Minute)
	tried := []Tried{
		{Name: "bmb", Tier: TierA, Reason: ReasonExhausted},
		{Name: "default", Tier: TierA, Reason: ReasonNotAdmitted},
	}
	// The mark's own why is kept when the call wrote one, and the tried list
	// rides beside it.
	withMark := pauseCause(reset, tried, "usage limit on bmb")
	for _, want := range []string{"usage limit on bmb", "bmb", "default"} {
		if !strings.Contains(withMark, want) {
			t.Errorf("the cause %q does not name %q", withMark, want)
		}
	}
	// With no mark of this call's own, the cause is built from the answer's two
	// facts alone: the instant and every credential the selection tried.
	fallback := pauseCause(reset, tried, "")
	for _, want := range []string{reset.UTC().Format(time.RFC3339), "bmb", "default"} {
		if !strings.Contains(fallback, want) {
			t.Errorf("the cause %q does not name %q", fallback, want)
		}
	}
	for _, got := range []string{withMark, fallback} {
		if !ValidWhy(got) {
			t.Errorf("the cause %q is not one this contract carries (bound %d)", got, maxWhyBytes)
		}
	}
	if v := fakeCred(t, "bmb"); strings.Contains(withMark+fallback, v) {
		t.Error("the cause carries a credential's value")
	}
}

// TestTheClassOfAHoldIsReadOffItsMark pins the one thing a cause can say about
// a hold this call did not write: the class, read off the mark the instant
// belongs to. The state IS the class — exhausted is a usage limit, backed_off is
// a hold that reported no reset — so nothing is recorded beside the mark, and a
// state that is neither names no class at all rather than guessing one.
func TestTheClassOfAHoldIsReadOffItsMark(t *testing.T) {
	reset := time.Date(2026, 12, 8, 18, 59, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		mark creds.Mark
		want string
	}{
		{"an exhausted mark is a usage limit", creds.Mark{State: creds.StateExhausted, Until: reset},
			"usage limit on bmb until 2026-12-08T18:59:00Z"},
		{"a backed-off mark is a hold that named no reset", creds.Mark{State: creds.StateBackedOff, Until: reset},
			"backoff on bmb until 2026-12-08T18:59:00Z"},
		// A broken credential has no time to wait for and is never in the held
		// list, and an absent mark is a credential nothing holds.
		{"a broken mark names no class", creds.Mark{State: creds.StateBroken}, ""},
		{"an absent mark names no class", creds.Mark{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := heldWhy(tc.mark, "bmb", reset)
			if got != tc.want {
				t.Errorf("heldWhy(%v) = %q, want %q", tc.mark.State, got, tc.want)
			}
			if got != "" && !ValidWhy(pauseCause(reset, nil, got)) {
				t.Errorf("the cause built from %q is not one this contract carries (bound %d)", got, maxWhyBytes)
			}
		})
	}
}
