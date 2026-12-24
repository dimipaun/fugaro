package orchestrator

import (
	"encoding/json"
	"testing"
	"time"
)

var depT0 = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func wantWait(t *testing.T, b DepBreaker, now time.Time, coolOff time.Duration) {
	t.Helper()
	if w := b.RetryAt.Sub(now); b.State != DepOpen || w > coolOff || w <= coolOff*4/5 {
		t.Fatalf("state %q, wait %v, want open for about %v", b.State, w, coolOff)
	}
}

func TestDepBreakerOpensProbesAndCloses(t *testing.T) {
	var b DepBreaker
	if !b.Allow(depT0) {
		t.Fatal("a new breaker holds calls")
	}
	b.Fail(depT0, time.Time{}, false)
	wantWait(t, b, depT0, 30*time.Second)
	if b.Allow(depT0.Add(time.Second)) {
		t.Fatal("an open breaker let a call through")
	}
	now := b.RetryAt
	if !b.Allow(now) || b.State != DepHalfOpen {
		t.Fatalf("no probe at the retry time: %+v", b)
	}
	if b.Allow(now) {
		t.Fatal("a second probe")
	}
	b.Succeed()
	if b != (DepBreaker{}) || !b.Allow(now) {
		t.Fatalf("a good probe left %+v", b)
	}
}

func TestDepBreakerDoublesToTheMaximum(t *testing.T) {
	var b DepBreaker
	now := depT0
	for _, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		b.Fail(now, time.Time{}, false)
		wantWait(t, b, now, want)
		now = b.RetryAt
		if !b.Allow(now) {
			t.Fatal("no probe")
		}
	}
}

func TestDepBreakerLateFailureDoesNotDouble(t *testing.T) {
	var b DepBreaker
	b.Fail(depT0, time.Time{}, false)
	before := b
	b.Fail(depT0.Add(time.Second), time.Time{}, false)
	if b != before {
		t.Fatalf("a call already in flight moved the breaker: %+v", b)
	}
}

func TestDepBreakerServerRetryTimeWins(t *testing.T) {
	var b DepBreaker
	at := depT0.Add(time.Hour)
	b.Fail(depT0, at, false)
	if !b.RetryAt.Equal(at) {
		t.Fatalf("retry at %v, want %v", b.RetryAt, at)
	}
	b.Fail(depT0, at.Add(time.Minute), false)
	if !b.RetryAt.Equal(at.Add(time.Minute)) {
		t.Fatal("a later server time from a call in flight was dropped")
	}
	b = DepBreaker{}
	b.Fail(depT0, depT0.Add(time.Second), true)
	if !b.RetryAt.Equal(depT0.Add(time.Second)) {
		t.Fatal("a shorter server time did not win")
	}
}

func TestDepBreakerPermissionProbesAtTheMaximum(t *testing.T) {
	var b DepBreaker
	b.Fail(depT0, time.Time{}, true)
	wantWait(t, b, depT0, 15*time.Minute)

	b = DepBreaker{}
	b.Fail(depT0, time.Time{}, false)
	b.Fail(depT0, time.Time{}, true)
	wantWait(t, b, depT0, 15*time.Minute)
}

func TestDepBreakerLostProbeIsReplaced(t *testing.T) {
	var b DepBreaker
	b.Fail(depT0, time.Time{}, false)
	now := b.RetryAt
	b.Allow(now)
	if !b.Allow(now.Add(30 * time.Second)) {
		t.Fatal("a probe that never reported holds the breaker for good")
	}
}

func TestDepBreakerRestoresFromStoredForm(t *testing.T) {
	var b DepBreaker
	b.Fail(depT0, time.Time{}, false)
	b.Allow(b.RetryAt)
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var got DepBreaker
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.State != b.State || got.CoolOff != b.CoolOff || !got.RetryAt.Equal(b.RetryAt) {
		t.Fatalf("restored %+v from %s, want %+v", got, data, b)
	}
	if err := json.Unmarshal([]byte(`{"new_field":1}`), &got); err != nil {
		t.Fatalf("an unknown field was refused: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"state":"ajar"}`), &got); err == nil {
		t.Fatal("an unknown state was accepted")
	}
}

func TestDepBreakerCallInFlightKeepsTheServerTime(t *testing.T) {
	var b DepBreaker
	at := depT0.Add(time.Hour)
	b.Fail(depT0, at, false)
	b.Fail(depT0.Add(time.Second), time.Time{}, true)
	if !b.RetryAt.Equal(at) || b.CoolOff != 15*time.Minute {
		t.Fatalf("a late permission failure left %+v", b)
	}
	b.Succeed()
	if b.State != DepOpen || !b.RetryAt.Equal(at) {
		t.Fatalf("a late success left %+v", b)
	}
}

func TestDepBreakerProbeTakesAShorterServerTime(t *testing.T) {
	var b DepBreaker
	b.Fail(depT0, time.Time{}, true)
	now := b.RetryAt
	b.Allow(now)
	b.Fail(now, now.Add(time.Second), false)
	if !b.RetryAt.Equal(now.Add(time.Second)) {
		t.Fatalf("the probe's own hold outlived the server time: %+v", b)
	}
}

func TestDepBreakerJitters(t *testing.T) {
	for range 100 {
		var b DepBreaker
		b.Fail(depT0, time.Time{}, false)
		if b.RetryAt.Sub(depT0) < 30*time.Second {
			return
		}
	}
	t.Fatal("no wait was shorter than the cool-off")
}
