package creds

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A credential whose exhaustion reported no reset time is held for a wait that
// doubles on each failed probe, to its cap (D153), and the doubling continues
// from the mark rather than restarting: the wait in force is a field, so the
// fifth failed probe is not the first again.
func TestBackoffDoublesToCap(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}

	// The first exhaustion with no reset: the initial wait, doubling from here.
	m := Exhaust(Mark{}, now, time.Time{}, set)
	if m.State != StateBackedOff {
		t.Fatalf("an exhaustion with no reset left %q; want %q", m.State, StateBackedOff)
	}
	if m.Backoff != 15*time.Minute || !m.Until.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("the first wait = %s until %s; want 15m until %s", m.Backoff, m.Until, now.Add(15*time.Minute))
	}
	if !m.Since.Equal(now) {
		t.Fatalf("the exhaustion is dated %s; want %s (it was exhausted now)", m.Since, now)
	}

	// Each failed probe doubles the wait, and the cap is where it stops: the
	// last step would be two hours and is one.
	since := now.Add(-3 * time.Hour)
	m.Since = since
	for _, want := range []time.Duration{30 * time.Minute, time.Hour, time.Hour, time.Hour} {
		m = ProbeFailed(m, now, set)
		if m.Backoff != want {
			t.Fatalf("a failed probe left a wait of %s; want %s", m.Backoff, want)
		}
		if !m.Until.Equal(now.Add(want)) {
			t.Fatalf("the wait of %s ends at %s; want %s", want, m.Until, now.Add(want))
		}
		if !m.Since.Equal(since) {
			t.Fatalf("a failed probe moved the exhaustion date to %s; want it to stay %s: the mark is the same exhaustion still being held", m.Since, since)
		}
	}

	// A wait that is already at the cap and a cap below the initial wait are
	// both bounded, never exceeded.
	if got := ProbeFailed(Mark{Backoff: 4 * time.Hour}, now, set).Backoff; got != time.Hour {
		t.Fatalf("a wait already beyond the cap doubled to %s; want the cap of 1h", got)
	}
	low := Settings{BackoffInitial: time.Hour, BackoffCap: time.Minute}
	if got := Exhaust(Mark{}, now, time.Time{}, low).Backoff; got != time.Hour {
		t.Fatalf("with a cap below the initial wait the first wait = %s; want the initial hour", got)
	}
}

// Waiting out a backed-off credential's wait is not enough: it is probed before
// real work goes to it again (C1.12), and the answer says so, because a caller
// that reads "usable in 0s" as "go" would send work to a token that failed.
func TestBackedOffMarkWaitsForProbe(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}
	m := Exhaust(Mark{}, now.Add(-16*time.Minute), time.Time{}, set)

	if m.Usable(now, set) {
		t.Fatal("a backed-off credential is usable by having waited: it needs a probe (C1.12)")
	}
	if !m.NeedsProbe(now) {
		t.Fatalf("a backed-off mark whose wait passed at %s does not report needing a probe", m.Until)
	}
	// Before its wait is out it is neither usable nor probed: probing early is
	// how a backoff becomes a retry storm.
	if m.NeedsProbe(m.Until.Add(-time.Minute)) {
		t.Fatal("a backed-off mark whose wait has not passed reports needing a probe")
	}

	// The two other states are never probe targets: an exhausted credential
	// comes back at a time, and a broken one at an operator's hand (C1.21).
	if (Mark{State: StateExhausted, Until: now}).NeedsProbe(now) {
		t.Fatal("an exhausted mark reports needing a probe")
	}
	if Break(now).NeedsProbe(now.Add(24 * time.Hour)) {
		t.Fatal("a broken mark reports needing a probe: a probe would be selecting it again (D139)")
	}

	// A successful probe clears the mark and the wait with it, so the next
	// exhaustion starts at the initial wait rather than the cap. (The control is
	// off here — noWindow — and ProbeSucceeded says below what it does when it
	// is on.)
	c := ProbeSucceeded(m, m.Until, noWindow())
	if !c.Available() || c.Backoff != 0 || !c.Until.IsZero() {
		t.Fatalf("a cleared mark = %+v; want an available one that remembers nothing", c)
	}
	if got := Exhaust(c, now, time.Time{}, set).Backoff; got != 15*time.Minute {
		t.Fatalf("the wait after a clear = %s; want the initial 15m", got)
	}
}

// A successful probe of a mark that is not backed off is a no-op, and that is
// the whole of review finding M4: a probe asks whether the wait is over for a
// credential that reported no reset, so its "yes" is no answer at all for a
// broken credential (out until the operator clears it, C1.21) or for an
// exhausted one (out until the reset it reported). A probe launched just before
// a 401 landed, or two instances answering out of order, would otherwise be the
// write that puts a refused token back in rotation.
func TestAProbeClearsOnlyABackedOffMark(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}
	broken := Break(now.Add(-time.Hour))
	exhausted := Mark{State: StateExhausted, Until: now.Add(time.Hour), Since: now}

	for _, prev := range []Mark{broken, exhausted, {}, {State: State("draining")}} {
		if got := ProbeSucceeded(prev, now, set); !reflect.DeepEqual(got, prev) {
			t.Fatalf("a successful probe of %+v left %+v; want the mark that was there", prev, got)
		}
	}
	// The broken case once more, through the service's own write: Clear is the
	// operator's, and Probe is not it.
	st := newFakeStore()
	st.setMark(a1.Name, broken)
	s := selector(st, set)
	if _, err := s.Probed(ctx, a1.Name, TierA); err != nil {
		t.Fatal(err)
	}
	if m := st.mark(a1.Name); !m.Broken() || !m.Since.Equal(broken.Since) {
		t.Fatalf("a successful probe of a broken credential left %+v; want the 401 to stand (C1.21)", m)
	}
	// And the backed-off case is the one it does write, which is what keeps this
	// test from passing on a ProbeSucceeded that does nothing at all.
	backedOff := Exhaust(Mark{}, now.Add(-16*time.Minute), time.Time{}, noWindow())
	st.setMark(a2.Name, backedOff)
	if _, err := selector(st, noWindow()).Probed(ctx, a2.Name, TierA); err != nil {
		t.Fatal(err)
	}
	if m := st.mark(a2.Name); !m.Available() {
		t.Fatalf("a successful probe of a backed-off credential left %+v; want it cleared", m)
	}
}

// With D142's first control on, a successful probe does not put a shared token
// back in rotation inside the window its exhaustion opened: the probe answers
// whether the credential works, the control answers whether the owner's donated
// quota may be spent on it again yet. Review finding M3 — without this, a probe
// fifteen minutes after an exhaustion was the way around the control that is on
// by default.
func TestAProbeInsideTheWindowLeavesTheTokenHeld(t *testing.T) {
	const window = 5 * time.Hour
	set := Settings{Window: window, BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}
	since := now.Add(-16 * time.Minute) // the exhaustion, one wait ago
	m := Exhaust(Mark{}, since, time.Time{}, set)

	// The wait has passed, so the probe is due; the window has not.
	if !m.NeedsProbe(now) {
		t.Fatal("a backed-off mark whose wait passed is not a probe target")
	}
	got := ProbeSucceeded(m, now, set)
	if got.State != StateExhausted || !got.Until.Equal(since.Add(window)) || !got.Since.Equal(since) {
		t.Fatalf("the probe's success left %+v; want the token held until %s, dated from the exhaustion", got, since.Add(window))
	}
	if got.Usable(now, set) {
		t.Fatal("the token is usable inside the window its exhaustion opened, with the control on")
	}
	// It serves again exactly when the window ends, and no probe is owed then:
	// the probe's "yes" is not dated, and the mark's answer is.
	end := since.Add(window)
	if ready, ok := got.Ready(end, set); !ok || !ready.Equal(end) || got.Usable(end, set) == false {
		t.Fatalf("at the window's end the mark = %s, %v, usable=%v; want it ready at %s", ready, ok, got.Usable(end, set), end)
	}
	if got.NeedsProbe(end) {
		t.Fatal("an exhausted mark asks for a probe: its reset is a time, not a question")
	}
	// A probe that answers *after* the window has ended does clear it, and one
	// with the control off clears it immediately: the held case above is the
	// control, not the probe's own state.
	if after := ProbeSucceeded(m, end.Add(time.Second), set); !after.Available() {
		t.Fatalf("a probe after the window left %+v; want it cleared", after)
	}
	if off := ProbeSucceeded(m, now, noWindow()); !off.Available() {
		t.Fatalf("a probe with the control off left %+v; want it cleared", off)
	}
}

// A mark that says a credential is held and carries no time at all is a node
// this release cannot read, and it must fail closed: the previous shape answered
// the zero time, which is before now, so {"state":"exhausted"} with no `until`
// read as an available credential. Review finding m1.
func TestAMarkHeldWithNoTimeFailsClosed(t *testing.T) {
	for _, m := range []Mark{
		{State: StateExhausted},
		{State: StateBackedOff},
		{State: StateExhausted, Backoff: time.Minute},
	} {
		if m.Usable(now, Settings{}) {
			t.Fatalf("a mark of %+v is usable: a hold with no time to wait for must not read as no hold", m)
		}
		if _, ok := m.Ready(now, Settings{}); ok {
			t.Fatalf("a mark of %+v is ready at some time: there is no time in it to be ready at", m)
		}
	}

	// Through a selection: the credential is not used, and the run is not told
	// to sleep either — nothing there becomes usable, so the refusal is the one
	// that needs a person.
	st := newFakeStore()
	st.setMark(a1.Name, Mark{State: StateExhausted})
	if _, _, err := selector(st, Settings{}).Select(ctx, run, []Credential{a1}); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("the selection of a mark with no time in it = %v; want the refusal that says nothing can serve", err)
	}
}

// A usage limit with no reset time that arrives while a hold is already in force
// is the same exhaustion seen again: the credential is not selected while it is
// backed off, so the only calls that can answer 429 are the ones that were in
// flight when the first one landed. N of them must leave the state one of them
// left — otherwise a burst doubles the wait once per call and walks the
// credential to its five-hour cap in a second. Review finding m2.
func TestConcurrentUsageLimitsDoNotDoubleTheWait(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: 5 * time.Hour}
	first := Exhaust(Mark{}, now, time.Time{}, set)

	// Ten copies of the same exhaustion, an instant apart, all inside the hold
	// the first one wrote.
	m := first
	for i := 0; i < 10; i++ {
		m = Exhaust(m, now.Add(time.Duration(i)*time.Second), time.Time{}, set)
		if !reflect.DeepEqual(m, first) {
			t.Fatalf("a usage limit inside the hold left %+v; want %+v: the hold in force is the first one's", m, first)
		}
	}

	// Once the hold has passed, the next one really is a fresh exhaustion: the
	// guard is the window, not an exemption from doubling.
	after := Exhaust(first, first.Until.Add(time.Second), time.Time{}, set)
	if after.Backoff != 30*time.Minute {
		t.Fatalf("a usage limit after the hold doubled to %s; want 30m", after.Backoff)
	}
	// And a reset that is reported is a reset: a credential that says when it
	// comes back is not backed off at all, whatever it was in before.
	withReset := Exhaust(first, now.Add(time.Second), now.Add(time.Hour), set)
	if withReset.State != StateExhausted || !withReset.Until.Equal(now.Add(time.Hour)) {
		t.Fatalf("a usage limit reporting a reset while backed off left %+v; want the reset to replace the wait", withReset)
	}
}

// A usage limit with no reset header arriving while an EXHAUSTED hold is in
// force leaves the hold exactly as it is — the exhausted half of the in-flight
// race above, and the half that was missing.
//
// The guard that fixed the backed-off half covered only backed_off, so this case
// fell through to ProbeFailed: a second in-flight 429 replaced the reset the
// upstream had just reported with a fifteen-minute backoff, Ready answered
// fifteen minutes for a credential four hours from coming back, and — on the
// tier that spends money, after one successful probe — the credential was handed
// back about three hours and three quarters early.
func TestAUsageLimitDoesNotDiscardAnExhaustedHold(t *testing.T) {
	set := noWindow()
	reset := now.Add(4 * time.Hour)
	held := Exhaust(Mark{}, now, reset, set)
	if held.State != StateExhausted || !held.Until.Equal(reset) {
		t.Fatalf("a 429 reporting a four-hour reset left %+v; want exhausted until %s", held, reset)
	}

	// The same limit, reported again by calls that were in flight when the reset
	// landed: a minute later, and three hours in.
	for _, at := range []time.Time{now.Add(time.Minute), now.Add(3 * time.Hour)} {
		m := Exhaust(held, at, time.Time{}, set)
		if !reflect.DeepEqual(m, held) {
			t.Fatalf("a no-reset 429 at +%s left %+v; want the hold the reset wrote, %+v", at.Sub(now), m, held)
		}
	}

	// And the time a selection answers with is the reset's.
	if at, ok := held.Ready(now, set); !ok || !at.Equal(reset) {
		t.Fatalf("the held mark's wait = %s, %v; want the reset %s", at, ok, reset)
	}

	// A reset that is reported WHILE THE HOLD STANDS does not shorten it: the
	// call that reported it was in flight when the four-hour reset landed, and
	// its one-minute answer is stale (review finding N5). On this tier the
	// window is off, so Until is the whole hold. This guard used to be about
	// the no-reset case only, and the reset branch walked around it.
	if m := Exhaust(held, now.Add(time.Minute), now.Add(time.Hour), set); !reflect.DeepEqual(m, held) {
		t.Fatalf("a 429 reporting a shorter reset left %+v; want the four-hour hold, %+v", m, held)
	}
	// A reset that lands *after* the hold is a different matter: it is the later
	// of the two answers, and the upstream's newer word replaces the older.
	if m := Exhaust(held, now.Add(time.Minute), now.Add(6*time.Hour), set); !m.Until.Equal(now.Add(6 * time.Hour)) {
		t.Fatalf("a 429 reporting a reset beyond the hold left %+v; want the later reset", m)
	}

	// Once the reset has passed the credential is in rotation again, and the
	// next no-reset 429 is a fresh exhaustion rather than a racing one.
	if m := Exhaust(held, reset.Add(time.Minute), time.Time{}, set); m.State != StateBackedOff {
		t.Fatalf("a no-reset 429 after the reset left %+v; want the first backoff", m)
	}
}

// A usage limit with no reset time reported after the hold has LAPSED is a fresh
// exhaustion — the credential is in rotation again, so the 429 is this call's own
// and not one from before the hold — and a fresh exhaustion is dated now. The
// date is what "least recently exhausted" orders by (D154) and what D142's
// window is measured from, so a fresh exhaustion that kept the previous
// exhaustion's date would put the credential at the front of the queue for the
// window it had already served. Review finding N1: this is the one line of
// Exhaust's no-reset path a mutation could delete with every other test green.
func TestAFreshUsageLimitDatesTheExhaustionNow(t *testing.T) {
	set := noWindow()
	old := now.Add(-6 * time.Hour)
	lapsed := Mark{State: StateExhausted, Until: now.Add(-time.Hour), Since: old}

	m := Exhaust(lapsed, now, time.Time{}, set)
	if m.State != StateBackedOff || m.Backoff != DefaultBackoffInitial {
		t.Fatalf("a no-reset 429 after the hold left %+v; want the first backoff of %s", m, DefaultBackoffInitial)
	}
	if !m.Since.Equal(now) {
		t.Fatalf("the fresh exhaustion is dated %s; want %s — the credential was exhausted again, it is not the old exhaustion still being held", m.Since, now)
	}

	// The held case, for contrast: a no-reset 429 inside a standing hold leaves
	// the date alone, because it is the same exhaustion seen again.
	held := Mark{State: StateExhausted, Until: now.Add(4 * time.Hour), Since: old}
	if got := Exhaust(held, now.Add(time.Minute), time.Time{}, set); !got.Since.Equal(old) {
		t.Fatalf("a no-reset 429 inside the hold dated the exhaustion %s; want it to stay %s", got.Since, old)
	}
}

// The mirror of that guard, on the probe's side of the same race: a probe
// launched while the credential was backed off can land after the credential
// answered 429 with a reset, and its failure must not shorten the hold the
// upstream just named — a four-hour reset must not become fifteen minutes.
func TestAFailedProbeDoesNotShortenAnExhaustedHold(t *testing.T) {
	set := noWindow()
	backed := Mark{State: StateBackedOff, Until: now.Add(15 * time.Minute), Backoff: 15 * time.Minute, Since: now.Add(-time.Hour)}
	held := Exhaust(backed, now, now.Add(4*time.Hour), set)

	if m := ProbeFailed(held, now.Add(time.Minute), set); !reflect.DeepEqual(m, held) {
		t.Fatalf("a failed probe a minute into a four-hour reset left %+v; want the reset, %+v", m, held)
	}

	// After the reset the credential is in rotation, and a failed probe there is
	// a fresh observation: the first wait is the right answer.
	lapsed := ProbeFailed(held, held.Until.Add(time.Minute), set)
	if lapsed.State != StateBackedOff || lapsed.Backoff != DefaultBackoffInitial {
		t.Fatalf("a failed probe after the reset left %+v; want a backoff of %s", lapsed, DefaultBackoffInitial)
	}
}

// A hold may only be extended by a later report, never shortened (review finding
// N5). The tier B settings are the ones the review reproduced it on, and the
// reason is forTier: the window is off there, so the reported reset is the whole
// of the hold and a shorter one is a shorter hold with nothing to catch it.
//
// The racing call is the same call in either shape: it was in flight when the
// hold was written, and its reset header is whatever the upstream said to it —
// arbitrarily earlier than the one the hold was written from. What must not
// happen is the credential coming back early, because a hold that can be
// shortened by a call it was already holding against is a hold that cannot be
// relied on at all.
func TestARacingResetNeverShortensAHold(t *testing.T) {
	set := Settings{}.forTier(TierB)
	reset := now.Add(4 * time.Hour)
	held := Exhaust(Mark{}, now, reset, set)
	if held.State != StateExhausted || !held.Until.Equal(reset) {
		t.Fatalf("a 429 reporting a four-hour reset on tier B left %+v; want exhausted until %s", held, reset)
	}

	// A minute later, a call already in flight reports a one-minute reset.
	at := now.Add(time.Minute)
	if m := Exhaust(held, at, at.Add(time.Minute), set); !reflect.DeepEqual(m, held) {
		t.Fatalf("a racing 429 reporting a one-minute reset left %+v; want the four-hour hold, %+v", m, held)
	}
	// The answer a selection gives is still the four hours: the token is not
	// handed back while the window the upstream named is running.
	if at, ok := held.Ready(at, set); !ok || !at.Equal(reset) {
		t.Fatalf("the racing 429 moved the hold to %s, %v; want the reset %s", at, ok, reset)
	}
	if held.Usable(now.Add(time.Hour), set) {
		t.Fatal("the token is served an hour into a four-hour hold: a racing reset shortened it")
	}

	// A report that reaches PAST the hold is the one direction a hold may move:
	// the upstream named a later time, so the hold is the later time.
	if m := Exhaust(held, at, now.Add(6*time.Hour), set); !m.Until.Equal(now.Add(6 * time.Hour)) {
		t.Fatalf("a 429 reporting a later reset left %+v; want the six-hour one", m)
	}

	// And the guarded-before-it-lapses backed-off shape is the same rule: a
	// racing reset shorter than the wait in force does not cut the wait short.
	backed := Mark{State: StateBackedOff, Until: now.Add(15 * time.Minute), Backoff: 15 * time.Minute, Since: now}
	if m := Exhaust(backed, now, now.Add(time.Minute), set); !reflect.DeepEqual(m, backed) {
		t.Fatalf("a racing 429 reporting a one-minute reset against a 15m wait left %+v; want the wait, %+v", m, backed)
	}
	// Once the wait has lapsed the credential is in rotation again, and a reset
	// reported then is a fresh observation rather than a racing one.
	lapsed := Exhaust(backed, now.Add(16*time.Minute), now.Add(20*time.Minute), set)
	if lapsed.State != StateExhausted || !lapsed.Until.Equal(now.Add(20*time.Minute)) {
		t.Fatalf("a 429 after the wait lapsed left %+v; want the reset it reported", lapsed)
	}
}

// Exhaust dates a fresh exhaustion from the moment it happened, and that date is
// load-bearing rather than bookkeeping: D142's window is measured from it
// (Ready), so a token exhausted for the second time is held for the rest of the
// window THAT exhaustion opened, not for the remains of an older one.
//
// Review finding N1: `m.Since = now` is what makes the date move on the no-reset
// path, and nothing pinned it — deleting it left the mark dated from the first
// exhaustion, whose window had already closed, so the second exhaustion was
// worth a fifteen-minute backoff and nothing else and the control's whole point
// (one exhaustion costs the token the rest of its window) was silently gone.
func TestASecondExhaustionOpensAFreshWindow(t *testing.T) {
	set := Settings{} // the policy's defaults: the control on, a five-hour window
	const window = 5 * time.Hour

	first := Exhaust(Mark{}, now, time.Time{}, set)
	if !first.Since.Equal(now) {
		t.Fatalf("the first exhaustion is dated %s; want %s", first.Since, now)
	}
	if at, ok := first.Ready(now, set); !ok || !at.Equal(now.Add(window)) {
		t.Fatalf("the first exhaustion's hold ends at %s, %v; want the window's end %s", at, ok, now.Add(window))
	}

	// The window passes, the token is in rotation again, and it is exhausted a
	// second time — with no reset header, which is the path whose date moves.
	after := now.Add(window + time.Hour)
	second := Exhaust(first, after, time.Time{}, set)
	if !second.Since.Equal(after) {
		t.Fatalf("the second exhaustion is dated %s; want %s: the window is measured from the exhaustion that opened it, and a date left over from the first one is a window that closed an hour ago", second.Since, after)
	}
	at, ok := second.Ready(after, set)
	if !ok {
		t.Fatal("the second exhaustion's hold has no end: it must be a window from the exhaustion just written")
	}
	if want := after.Add(window); !at.Equal(want) {
		t.Fatalf("the second exhaustion's hold ends at %s; want %s — the rest of the window it just opened", at, want)
	}
	if second.Usable(after.Add(window-time.Minute), set) {
		t.Fatal("the token is served inside the window the second exhaustion opened")
	}
	// The backoff the second exhaustion also carries is not the hold: it is due
	// for a probe, and the window is why the answer is hours away.
	if !second.NeedsProbe(after.Add(31 * time.Minute)) {
		t.Fatal("the second exhaustion left no wait to probe: it is a backoff as well as an exhaustion")
	}
}

// The wait doubles to its cap, and the doubling is decided before the multiply
// that could pass it: a stored backoff at the value a wrapping multiply would
// turn negative comes out at the cap, and a negative or absurd one is treated as
// the first wait rather than doubled into a longer hold. A negative wait is a
// hold that is already over, which is a credential re-probed for ever. Review
// finding m3.
func TestADoublingNeverOverflows(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}

	for _, stored := range []time.Duration{
		time.Duration(math.MaxInt64),       // the largest a value can be
		time.Duration(math.MaxInt64/2 + 1), // the smallest one whose double wraps
		set.BackoffCap,                     // exactly at the cap
		set.BackoffCap / 2,                 // and exactly at the half the check tests
	} {
		m := ProbeFailed(Mark{State: StateBackedOff, Backoff: stored, Since: now}, now, set)
		if m.Backoff != set.BackoffCap {
			t.Fatalf("a stored wait of %s doubled to %s; want the cap of %s", stored, m.Backoff, set.BackoffCap)
		}
		if !m.Until.Equal(now.Add(set.BackoffCap)) {
			t.Fatalf("a stored wait of %s left a hold ending at %s; want %s", stored, m.Until, now.Add(set.BackoffCap))
		}
	}
	// One nanosecond below the half still doubles, so the check is the half and
	// not "cap the doubling always".
	if got := ProbeFailed(Mark{State: StateBackedOff, Backoff: set.BackoffCap/2 - 1, Since: now}, now, set).Backoff; got != set.BackoffCap-2 {
		t.Fatalf("a stored wait just below the half doubled to %s; want %s", got, set.BackoffCap-2)
	}
	// A negative stored wait is not doubled into a longer hold, and not kept
	// either: it is a node this release never writes, and the first wait is the
	// protective answer.
	if got := ProbeFailed(Mark{State: StateBackedOff, Backoff: -time.Hour, Since: now}, now, set).Backoff; got != set.BackoffInitial {
		t.Fatalf("a negative stored wait doubled to %s; want the initial %s", got, set.BackoffInitial)
	}
}

// A usage limit that reports a reset is waited out until that reset, and the
// reset replaces whatever backoff was in force: the credential said when it
// comes back, and that is better information than the doubling.
func TestResetReplacesTheBackoff(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}
	backedOff := ProbeFailed(ProbeFailed(Mark{Backoff: 15 * time.Minute}, now, set), now, set)

	reset := now.Add(4 * time.Hour)
	m := Exhaust(backedOff, now, reset, set)
	if m.State != StateExhausted || !m.Until.Equal(reset) || !m.Since.Equal(now) {
		t.Fatalf("an exhaustion reporting a reset left %+v; want exhausted until %s from %s", m, reset, now)
	}
	if m.Backoff != 0 {
		t.Fatalf("the mark carries a backoff of %s beside a reported reset: the doubling is over", m.Backoff)
	}

	// A reset that is not after now is not a reset: a response whose header is
	// in the past, or is the zero time, says nothing, and the credential backs
	// off instead of being read as available.
	for _, bad := range []time.Time{time.Time{}, now, now.Add(-time.Hour)} {
		if got := Exhaust(Mark{}, now, bad, set); got.State != StateBackedOff {
			t.Fatalf("an exhaustion reporting %s left %q; want a backoff", bad, got.State)
		}
	}
}

// A 401 puts a credential out until the operator clears it (D139, C1.21), and
// nothing a busy token reports afterwards takes it off: two calls on one shared
// token can answer 401 and 429 in either order, and the 429 arriving second must
// not put a refused token back in rotation after its reset.
func TestBrokenSurvivesAUsageLimitAndAFailedProbe(t *testing.T) {
	set := Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour}
	broken := Break(now.Add(-time.Hour))

	for _, m := range []Mark{
		Exhaust(broken, now, now.Add(time.Minute), set), // a reset was reported
		Exhaust(broken, now, time.Time{}, set),          // no reset: a backoff
		ProbeFailed(broken, now, set),
	} {
		if !m.Broken() || !m.Since.Equal(broken.Since) {
			t.Fatalf("a transition on a broken mark left %+v; want the mark that was there", m)
		}
	}

	// The same two transitions through the Selector, which is how C1.11 and
	// C1.12 record them.
	st := newFakeStore()
	st.setMark(a1.Name, broken)
	s := selector(st, set)
	if _, err := s.Exhausted(ctx, a1.Name, TierA, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if m := st.mark(a1.Name); !m.Broken() {
		t.Fatalf("a usage limit recorded through the service's write left %+v; want the 401 to stand", m)
	}
	if _, err := s.ProbeFailed(ctx, a1.Name, TierA); err != nil {
		t.Fatal(err)
	}
	if m := st.mark(a1.Name); !m.Broken() {
		t.Fatalf("a failed probe recorded through the service's write left %+v; want the 401 to stand", m)
	}
	if _, _, err := s.Select(ctx, run, []Credential{a1}); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("the selection of a broken credential = %v; want the refusal that takes an operator", err)
	}

	// Cleared is the one transition that leaves it, and it is the operator's
	// (C1.21) or a successful probe's (C1.12).
	if _, err := s.Cleared(ctx, a1.Name); err != nil {
		t.Fatal(err)
	}
	if m := st.mark(a1.Name); !m.Available() {
		t.Fatalf("the clear left %+v; want available", m)
	}
}

// A state this release does not know is not usable and never becomes so by
// waiting: a node written by a newer release, or by hand, must fail closed
// rather than be read as "no hold" (the one rule Usable has beyond the four
// states).
func TestUnknownStateFailsClosed(t *testing.T) {
	m := Mark{State: State("draining"), Until: now.Add(-time.Hour)}
	if m.Usable(now, Settings{}) {
		t.Fatal("a mark in an unknown state is usable")
	}
	if m.NeedsProbe(now) {
		t.Fatal("a mark in an unknown state is a probe target")
	}
	if _, ok := m.Ready(now, Settings{}); ok {
		t.Fatal("a mark in an unknown state has a time at which it becomes usable")
	}

	// And the writers refuse it too, which is the half the readers cannot
	// cover: a mark this release cannot read must not be REWRITTEN into one it
	// can, because the hold the unknown state stands for would then be a hold
	// of this release's making — released by the next successful probe, which
	// clears a backed-off mark outright where D142's window is off (tier B).
	// Broken has exactly this guard in both writers (M4) and ProbeSucceeded
	// refuses every state but backed_off; an unknown one had neither.
	for name, got := range map[string]Mark{
		"Exhaust, with a reset the upstream reported": Exhaust(m, now, now.Add(time.Hour), Settings{}),
		"Exhaust, with no reset (the backoff case)":   Exhaust(m, now, time.Time{}, Settings{}),
		"ProbeFailed": ProbeFailed(m, now, Settings{}),
	} {
		if !reflect.DeepEqual(got, m) {
			t.Errorf("%s on an unknown state left %+v; want the node untouched (%+v)", name, got, m)
		}
	}
	// The chain the reviewer measured, end to end: no sequence of the writers
	// this release has turns the node into an available credential. The tiers
	// are here because forTier is what decides whether D142's window is in
	// force, and the reviewer's reading turned on it: on tier B the window is
	// off, so a successful probe would have cleared the fabricated backoff
	// outright.
	for _, tier := range []Tier{TierA, TierB} {
		for _, base := range []Settings{{}, noWindow()} {
			set := base.forTier(tier)
			after := ProbeSucceeded(ProbeFailed(Exhaust(m, now, time.Time{}, set), now, set), now, set)
			if after.Usable(now, set) {
				t.Errorf("an unknown state became usable through the writers (tier %v, %+v): %+v", tier, base, after)
			}
		}
	}
}

// The zero mark and an explicitly available one are the same credential: no
// reader has to tell a node that was never written from one that says
// available, and both are ready now.
func TestZeroMarkIsAvailable(t *testing.T) {
	for _, m := range []Mark{{}, {State: StateAvailable}, Cleared()} {
		if !m.Usable(now, Settings{}) || !m.Available() {
			t.Fatalf("a mark of %+v is not available", m)
		}
		if at, ok := m.Ready(now, Settings{}); !ok || !at.Equal(now) {
			t.Fatalf("a mark of %+v is ready at %s, %v; want now", m, at, ok)
		}
	}
}

// A reset the upstream reported is a fact about the token, and D142's window is
// a floor under the hold rather than a ceiling over it: an exhaustion whose
// reset is ten hours out is held for ten hours, and the control's window does
// not shorten that to its own end. This is the direction no other test in the
// package exercises -- they use noWindow(), or an Until equal to Since+Window --
// and it is what Ready's `end.After(at)` guard exists for: with the comparison
// read the other way (or dropped for the window), the mark would read usable
// hours before the upstream said it was, which is the M3 fail-open this file's
// comment forbids, with the reported reset as its subject.
//
// Mutation (replace the guard's condition with `true`, so the window always
// wins): this fails, and every other test in the package still passes.
func TestAWindowNeverShortensAReportedReset(t *testing.T) {
	const window = time.Hour
	set := Settings{Window: window, BackoffCap: window}
	since := now.Add(-time.Minute)
	reset := now.Add(10 * time.Hour)
	m := Exhaust(Mark{}, since, reset, set)
	if m.State != StateExhausted || !m.Until.Equal(reset) {
		t.Fatalf("the exhaustion left %+v; want it held until the reset it reported, %s", m, reset)
	}

	at, ok := m.Ready(now, set)
	if !ok || !at.Equal(reset) {
		t.Fatalf("Ready = %s, %v; want the reported reset %s: the window (%s from %s) is a floor under the hold, not a ceiling over it", at, ok, reset, window, since)
	}
	if m.Usable(now, set) || m.Usable(reset.Add(-time.Second), set) {
		t.Fatal("a token whose upstream said it was out for ten hours is usable before then")
	}
	if !m.Usable(reset, set) {
		t.Fatal("the token is not usable at the reset its upstream reported")
	}
	// And a hold the window does reach is still the window's: the guard's two
	// sides are both live, so this is not a test that passes because the window
	// is ignored.
	inside := Exhaust(Mark{}, since, now.Add(time.Minute), set)
	if at, _ := inside.Ready(now, set); !at.Equal(since.Add(window)) {
		t.Fatalf("a reset inside the window = %s; want the window's end %s", at, since.Add(window))
	}
}

// ---------------------------------------------------------------------------
// A Bitbucket token's status (T6, D2356)
// ---------------------------------------------------------------------------

// tokenStatusStore is the store the token statuses are read and written through,
// checked here rather than left to the first caller that wires one.
var _ TokenStatusStore = (*RTDBStore)(nil)

// A Bitbucket token's hold, its identity and its count are one node of their
// OWN, under a subtree the cascade's marks are not in, and the read has the
// discipline the marks' read has: a node this release cannot model stops it.
//
// The subtree is the whole point of the type. The readers of creds/marks —
// `fugaro accounts`, `fugaro doctor`, the review path — present what they read
// there as the cascade's model credentials, so a Bitbucket token named `ci`
// written among them would be read as the model account `ci`.
func TestBitbucketTokenStatusSubtree(t *testing.T) {
	db := newFakeDB()
	st := &RTDBStore{DB: db}
	name := "bitbucket-token--ci"

	// The add-time check's own write: the identity it proved, when, and the
	// hold a 401 left beside them.
	tok := TokenVerified(TokenBroken(TokenStatus{}, now), now.Add(-time.Hour), "uuid-ci")
	got, err := st.UpdateTokenStatus(ctx, name, func(TokenStatus, bool) (TokenStatus, error) {
		return tok, nil
	})
	if err != nil {
		t.Fatalf("writing a Bitbucket token's status: %v", err)
	}
	if got.State != StateBroken || !got.VerifiedAt.Equal(now.Add(-time.Hour)) || got.Identity != "uuid-ci" {
		t.Fatalf("the status written = %+v; want the broken hold, the identity and its date", got)
	}

	// It is one node of its own, under a path of its own, and the marks subtree
	// holds nothing of it.
	if _, ok := db.nodes[PathTokenStatus(name)]; !ok {
		t.Fatalf("the status of %q is not at %s: it is at %v", name, PathTokenStatus(name), keysOfMap(db.nodes))
	}
	if !strings.HasPrefix(PathTokenStatus(name), pathTokens+"/") {
		t.Fatalf("PathTokenStatus(%q) = %q; want it under %q", name, PathTokenStatus(name), pathTokens)
	}
	if _, ok := db.nodes[PathMark(name)]; ok {
		t.Fatalf("a Bitbucket token's status was written under the cascade's marks: %s", PathMark(name))
	}

	// The read gives back the name and every part of the status.
	all, err := st.TokenStatuses(ctx)
	if err != nil {
		t.Fatalf("reading the Bitbucket tokens' statuses: %v", err)
	}
	back, ok := all[name]
	if !ok {
		t.Fatalf("the status of %q came back under the keys %v", name, keysOfMap(all))
	}
	if back.State != StateBroken || back.Identity != "uuid-ci" || back.Count != 0 {
		t.Fatalf("the status read as %+v; want the one that was written", back)
	}

	// A second token is its own node, so one token's status is never read as
	// another's.
	other := "bitbucket-token--build"
	if _, err := st.UpdateTokenStatus(ctx, other, func(TokenStatus, bool) (TokenStatus, error) {
		return TokenThrottled(TokenStatus{}, now, now.Add(time.Minute), Settings{}), nil
	}); err != nil {
		t.Fatalf("writing a second token's status: %v", err)
	}
	all, err = st.TokenStatuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[other].State != StateExhausted || all[name].State != StateBroken {
		t.Fatalf("the statuses read as %v; want the two that were written", all)
	}

	// The discipline the marks' read has, on this subtree: a node this release
	// cannot model, and a key that is not the canonical escaping of a name,
	// both stop the read rather than being read as a usable token.
	db2 := newFakeDB()
	db2.nodes[pathTokens] = json.RawMessage(`"a string, not the subtree"`)
	if _, err := (&RTDBStore{DB: db2}).TokenStatuses(ctx); err == nil {
		t.Fatal("a tokens subtree that is not an object read as no tokens at all")
	}
	db3 := newFakeDB()
	db3.put(PathTokenStatus(name), map[string]any{"state": "broken", "unmodelled": true})
	if _, err := (&RTDBStore{DB: db3}).TokenStatuses(ctx); err == nil {
		t.Fatal("a token status carrying a member this release does not model was read as one")
	}
	db4 := newFakeDB()
	db4.nodes[pathTokens] = json.RawMessage(`{"%zz": {"state": "broken"}}`)
	if _, err := (&RTDBStore{DB: db4}).TokenStatuses(ctx); err == nil {
		t.Fatal("a token status keyed by something that is not an escaped name read as a token")
	}

	// An empty name is a programming error rather than a node.
	func() {
		defer func() {
			if recover() == nil {
				t.Error("an empty token name did not panic")
			}
		}()
		PathTokenStatus("")
	}()
}

// The red step: a Bitbucket token named `ci` marked broken is not the model
// account `ci` marked broken, and no reader of the cascade's marks ever sees it.
//
// The two live side by side here, under one name, and each reader is given
// exactly its own: `Marks` — what `fugaro accounts`, `fugaro doctor` and the
// review path read — answers the model account and never the token, and
// `TokenStatuses` answers the token and never the account.
func TestModelMarkReadersNeverSeeABitbucketToken(t *testing.T) {
	db := newFakeDB()
	st := &RTDBStore{DB: db}
	const name = "ci"

	if _, err := st.UpdateTokenStatus(ctx, name, func(TokenStatus, bool) (TokenStatus, error) {
		return TokenBroken(TokenStatus{Identity: "uuid-ci"}, now), nil
	}); err != nil {
		t.Fatalf("marking the Bitbucket token broken: %v", err)
	}

	marks, err := st.Marks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := marks[name]; ok {
		t.Fatalf("a reader of the cascade's marks reads the Bitbucket token %q as %+v: a broken repository token would be shown as a broken model account", name, m)
	}
	if len(marks) != 0 {
		t.Fatalf("the cascade's marks hold %v after only a Bitbucket token was marked", keysOfMap(marks))
	}

	// And the other direction, with both written for one name.
	if _, err := st.UpdateMark(ctx, name, func(Mark, bool) (Mark, error) {
		return Mark{State: StateAvailable}, nil
	}); err != nil {
		t.Fatal(err)
	}
	marks, err = st.Marks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := marks[name]; !ok || !m.Available() {
		t.Fatalf("the model account %q reads as %+v; want the available mark it was given", name, m)
	}
	tokens, err := st.TokenStatuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok, ok := tokens[name]; !ok || tok.State != StateBroken || tok.Identity != "uuid-ci" {
		t.Fatalf("the Bitbucket token %q reads as %+v; want the broken hold it was given, untouched by the model account's mark", name, tok)
	}
}

// The model credentials' own marks are what they were: the same four members on
// the wire, the same algebra, and D142's window still theirs.
//
// It is written because T6 generalises the state's NAME (a token's name is a
// namespace of its own beside the accounts') and the temptation is to generalise
// the state with it — a shared mark that dropped D142's window for everyone, or
// a token's throttle that kept it. Both directions are pinned here: the window
// holds a shared model token for the rest of it, and a Bitbucket token's
// throttle is its Retry-After and nothing more.
func TestModelCredentialMarksUnchanged(t *testing.T) {
	b, err := json.Marshal(Mark{State: StateExhausted, Until: now, Since: now, Backoff: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		t.Fatal(err)
	}
	want := []string{"state", "until", "since", "backoff"}
	if len(members) != len(want) {
		t.Fatalf("a mark's members on the wire = %v; want exactly %v: a field never changes meaning", keysOfMap(members), want)
	}
	for _, k := range want {
		if _, ok := members[k]; !ok {
			t.Errorf("a mark's members on the wire = %v; want %v among them", keysOfMap(members), k)
		}
	}

	// D142's first control is on by default, and an exhaustion under it holds
	// the shared token for the rest of the window its exhaustion opened.
	window := Settings{Window: 5 * time.Hour, BackoffCap: 5 * time.Hour}
	since := now.Add(-time.Minute)
	m := Exhaust(Mark{}, since, now.Add(time.Minute), window)
	if at, ok := m.Ready(now, window); !ok || !at.Equal(since.Add(5*time.Hour)) {
		t.Fatalf("a shared model token exhausted inside its window is ready at %s, %v; want the window's end %s", at, ok, since.Add(5*time.Hour))
	}
	// A successful probe does not put it back in rotation inside that window.
	p := ProbeSucceeded(Mark{State: StateBackedOff, Since: since, Backoff: time.Minute, Until: now}, now, window)
	if p.State != StateExhausted || !p.Until.Equal(since.Add(5*time.Hour)) {
		t.Fatalf("a successful probe with the control on left %+v; want it held until the window's end", p)
	}

	// A Bitbucket token's 429 is the upstream's own limit and its Retry-After is
	// the whole answer: the same settings that hold a model token for five hours
	// hold this one for the minute Bitbucket named.
	throttled := TokenThrottled(TokenStatus{}, now, now.Add(time.Minute), window)
	if throttled.State != StateExhausted || !throttled.Until.Equal(now.Add(time.Minute)) {
		t.Fatalf("a throttled Bitbucket token = %+v; want it held until the Retry-After Bitbucket named", throttled)
	}
	// A token's hold is read as State and Until — the contract's plain fields —
	// and not through the model credentials' Settings-aware algebra: D142's
	// window has no subject on a Bitbucket token, so a reader that handed the
	// project's model settings to Ready would hold this token for the window
	// again. With the control off, which is the token's own reading of it, the
	// minute is the whole of the answer.
	if at, ok := throttled.Ready(now, noWindow()); !ok || !at.Equal(now.Add(time.Minute)) {
		t.Fatalf("the throttled token is ready at %s, %v; want the minute Bitbucket named", at, ok)
	}
	// And the same settings are what the write is handed, which is not the same
	// statement: the hold on this token has lapsed — a State and an Until an
	// hour in the past, which is the whole of what a reader of a token's hold
	// reads — so the 429 arriving now is a fresh exhaustion and the minute it
	// named replaces the date. Handed the window, Exhaust would read that lapsed
	// hold as still in force (Ready measures it from Since), find the minute
	// earlier than the window's end, and discard the reset Bitbucket had just
	// named: the token would come out of a fresh 429 carrying the hour-old Until
	// and read as usable.
	lapsed := TokenStatus{Mark: Mark{State: StateExhausted, Until: now.Add(-time.Hour), Since: now.Add(-2 * time.Hour)}}
	renewed := TokenThrottled(lapsed, now, now.Add(time.Minute), window)
	if renewed.State != StateExhausted || !renewed.Until.Equal(now.Add(time.Minute)) || !renewed.Since.Equal(now) {
		t.Fatalf("a 429 on a token whose hold had lapsed left %+v; want it exhausted until the minute Bitbucket named, dated now", renewed)
	}
	// A 429 that named no reset is the backed-off case, through the same
	// doubling wait a failed probe leaves (D153).
	noReset := TokenThrottled(TokenStatus{}, now, time.Time{}, Settings{BackoffInitial: 15 * time.Minute, BackoffCap: time.Hour})
	if noReset.State != StateBackedOff || noReset.Backoff != 15*time.Minute || !noReset.Until.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("a 429 naming no reset left %+v; want a backed-off token waiting 15m", noReset)
	}
	if !noReset.NeedsProbe(now.Add(15 * time.Minute)) {
		t.Fatal("a backed-off Bitbucket token whose wait passed does not report needing a probe")
	}
	// A 401 is broken and out until an operator clears it, and neither a 429 nor
	// a successful probe puts it back — the rule the model marks already have.
	broken := TokenThrottled(TokenBroken(TokenStatus{}, now), now, now.Add(time.Hour), window)
	if broken.State != StateBroken {
		t.Fatalf("a 429 on a broken Bitbucket token left %+v; want it broken still", broken)
	}
	if got := TokenSucceeded(broken, now, window); got.State != StateBroken {
		t.Fatalf("a successful probe cleared a broken Bitbucket token: %+v", got)
	}
	if got := TokenSucceeded(noReset, noReset.Until, window); !got.Available() {
		t.Fatalf("a successful probe of a backed-off Bitbucket token left %+v; want it back in service", got)
	}
	// A probe that proved nothing doubles the wait and leaves the exhaustion's
	// date where it was, which is the model probe's own answer (ProbeFailed): a
	// 5xx is the same exhaustion still being held rather than a fresh one, so a
	// token backed off for hours does not come out of it looking like one
	// exhausted a moment ago — which is what D154's "least recently exhausted"
	// orders by.
	held := TokenStatus{Mark: Mark{State: StateBackedOff, Until: now, Backoff: time.Hour, Since: now.Add(-4 * time.Hour)}}
	unproven := TokenUnproven(held, now, window)
	if unproven.State != StateBackedOff || unproven.Backoff != 2*time.Hour || !unproven.Since.Equal(now.Add(-4*time.Hour)) {
		t.Fatalf("a probe that proved nothing left %+v; want the wait doubled with the date of the exhaustion it belongs to", unproven)
	}
	// The same write landing on an exhausted hold, which is what a probe in
	// flight when a 429 arrived produces: with the window in the answer, that
	// lapsed exhaustion would read as still in force and swallow the probe's
	// failure, leaving the token on a date in the past — which is the state a
	// reader of a token reads as usable.
	raced := TokenStatus{Mark: Mark{State: StateExhausted, Until: now.Add(-time.Hour), Since: now.Add(-2 * time.Hour)}}
	after := TokenUnproven(raced, now, window)
	if after.State != StateBackedOff || !after.Until.Equal(now.Add(DefaultBackoffInitial)) || !after.Since.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("a probe that proved nothing on an exhausted token left %+v; want the first wait, dated with the exhaustion it belongs to", after)
	}

	// Nothing above moved a model mark, and the store still writes the marks
	// where selection reads them.
	db := newFakeDB()
	st := &RTDBStore{DB: db}
	if _, err := st.UpdateMark(ctx, a1.Name, func(Mark, bool) (Mark, error) { return Break(now), nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := db.nodes[PathMark(a1.Name)]; !ok {
		t.Fatalf("a model mark is not at %s", PathMark(a1.Name))
	}
	marks, err := st.Marks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := marks[a1.Name]; !ok || !m.Broken() {
		t.Fatalf("the model mark of %q read as %+v; want it broken", a1.Name, m)
	}
}

// keysOfMap is the keys of a subtree the tests above name in a failure, so a
// read that answers under an unexpected key says which key it was.
func keysOfMap[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestTokenReplacedClearsBrokenOnly(t *testing.T) {
	at := now.Add(time.Minute)
	got := TokenReplaced(TokenBroken(TokenStatus{Count: 3}, now), at, "uuid-ci")
	if got.State != StateAvailable || !got.VerifiedAt.Equal(at) || got.Identity != "uuid-ci" || got.Count != 3 {
		t.Fatalf("a broken token replaced = %+v; want available, verified now, count kept", got)
	}
	held := TokenThrottled(TokenStatus{}, now, now.Add(time.Hour), Settings{})
	if got := TokenReplaced(held, at, "uuid-ci"); got.State != held.State || !got.Until.Equal(held.Until) {
		t.Fatalf("a throttle hold = %+v after a replace; want it left alone (%+v)", got, held)
	}
}

func TestTokenStatusProbeStillCannotClearBroken(t *testing.T) {
	broken := TokenBroken(TokenStatus{}, now)
	if got := TokenSucceeded(broken, now.Add(time.Hour), Settings{}); got.State != StateBroken {
		t.Fatalf("a probe's yes left %q; want broken", got.State)
	}
	if got := TokenVerified(broken, now.Add(time.Hour), "uuid-ci"); got.State != StateBroken {
		t.Fatalf("TokenVerified left %q; want broken", got.State)
	}
}
