package imagecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
)

// This file is the catalog build lease (update-overhaul D3465, UP2): one
// machine's claim on one catalog entry's rebuild, so two of the operator's
// machines reaching the same project never pay for the same Cloud Build
// twice. It lives at LeaseKey in the installation's state bucket, which is
// the one place in the cloud only operators may write (F31): a job, a build
// and the catalog check can write parts of the runs bucket, but not this, so
// nothing a run's own agent holds can plant a lease that makes an update skip
// a build it should have submitted.
//
// Every write is conditional (blobx: create-if-absent, then
// generation-matched replace and delete), so the machine that wins is the one
// the bucket says won and not the one that read first — and a lease is never
// released by anyone but its holder, which is why a release names the
// generation the holder wrote and not the entry: a lease another machine took
// over in the meantime stays standing, and its holder keeps its own build.
//
// The lease outlives the process that took it: it is released when the build
// the holder submitted has ended — failed or not — and never while that build
// runs, so an update that exits (a Ctrl-C, a killed machine) leaves the lease
// for the next machine to wait out or take over rather than leaving an entry
// nobody may build.
//
// A waiting machine times the lease out on its own monotonic clock, from the
// instant it first read that lease's generation: StartedAt is the holder's
// clock and two machines' clocks disagree, so an expiry read off the document
// would be a machine trusting another machine's watch.
const (
	// LeaseVersion is the lease schema version this package writes.
	LeaseVersion = 1
	// LeaseKeyPrefix is the prefix every catalog build lease is under.
	LeaseKeyPrefix = "fugaro/leases/catalog/"
	// LeaseContentType is what a lease object is written as.
	LeaseContentType = "application/json"
	// LeaseTimeout is how long a lease lasts as seen by a machine waiting on
	// it. The build it stands for is bounded by Cloud Build at an hour
	// (gcp.CatalogBuildRequest's Timeout), and a build may wait in the queue
	// before that hour starts — a wait nothing this side can read bounds — so
	// the expiry is that hour and half again. A lease taken over while its
	// build is still inside its own bounds is the one thing this cost; an
	// expired lease never taken over is an entry nobody rebuilds.
	LeaseTimeout = 90 * time.Minute
)

// LeaseKey is one catalog entry's lease: LeaseKeyPrefix and the entry's name,
// which is what keeps one entry's lease out of another's prefix
// (config.ValidCatalogName refuses a name that could move a key).
func LeaseKey(entry string) (string, error) {
	if !config.ValidCatalogName(entry) {
		return "", fmt.Errorf("the catalog entry %q is not an entry name", entry)
	}
	return LeaseKeyPrefix + entry, nil
}

// Lease is one holder's claim on one entry's build.
type Lease struct {
	Version int    `json:"version"`
	Entry   string `json:"entry"`
	// BuildID is the Cloud Build the holder submitted for the entry, empty
	// between the take and the submission. A waiter reads it to ask Cloud
	// Build whether the build it names is still running (UP2): a lease whose
	// build ended in a failure may be taken over rather than waited out.
	BuildID string `json:"build_id,omitempty"`
	// Holder names the machine that took the lease, for the one line a
	// waiting run prints and for a person reading the bucket.
	Holder string `json:"holder,omitempty"`
	// StartedAt is the holder's own clock when it took the lease. It is for a
	// person reading the object: every decision is taken on the reader's own
	// clock (LeaseTimeout).
	StartedAt time.Time `json:"started_at,omitempty"`
}

// NewLease is a claim on entry's build by holder, taken at now.
func NewLease(entry, holder string, now time.Time) Lease {
	return Lease{Version: LeaseVersion, Entry: entry, Holder: holder, StartedAt: now}
}

// ParseLease decodes a lease. Unknown fields are ignored, so a lease a newer
// fugaro wrote still reads: this object is written by whatever release each
// of the operator's machines runs, and a reader that refused a field it did
// not know would refuse to build an entry it could perfectly well build
// (Independent components ignore what they do not know).
func ParseLease(data []byte) (*Lease, error) {
	var l Lease
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("the catalog build lease: %w", err)
	}
	if l.Version < 1 {
		return nil, errors.New("the catalog build lease has no version")
	}
	if l.Entry == "" {
		return nil, errors.New("the catalog build lease names no entry")
	}
	return &l, nil
}

func marshalLease(l *Lease) ([]byte, error) {
	next := *l
	if next.Version == 0 {
		next.Version = LeaseVersion
	}
	out, err := json.Marshal(&next)
	if err != nil {
		return nil, fmt.Errorf("the catalog build lease: %w", err)
	}
	return out, nil
}

// LeaseStore is the part of a bucket the leases need: *blobx.Bucket
// satisfies it (the assertion below holds every signature), and it is what
// TakeLease and its callers are written against, so the rules are decided
// here and can be tested without a bucket.
//
// Every write is conditional, and the two the caller can lose are told apart
// by blobx: ErrExists is a create that found another machine's lease, and
// ErrConflict is a replace or delete whose object has moved since it was
// read. Both mean another machine owns the entry's build.
type LeaseStore interface {
	ReadStrict(ctx context.Context, key string) ([]byte, int64, error)
	Create(ctx context.Context, key string, data []byte, contentType string) (int64, error)
	ReplaceIf(ctx context.Context, key string, data []byte, gen int64, prev []byte) (int64, error)
	DeleteIf(ctx context.Context, key string, gen int64, prev []byte) error
}

// The state bucket is the store, and nothing else constructs one yet, so this
// is where the two are held together: a change to either signature stops the
// build here rather than at its first caller.
var _ LeaseStore = (*blobx.Bucket)(nil)

// ErrLeaseHeld means another machine holds the entry's lease, and this one
// may not build it without waiting or taking it over.
var ErrLeaseHeld = errors.New("another update holds this catalog entry's build lease")

// ErrLeaseMoved means the lease changed since this machine read it, so a
// replace or a release did nothing: the machine that holds it now is another
// one, and its lease is not this machine's to write or delete.
var ErrLeaseMoved = errors.New("the catalog build lease moved")

// Held is a lease as one machine read it: the document, its key, and the
// generation and bytes it was read at, which a conditional replace and delete
// are matched against.
type Held struct {
	Lease      Lease
	Key        string
	Generation int64
	Raw        []byte
}

// ReadLease reads one entry's lease. The bool is false when there is none,
// which is not an error: an entry nobody is building has no lease. A read
// this machine is not allowed to make is the error (ReadStrict keeps a 403
// apart from an absent object), and no caller may read one as "no lease"
// while deciding whether to submit a billable build.
func ReadLease(ctx context.Context, s LeaseStore, key string) (Held, bool, error) {
	data, gen, err := s.ReadStrict(ctx, key)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return Held{}, false, nil
	case err != nil:
		return Held{}, false, fmt.Errorf("reading %s: %w", key, err)
	}
	l, err := ParseLease(data)
	if err != nil {
		return Held{}, false, fmt.Errorf("%s: %w", key, err)
	}
	return Held{Lease: *l, Key: key, Generation: gen, Raw: data}, true, nil
}

// TakeLease takes entry's lease, and fails with ErrLeaseHeld when another
// machine holds it. The write is create-if-absent, so of two machines taking
// the same entry at once exactly one wins and the other is told so rather
// than overwriting the winner's claim.
func TakeLease(ctx context.Context, s LeaseStore, l Lease) (Held, error) {
	key, err := LeaseKey(l.Entry)
	if err != nil {
		return Held{}, err
	}
	data, err := marshalLease(&l)
	if err != nil {
		return Held{}, err
	}
	gen, err := s.Create(ctx, key, data, LeaseContentType)
	switch {
	case errors.Is(err, blobx.ErrExists):
		return Held{}, fmt.Errorf("%s: %w", key, ErrLeaseHeld)
	case err != nil:
		return Held{}, fmt.Errorf("taking %s: %w", key, err)
	}
	l.Version = LeaseVersion
	return Held{Lease: l, Key: key, Generation: gen, Raw: data}, nil
}

// TakeOverLease replaces the lease one machine read with its own, for a
// holder whose build failed or whose lease expired. The write names the
// generation and the bytes of the lease that was read, so a takeover of a
// lease that has moved — another machine took it over first, or the holder
// released it and the entry has no lease at all — writes nothing and is
// ErrLeaseMoved.
func TakeOverLease(ctx context.Context, s LeaseStore, l Lease, held Held) (Held, error) {
	if held.Lease.Entry != l.Entry {
		return Held{}, fmt.Errorf("%s: taking over a lease of %s with one of %s", held.Key, held.Lease.Entry, l.Entry)
	}
	data, err := marshalLease(&l)
	if err != nil {
		return Held{}, err
	}
	gen, err := s.ReplaceIf(ctx, held.Key, data, held.Generation, held.Raw)
	switch {
	case errors.Is(err, blobx.ErrConflict):
		return Held{}, fmt.Errorf("%s: %w", held.Key, ErrLeaseMoved)
	case err != nil:
		return Held{}, fmt.Errorf("taking over %s: %w", held.Key, err)
	}
	l.Version = LeaseVersion
	return Held{Lease: l, Key: held.Key, Generation: gen, Raw: data}, nil
}

// NameBuild names the Cloud Build the holder just submitted in its lease,
// and returns the lease as it now stands: the release after it must name the
// generation this write made, not the one the take did. It is the one write
// a waiter reads to tell a build that is running from a lease whose holder is
// gone, so it happens between the submission and the wait, and a machine that
// cannot make it says so and builds on: the lease is a guard against a second
// build, never a reason to refuse the first.
func (h Held) NameBuild(ctx context.Context, s LeaseStore, buildID string) (Held, error) {
	l := h.Lease
	l.BuildID = buildID
	data, err := marshalLease(&l)
	if err != nil {
		return Held{}, err
	}
	gen, err := s.ReplaceIf(ctx, h.Key, data, h.Generation, h.Raw)
	switch {
	case errors.Is(err, blobx.ErrConflict):
		return Held{}, fmt.Errorf("%s: %w", h.Key, ErrLeaseMoved)
	case err != nil:
		return Held{}, fmt.Errorf("naming the build in %s: %w", h.Key, err)
	}
	l.Version = LeaseVersion
	return Held{Lease: l, Key: h.Key, Generation: gen, Raw: data}, nil
}

// ReleaseLease releases the lease its holder holds, once the build it
// submitted has ended. The delete names the holder's own generation and
// bytes, so a lease another machine took over — the holder's build was
// declared failed, or its lease expired while it was still running — is NOT
// deleted: the machine building under it keeps its lease, and this one is
// told its release did nothing (ErrLeaseMoved).
func ReleaseLease(ctx context.Context, s LeaseStore, held Held) error {
	err := s.DeleteIf(ctx, held.Key, held.Generation, held.Raw)
	switch {
	case errors.Is(err, blobx.ErrConflict):
		return fmt.Errorf("%s: %w", held.Key, ErrLeaseMoved)
	case err != nil:
		return fmt.Errorf("releasing %s: %w", held.Key, err)
	}
	return nil
}

// LeaseWait times one machine's wait on one lease, on its own monotonic
// clock. Observe starts the clock the first time a generation is read and
// restarts it whenever the generation changes: a lease released and taken
// again by another machine is a new claim with its own wait, and the release
// in between must not count against the machine waiting now.
//
// The clock is time.Now's, which carries the monotonic reading, so the wait
// cannot be moved by a clock step or by the holder's own watch.
type LeaseWait struct {
	generation int64
	seen       bool
	at         time.Time
}

// Observe records that the lease's generation was read at now.
func (w *LeaseWait) Observe(generation int64, now time.Time) {
	if !w.seen || w.generation != generation {
		w.generation, w.seen, w.at = generation, true, now
	}
}

// Expired reports whether the lease this machine is waiting on has outlived
// LeaseTimeout as this machine times it.
func (w *LeaseWait) Expired(now time.Time) bool {
	return w.seen && now.Sub(w.at) >= LeaseTimeout
}
