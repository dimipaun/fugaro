package imagecheck

import (
	"errors"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
)

// leaseStore is a bucket the leases are taken in, of the kind a hermetic test
// has: a mem:// bucket refuses a create over an object that is there and
// loses a replace or a delete whose object has changed, exactly as GCS does,
// and the two conditional writes are therefore the real ones (blobx).
func leaseStore(t *testing.T) LeaseStore {
	t.Helper()
	b, err := blobx.Open(t.Context(), "mem://leases")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// A lease lasts LeaseTimeout as the machine waiting on it times it, from the
// moment that machine first read the generation it is waiting on — not from
// the holder's StartedAt, which is another machine's clock (D3465).
//
// The two mistakes this pins are the ones a wall clock makes possible: a
// waiter that trusted StartedAt would take over a lease whose holder's watch
// is behind this one's, and a waiter that started its clock when it first saw
// the *entry* rather than the generation would count a lease that was released
// and taken again against the machine holding it now.
func TestExpiryFromCreation(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	// The holder took the lease a day ago by its own watch: nothing the
	// waiter reads off the document may expire it.
	held := Lease{Version: LeaseVersion, Entry: "server", Holder: "other", StartedAt: t0.Add(-24 * time.Hour)}

	var w LeaseWait
	if w.Expired(t0) {
		t.Errorf("a wait that has read no lease is expired")
	}
	w.Observe(7, t0)
	if w.Expired(t0.Add(LeaseTimeout - time.Second)) {
		t.Errorf("the wait expired at %s, inside the timeout of its own reading at %s (the document says %s)", t0.Add(LeaseTimeout-time.Second), t0, held.StartedAt)
	}
	if !w.Expired(t0.Add(LeaseTimeout)) {
		t.Errorf("the wait did not expire %s after it first read generation 7", LeaseTimeout)
	}
	// Another machine released the lease and a third took it: the wait starts
	// again on the generation the waiter now reads.
	takenAt := t0.Add(LeaseTimeout - time.Second)
	w.Observe(8, takenAt)
	if w.Expired(t0.Add(LeaseTimeout)) || w.Expired(takenAt.Add(LeaseTimeout-time.Second)) {
		t.Errorf("a wait restarted at generation 8 expired before its own timeout")
	}
	if !w.Expired(takenAt.Add(LeaseTimeout)) {
		t.Errorf("the wait on generation 8 never expires")
	}
}

// A takeover is a conditional write against the generation the taker read, so
// of two machines that both read the same lease exactly one takes it over,
// and the other is told the lease moved rather than writing over the machine
// that got there first (D3465).
func TestTakeoverByGeneration(t *testing.T) {
	ctx := t.Context()
	s := leaseStore(t)
	now := time.Now()
	first, err := TakeLease(ctx, s, NewLease("server", "machine-a", now))
	if err != nil {
		t.Fatalf("the first take: %v", err)
	}
	second := func() Held {
		t.Helper()
		held, ok, err := ReadLease(ctx, s, first.Key)
		if err != nil || !ok {
			t.Fatalf("reading the lease back: %v ok %v", err, ok)
		}
		return held
	}
	a, b := second(), second()
	one, err := TakeOverLease(ctx, s, NewLease("server", "machine-b", now), a)
	if err != nil {
		t.Fatalf("the takeover at the generation read: %v", err)
	}
	if one.Lease.Holder != "machine-b" {
		t.Errorf("the takeover left the lease held by %q", one.Lease.Holder)
	}
	if _, err := TakeOverLease(ctx, s, NewLease("server", "machine-c", now), b); !errors.Is(err, ErrLeaseMoved) {
		t.Errorf("a second machine took over the same lease reading: %v, want ErrLeaseMoved", err)
	}
	held, ok, err := ReadLease(ctx, s, first.Key)
	if err != nil || !ok || held.Lease.Holder != "machine-b" {
		t.Errorf("the lease is %+v ok %v err %v, want machine-b's", held.Lease, ok, err)
	}
	// And the machine that took it over takes over again from its own reading,
	// which is what a build that failed under it leaves behind.
	if _, err := TakeOverLease(ctx, s, NewLease("server", "machine-b", now), one); err != nil {
		t.Errorf("the holder could not take its own lease over: %v", err)
	}
}

// A release names the holder's own generation, so a lease another machine
// took over is never deleted: the machine building under it keeps its claim,
// and the release that lost says so (D3465).
func TestReleaseKeepsATakenLease(t *testing.T) {
	ctx := t.Context()
	s := leaseStore(t)
	now := time.Now()
	held, err := TakeLease(ctx, s, NewLease("server", "machine-a", now))
	if err != nil {
		t.Fatalf("the take: %v", err)
	}
	taken, err := TakeOverLease(ctx, s, NewLease("server", "machine-b", now), held)
	if err != nil {
		t.Fatalf("the takeover: %v", err)
	}
	if err := ReleaseLease(ctx, s, held); !errors.Is(err, ErrLeaseMoved) {
		t.Errorf("machine-a released a lease machine-b took over: %v, want ErrLeaseMoved", err)
	}
	after, ok, err := ReadLease(ctx, s, held.Key)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || after.Lease.Holder != "machine-b" {
		t.Fatalf("the lease is %+v ok %v, want machine-b's standing", after.Lease, ok)
	}
	// The holder's own release is the one that removes it, and a release of a
	// lease that is already gone is not a failure: a holder whose build ended
	// and whose release lost twice has nothing left to do.
	if err := ReleaseLease(ctx, s, taken); err != nil {
		t.Errorf("the holder's own release: %v", err)
	}
	if _, ok, err := ReadLease(ctx, s, held.Key); err != nil || ok {
		t.Errorf("the lease stands after its holder released it: ok %v err %v", ok, err)
	}
	if err := ReleaseLease(ctx, s, taken); err != nil {
		t.Errorf("releasing a lease that is already gone: %v", err)
	}
}

// A lease's key is the entry's, and an entry name that could move a key out
// of its prefix is refused rather than written.
func TestLeaseKeyIsTheEntrys(t *testing.T) {
	key, err := LeaseKey("server")
	if err != nil || key != "fugaro/leases/catalog/server" {
		t.Fatalf("LeaseKey(server) = %q, %v", key, err)
	}
	for _, name := range []string{"", "a/b", "../x", "Server", "-lead"} {
		if _, err := LeaseKey(name); err == nil {
			t.Errorf("LeaseKey(%q) was accepted", name)
		}
	}
}

// A lease a newer fugaro wrote still reads: the object is written by whatever
// release each of the operator's machines runs, so a field this build does
// not know is ignored rather than refusing an entry it could build.
func TestLeaseIgnoresWhatItDoesNotKnow(t *testing.T) {
	l, err := ParseLease([]byte(`{"version":1,"entry":"server","build_id":"b1","floor":"1.4.0","queue":"ahead"}`))
	if err != nil || l.BuildID != "b1" {
		t.Fatalf("a lease with an unknown field: %+v, %v", l, err)
	}
	if _, err := ParseLease([]byte(`{"entry":"server"}`)); err == nil {
		t.Errorf("a lease with no version was accepted")
	}
	if _, err := ParseLease([]byte(`{"version":1}`)); err == nil {
		t.Errorf("a lease naming no entry was accepted")
	}
}
