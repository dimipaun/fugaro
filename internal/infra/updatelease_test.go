package infra

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

var leaseHolder = UpdateLeaseHolder{Host: "builder-7", PID: 4211, Command: "fugaro update"}

// leaseRig is a state bucket on the fake whose clock the test owns: the
// server's clock is what judges a lease's age, never the machine's (R4).
func leaseRig(t *testing.T, now *time.Time) *UpdateLeaseStore {
	t.Helper()
	f := newCloud(t)
	f.gcs.AddBucket(testStateBucket, testProjectNumber, tfstate)
	f.gcs.SetClock(func() time.Time { return *now })
	return NewUpdateLeaseStore(f.c.Storage, testStateBucket)
}

var quietWait = UpdateLeaseWait{Poll: time.Millisecond, Renew: time.Hour, Line: time.Hour, TTL: 5 * time.Minute, Cap: time.Minute}

func TestDeadLeaseExpiresWithoutWaiting(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := leaseRig(t, &now)
	dead, err := AcquireUpdateLease(t.Context(), s, "p", leaseHolder, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dead.Release(context.Background()) })

	now = now.Add(6 * time.Minute)
	mine := UpdateLeaseHolder{Host: "me", PID: 1, Command: "fugaro update"}
	lease, err := AcquireUpdateLease(t.Context(), s, "p", mine, quietWait, nil)
	if err != nil {
		t.Fatalf("a lease six minutes stale by the server's clock was not taken over: %v", err)
	}
	t.Cleanup(func() { _ = lease.Release(context.Background()) })
	if h := s.holder(t.Context()); h.Host != "me" {
		t.Errorf("the lease is %+v, want the run that took it over", h)
	}
	if err := dead.Held(t.Context()); err == nil {
		t.Error("the dead holder still reads the lease as its own")
	}
}

// The server's clock is years from this machine's, and the lease is live by it:
// a caller that compared its own clock would call it expired.
func TestClientClockSkewDoesNotExpireALiveLease(t *testing.T) {
	now := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	s := leaseRig(t, &now)
	live, err := AcquireUpdateLease(t.Context(), s, "p", leaseHolder, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Release(context.Background()) })

	now = now.Add(4 * time.Minute)
	_, err = AcquireUpdateLease(t.Context(), s, "p", UpdateLeaseHolder{Host: "me"}, quietWait, nil)
	var busy *UpdateLeaseBusyError
	if !errors.As(err, &busy) || busy.Waited != 0 {
		t.Fatalf("a live lease was not refused at once: %v", err)
	}
	if !strings.Contains(err.Error(), "builder-7") || !strings.Contains(err.Error(), "--wait") {
		t.Errorf("the refusal does not name the holder and --wait: %v", err)
	}
	if h := s.holder(t.Context()); h.Host != "builder-7" {
		t.Errorf("the lease is %+v: a live lease was taken", h)
	}
}

func TestPinIsAMetadataPatch(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := leaseRig(t, &now)
	lease, err := AcquireUpdateLease(t.Context(), s, "p", leaseHolder, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lease.Release(context.Background()) })
	before, _, _ := s.state(t.Context())

	if err := lease.Pin(t.Context(), map[string]int64{"project.yaml": 77}); err != nil {
		t.Fatal(err)
	}
	o, err := s.read(t.Context())
	if err != nil || o == nil {
		t.Fatalf("reading the lease: %v", err)
	}
	if o.Generation != before.gen {
		t.Errorf("the generation moved from %d to %d", before.gen, o.Generation)
	}
	if o.Metageneration <= before.metagen {
		t.Errorf("the metageneration did not move: %d", o.Metageneration)
	}
	if got := o.Metadata["pin.project.yaml"]; got != "77" {
		t.Errorf("the pin is %q, want 77 (metadata %v)", got, o.Metadata)
	}
	if err := lease.Held(t.Context()); err != nil {
		t.Errorf("the pin read as a takeover: %v", err)
	}
}

func TestPinAfterATakeoverIsLost(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := leaseRig(t, &now)
	dead, err := AcquireUpdateLease(t.Context(), s, "p", leaseHolder, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dead.Release(context.Background()) })
	now = now.Add(6 * time.Minute)
	other, err := AcquireUpdateLease(t.Context(), s, "p", UpdateLeaseHolder{Host: "me", PID: 1, Command: "fugaro update"}, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Release(context.Background()) })

	var lost *UpdateLeaseLostError
	if err := dead.Pin(t.Context(), map[string]int64{"project.yaml": 1}); !errors.As(err, &lost) {
		t.Fatalf("a pin after a takeover returned %v, want a loss", err)
	}
	if err := dead.Pin(t.Context(), map[string]int64{"project.yaml": 2}); !errors.As(err, &lost) {
		t.Errorf("a second pin returned %v, want the same loss", err)
	}
}

// A renewal that lands between a waiter's read and its takeover moves only the
// metageneration, and the takeover must name it.
func TestTakeoverRefusesARenewedLease(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := leaseRig(t, &now)
	live, err := AcquireUpdateLease(t.Context(), s, "p", leaseHolder, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Release(context.Background()) })
	seen, _, _ := s.state(t.Context())
	if _, err := s.renew(t.Context(), seen.gen); err != nil {
		t.Fatal(err)
	}
	if _, err := s.take(t.Context(), UpdateLeaseHolder{Host: "me"}, seen); !leaseTaken(err) {
		t.Errorf("a takeover of a lease renewed since the read returned %v, want a 412", err)
	}
}

func TestLiveSeesOnlyAFreshLease(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := leaseRig(t, &now)
	if _, held, err := s.Live(t.Context(), 5*time.Minute); err != nil || held {
		t.Fatalf("an empty bucket reads as held=%v err=%v", held, err)
	}
	l, err := AcquireUpdateLease(t.Context(), s, "p", leaseHolder, quietWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Release(context.Background()) })
	if h, held, _ := s.Live(t.Context(), 5*time.Minute); !held || h.Host != "builder-7" {
		t.Errorf("a fresh lease reads as %+v held=%v", h, held)
	}
	now = now.Add(6 * time.Minute)
	if _, held, _ := s.Live(t.Context(), 5*time.Minute); held {
		t.Error("a stale lease reads as held")
	}
}
