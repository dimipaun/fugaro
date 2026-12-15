package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/googleapi"
	storage "google.golang.org/api/storage/v1"
)

// UpdateLeaseObject is the project's update lease: one object in the state
// bucket, beside the state, which is the one place in the cloud only
// operators may write (F31) — a job, a build or a run's own agent can write
// parts of the runs bucket, but not this. It is what makes two `fugaro
// update` runs on two machines take turns: the workdir locks (LockRoots) are
// the kernel's, on one machine's disk, and two machines share only this
// (D3465).
//
// Like every other reader of a document a separately deployed binary wrote,
// the reader of this one ignores a key it does not know (a later release's
// field) and never refuses the lease for one: what a run does about a lease
// it cannot parse is wait for it, which is the safe direction.
const UpdateLeaseObject = "fugaro/leases/update"

// maxLeaseObject is as much of a lease object as this build reads. It is a
// holder's name, and an object larger than this is not one this program
// wrote: reading an unbounded object into memory to name a holder in a line
// is a way for a bucket's contents to decide this program's memory.
const maxLeaseObject = 4 << 10

// UpdateLeaseHolder is the process that holds the lease: what the object's
// body carries, and what every line about the lease calls the holder.
//
// No timestamp is here on purpose. A lease's age is read from the watcher's
// own clock and the generation it has seen standing still, never from a time
// another machine wrote down: two machines' clocks disagree, and a lease that
// looks an hour old to the machine that did not write it would be a live
// run's lease taken away by skew (D3465).
type UpdateLeaseHolder struct {
	Host    string `json:"host"`
	PID     int    `json:"pid"`
	Command string `json:"command"`
}

// Who is the holder as a line a person reads says it: "another fugaro update
// on builder-7 (pid 4211)". A holder this program cannot read — an object
// whose body is not ours, an empty one — says "another fugaro update" alone,
// which is the honest answer and the one that still tells the reader to wait.
func (h UpdateLeaseHolder) Who() string {
	name := "another fugaro update"
	if h.Command != "" {
		name = "another " + h.Command
	}
	if h.Host != "" {
		name += " on " + h.Host
	}
	if h.PID > 0 {
		name += fmt.Sprintf(" (pid %d)", h.PID)
	}
	return name
}

// UpdateLeaseBusyError is another run's lease: what the object says about it,
// which is all a waiting run knows. Waited is how long this run waited before
// giving up, and 0 is the refusal of a run that did not wait at all — it is
// what tells the two sentences apart.
type UpdateLeaseBusyError struct {
	Project string
	Holder  UpdateLeaseHolder
	Waited  time.Duration
}

// Error is the refusal's one line: who holds the lease, on which machine and
// with which process, and that waiting is what fixes it. The machine is the
// part a workdir lock cannot name, and it is the whole answer for a second
// update that found the lease across a network.
func (e *UpdateLeaseBusyError) Error() string {
	if e.Waited > 0 {
		return fmt.Sprintf("waited %s for %s on project %s; rerun when it finishes", e.Waited.Round(time.Second), e.Holder.Who(), e.Project)
	}
	return fmt.Sprintf("%s is updating project %s; --wait waits for it", e.Holder.Who(), e.Project)
}

// UpdateLeaseLostError is a lease this run held and no longer holds: the
// object is another run's now (Holder), or it is gone, or it could not be
// renewed at all (Cause). Every one of them ends the run that holds it at its
// next stage or Terraform command (D3478): a holder that cannot renew cannot
// promise the exclusivity the lease is, so it writes nothing more.
type UpdateLeaseLostError struct {
	Project string
	Holder  UpdateLeaseHolder
	There   bool
	Cause   error
}

func (e *UpdateLeaseLostError) Error() string {
	switch {
	case e.Cause != nil:
		return fmt.Sprintf("the update lease of project %s could not be renewed (%v); this run stopped there", e.Project, e.Cause)
	case e.There:
		return fmt.Sprintf("%s took over the update lease of project %s; this run stopped there", e.Holder.Who(), e.Project)
	default:
		return fmt.Sprintf("the update lease of project %s was released; this run stopped there", e.Project)
	}
}

// Unwrap is the renewal's own failure, for a caller that tests what it was.
func (e *UpdateLeaseLostError) Unwrap() error { return e.Cause }

// ErrNoUpdateLease is what a project with no state bucket reports: there is no
// installation yet, so there is no lease to take and nothing two updates could
// clobber. The door carries on without one — `fugaro update` itself refuses
// such a project at its installation stage, naming `fugaro setup` — and it
// attempts no write in a bucket fugaro has not made.
var ErrNoUpdateLease = errors.New("the project has no state bucket, so there is no update lease")

// Live reports the holder of a lease whose last renewal is within ttl of the
// server's own clock, without taking or touching it. A lease it cannot age is
// live, as in acquireOnce: unknown is not older.
func (s *UpdateLeaseStore) Live(ctx context.Context, ttl time.Duration) (UpdateLeaseHolder, bool, error) {
	o, err := s.read(ctx)
	if o == nil {
		return UpdateLeaseHolder{}, false, err
	}
	if age, ok := serverAge(o); ok && age > ttl {
		return UpdateLeaseHolder{}, false, nil
	}
	return s.holder(ctx), true, nil
}

// UpdateLeaseStore is the lease as the state bucket holds it. Everything a
// holder and a waiter do to the lease goes through the object's generation:
// the holder renews by moving it, a waiter takes over by naming the one it
// watched stand still, and a holder that reads another number has lost it.
type UpdateLeaseStore struct {
	storage *storage.Service
	bucket  string
}

// NewUpdateLeaseStore returns the store of bucket's update lease.
func NewUpdateLeaseStore(s *storage.Service, bucket string) *UpdateLeaseStore {
	return &UpdateLeaseStore{storage: s, bucket: bucket}
}

// BucketExists reports whether the state bucket is there at all. It is asked
// before anything is written: a project that has none has no installation, and
// losing a race to create a lease in a bucket that is not there is not a thing
// to report — the run's own stages say what is missing, naming `fugaro setup`.
func (s *UpdateLeaseStore) BucketExists(ctx context.Context) (bool, error) {
	if _, err := s.storage.Buckets.Get(s.bucket).Context(ctx).Do(); err != nil {
		if notFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("reading the state bucket gs://%s: %w", s.bucket, err)
	}
	return true, nil
}

// leaseState is the lease as a reader sees it: the object's generation, which
// only a write of the object moves — a takeover, since every renewal is a
// metadata patch and GCS leaves the generation of a metadata patch alone — and
// its metageneration, which every renewal does move.
//
// Both are watched, and the two answer two different questions. A waiter asks
// "is the holder still there": the metageneration moving is the holder's own
// renewal, and the generation is the fallback for a holder whose renewal is a
// rewrite. A holder asks "is this still mine": the generation alone, so a
// metadata patch by a third party is not read as a takeover (D3465).
type leaseState struct {
	gen     int64
	metagen int64
}

// state reads the lease: one metadata read, never the body. A missing object is
// (leaseState{}, false, nil).
func (s *UpdateLeaseStore) state(ctx context.Context) (leaseState, bool, error) {
	o, err := s.read(ctx)
	if o == nil {
		return leaseState{}, false, err
	}
	return leaseState{gen: o.Generation, metagen: o.Metageneration}, true, nil
}

// read is the lease object's metadata; a missing object is (nil, nil).
func (s *UpdateLeaseStore) read(ctx context.Context) (*storage.Object, error) {
	o, err := s.storage.Objects.Get(s.bucket, UpdateLeaseObject).Context(ctx).Do()
	switch {
	case notFound(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading gs://%s/%s: %w", s.bucket, UpdateLeaseObject, err)
	}
	return o, nil
}

// serverAge is how far the object's last write or renewal is behind the
// Date of the very response that carried it: both are the storage server's
// clock, so no clock of this machine's is compared (R4). Unreadable is not
// old: it reports false and the lease stays live.
func serverAge(o *storage.Object) (time.Duration, bool) {
	updated, err := time.Parse(time.RFC3339Nano, o.Updated)
	if err != nil {
		return 0, false
	}
	date, err := http.ParseTime(o.ServerResponse.Header.Get("Date"))
	if err != nil {
		return 0, false
	}
	return date.Sub(updated), true
}

// holder reads the lease's body, which is the wording of a line and nothing
// more. A body that cannot be read or parsed names no holder rather than being
// an error: the lease is its generation, and a run that refused to wait
// because it could not read a holder's name would be a run that walks past a
// lease that is really there.
func (s *UpdateLeaseStore) holder(ctx context.Context) UpdateLeaseHolder {
	resp, err := s.storage.Objects.Get(s.bucket, UpdateLeaseObject).Download()
	if err != nil {
		return UpdateLeaseHolder{}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLeaseObject+1))
	if err != nil || len(data) > maxLeaseObject {
		return UpdateLeaseHolder{}
	}
	var doc struct {
		Holder UpdateLeaseHolder `json:"holder"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return UpdateLeaseHolder{}
	}
	return doc.Holder
}

// take creates or replaces the lease, with gen as its precondition: 0 means
// "only if there is none", which is the ordinary case, and a generation means
// "only if it is still that one", which is how a waiter takes over a lease it
// watched expire without two waiters both taking it. It returns the
// generation of the lease it took, which is what the holder renews and
// releases by.
func (s *UpdateLeaseStore) take(ctx context.Context, holder UpdateLeaseHolder, seen leaseState) (leaseState, error) {
	body, err := json.Marshal(struct {
		Holder UpdateLeaseHolder `json:"holder"`
	}{Holder: holder})
	if err != nil {
		return leaseState{}, fmt.Errorf("encoding the update lease: %w", err)
	}
	call := s.storage.Objects.Insert(s.bucket, &storage.Object{Name: UpdateLeaseObject, ContentType: "application/json"}).
		IfGenerationMatch(seen.gen)
	if seen.gen != 0 {
		// A renewal landing after the read moves only the metageneration; naming
		// it too is what keeps a takeover from replacing a lease that was just renewed.
		call = call.IfMetagenerationMatch(seen.metagen)
	}
	o, err := call.Media(bytes.NewReader(body)).Context(ctx).Do()
	if err != nil {
		return leaseState{}, err
	}
	return leaseState{gen: o.Generation, metagen: o.Metageneration}, nil
}

// renew moves the lease's generation, which is what a waiting run reads as
// "the holder is alive". A metadata patch, with the holder's own generation as
// the precondition: a 412 is another run's lease now, and that is what a
// holder that lost it sees.
func (s *UpdateLeaseStore) renew(ctx context.Context, gen int64) (leaseState, error) {
	o, err := s.storage.Objects.Patch(s.bucket, UpdateLeaseObject, &storage.Object{}).
		IfGenerationMatch(gen).Context(ctx).Do()
	if err != nil {
		return leaseState{}, err
	}
	return leaseState{gen: o.Generation, metagen: o.Metageneration}, nil
}

// release deletes the lease, by the generation this run holds, so a run that
// lost it does not delete the lease the run that took over from it holds.
func (s *UpdateLeaseStore) release(ctx context.Context, gen int64) error {
	return s.storage.Objects.Delete(s.bucket, UpdateLeaseObject).IfGenerationMatch(gen).Context(ctx).Do()
}

// leaseTaken reports GCS's 412: the precondition — "no lease yet", or "the
// generation I watched" — did not hold, so somebody else's write landed first.
func leaseTaken(err error) bool {
	var ae *googleapi.Error
	return errors.As(err, &ae) && ae.Code == http.StatusPreconditionFailed
}

// UpdateLeaseInfo is the lease as an operator reads it: who holds it, how old
// the server says its last renewal is (R4), and the generations the holder
// pinned. Generation is what Break names, so a break never deletes a lease
// taken after the read.
type UpdateLeaseInfo struct {
	Holder     UpdateLeaseHolder
	Generation int64
	Age        time.Duration
	AgeKnown   bool
	Pins       map[string]int64
}

// Inspect reads the held lease; nil with no error is none held. It writes
// nothing.
func (s *UpdateLeaseStore) Inspect(ctx context.Context) (*UpdateLeaseInfo, error) {
	o, err := s.read(ctx)
	if o == nil {
		return nil, err
	}
	info := &UpdateLeaseInfo{Holder: s.holder(ctx), Generation: o.Generation, Pins: map[string]int64{}}
	info.Age, info.AgeKnown = serverAge(o)
	for k, v := range o.Metadata {
		doc, ok := strings.CutPrefix(k, "pin.")
		if n, perr := strconv.ParseInt(v, 10, 64); ok && perr == nil {
			info.Pins[doc] = n
		}
	}
	return info, nil
}

// Break deletes the lease Inspect read, by its generation. A lease that is
// gone or was taken since is reported as changed, never deleted.
func (s *UpdateLeaseStore) Break(ctx context.Context, info *UpdateLeaseInfo) error {
	err := s.release(ctx, info.Generation)
	if leaseTaken(err) || notFound(err) {
		return errors.New("the update lease changed since it was read; nothing was removed")
	}
	return err
}

// UpdateLeaseWait is how long a run waits for another update's lease, and how
// often it says so. Every number here is a policy of the command that waits
// and not of the lease: the door passes its own, which is what lets a test
// put a wait out of its own way.
type UpdateLeaseWait struct {
	// Poll is how often a waiting run looks at the object.
	Poll time.Duration
	// Renew is how often the holder moves the generation.
	Renew time.Duration
	// Line is how often a waiting run says it is still waiting (D3436).
	Line time.Duration
	// TTL is how long the generation must stand still, on the waiting run's
	// own clock, before its lease counts as expired.
	TTL time.Duration
	// Cap is how long the door waits at all before refusing.
	Cap time.Duration
	// Wait is --wait. Without it the run looks once: a lease the server's own
	// clock says is TTL stale is taken over by generation, any other is
	// refused at once (D4095, R4).
	Wait bool
}

// DefaultUpdateLeaseWait is what `fugaro update` waits with: a lease renewed
// every minute is expired five minutes after its last renewal, a waiting run
// says so once a minute, and it gives up after half an hour (D3465, D3436).
func DefaultUpdateLeaseWait() UpdateLeaseWait {
	return UpdateLeaseWait{
		Poll:  5 * time.Second,
		Renew: time.Minute,
		Line:  time.Minute,
		TTL:   5 * time.Minute,
		Cap:   30 * time.Minute,
	}
}

// UpdateLease is a lease this run holds, with its renewal running. It is what
// the door keeps for the whole run and what every later check reads (Held).
type UpdateLease struct {
	store   *UpdateLeaseStore
	project string
	holder  UpdateLeaseHolder
	wait    UpdateLeaseWait

	mu    sync.Mutex
	state leaseState
	lost  *UpdateLeaseLostError

	stop, done chan struct{}
	once       sync.Once
}

// AcquireUpdateLease takes project's update lease for holder, waiting while
// another run holds it. It is the door's own call, made before the workdir
// locks and nowhere else: two updates that hold different roots do not touch
// each other's trees, but they do touch the same installation, and a second
// update that waited finds nothing to do (NU2, NU3).
//
// A lease is expired only when the generation this call has watched has stood
// still for wait.TTL, timed on this machine's monotonic clock and never by
// comparing the object's own timestamps: a clock ahead of this one must not be
// able to take a live lease away (D3465). waiting, when it is not nil, is
// called with the liveness line once a wait.Line interval (D3436).
//
// A project whose state bucket is not there reports ErrNoUpdateLease, which is
// not a failure: there is no installation to serialise.
func AcquireUpdateLease(ctx context.Context, s *UpdateLeaseStore, project string, holder UpdateLeaseHolder, wait UpdateLeaseWait, waiting func(string)) (*UpdateLease, error) {
	exists, err := s.BucketExists(ctx)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNoUpdateLease
	}
	if !wait.Wait {
		return acquireOnce(ctx, s, project, holder, wait)
	}
	start := time.Now()
	// seen and observed are the last state this run saw and when it began
	// seeing exactly it, on this machine's own clock: the lease is expired
	// once that is TTL old, so a live holder's next renewal moves the state
	// and puts the expiry back where it belongs. The holder's own timestamps
	// are never read: two machines' clocks disagree, and a clock ahead of this
	// one would keep a dead lease alive (D3465).
	seen, observed := leaseState{}, time.Time{}
	lastLine := start
	for {
		cur, there, err := s.state(ctx)
		if err != nil {
			return nil, err
		}
		switch {
		case !there:
			seen, observed = leaseState{}, time.Time{}
		case cur != seen:
			seen, observed = cur, time.Now()
		}
		if !there || time.Since(observed) >= wait.TTL {
			taken, err := s.take(ctx, holder, seen)
			if err == nil {
				return s.hold(ctx, project, holder, wait, taken), nil
			}
			// A 412 here is another run's write landing between the read
			// above and this one; the wait below is what the next look reads,
			// so nothing is retried in a spin.
			if !leaseTaken(err) {
				return nil, fmt.Errorf("taking the update lease of project %s: %w", project, err)
			}
		}
		waited := time.Since(start)
		if waited >= wait.Cap {
			return nil, &UpdateLeaseBusyError{Project: project, Holder: s.holder(ctx), Waited: waited}
		}
		if waiting != nil && time.Since(lastLine) >= wait.Line {
			lastLine = time.Now()
			waiting(waitLeaseLine(s.holder(ctx), project, waited))
		}
		t := time.NewTimer(wait.Poll)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// acquireOnce is the run that does not wait (R4).
func acquireOnce(ctx context.Context, s *UpdateLeaseStore, project string, holder UpdateLeaseHolder, wait UpdateLeaseWait) (*UpdateLease, error) {
	o, err := s.read(ctx)
	if err != nil {
		return nil, err
	}
	var seen leaseState
	if o != nil {
		if age, ok := serverAge(o); !ok || age <= wait.TTL {
			return nil, &UpdateLeaseBusyError{Project: project, Holder: s.holder(ctx)}
		}
		seen = leaseState{gen: o.Generation, metagen: o.Metageneration}
	}
	taken, err := s.take(ctx, holder, seen)
	switch {
	case err == nil:
		return s.hold(ctx, project, holder, wait, taken), nil
	case leaseTaken(err):
		return nil, &UpdateLeaseBusyError{Project: project, Holder: s.holder(ctx)}
	}
	return nil, fmt.Errorf("taking the update lease of project %s: %w", project, err)
}

// waitLeaseLine is the liveness line: who holds the lease, on which machine,
// for which project, and how long this run has been waiting (D3436).
func waitLeaseLine(holder UpdateLeaseHolder, project string, waited time.Duration) string {
	return fmt.Sprintf("still waiting for %s on project %s (%s)", holder.Who(), project, waited.Round(time.Second))
}

// hold wraps the lease this run just took and starts its renewal.
func (s *UpdateLeaseStore) hold(ctx context.Context, project string, holder UpdateLeaseHolder, wait UpdateLeaseWait, taken leaseState) *UpdateLease {
	l := &UpdateLease{
		store:   s,
		project: project,
		holder:  holder,
		wait:    wait,
		state:   taken,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go l.renewLoop(ctx)
	return l
}

// renewLoop moves the generation every wait.Renew until the lease is released
// or the run ends. Any failure ends it, and marks the lease lost: a holder
// that cannot renew cannot promise the exclusivity the lease is, and the run
// that holds it stops at its next stage rather than writing over the run that
// takes it (D3478).
func (l *UpdateLease) renewLoop(ctx context.Context) {
	defer close(l.done)
	t := time.NewTicker(l.wait.Renew)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			gen, err := l.store.renew(ctx, l.generation())
			if err != nil {
				l.lose(ctx, err)
				return
			}
			l.setState(gen)
		}
	}
}

// Held reports whether this run still holds the lease: nil while it does, and
// the *UpdateLeaseLostError naming whoever has it now once it does not. The
// door's run asks it before every stage and before every fingerprint write
// (D3478): a run suspended past the lease's expiry, whose renewal failed, or
// whose lease another machine took over stops where it stands instead of
// writing over the run that holds it now.
func (l *UpdateLease) Held(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if lost := l.lostErr(); lost != nil {
		return lost
	}
	gen, there, err := l.store.state(ctx)
	switch {
	case err != nil:
		// A read that failed is not proof the lease moved, and refusing a
		// run's work over an outage in a lock would be the lock deciding
		// what the run may do: this run keeps what it holds, and the next
		// check asks again.
		return nil
	case there && gen.gen == l.generation():
		return nil
	}
	return l.lose(ctx, nil)
}

// Pin records the generations this run pinned (document to generation) on the
// lease object's metadata by a patch, like a renewal: the object's generation
// never moves, so the run's own lease is not read as lost (R16).
func (l *UpdateLease) Pin(ctx context.Context, pins map[string]int64) error {
	if l == nil || len(pins) == 0 {
		return nil
	}
	if lost := l.lostErr(); lost != nil {
		return lost
	}
	meta := make(map[string]string, len(pins))
	for doc, gen := range pins {
		meta["pin."+doc] = strconv.FormatInt(gen, 10)
	}
	o, err := l.store.storage.Objects.Patch(l.store.bucket, UpdateLeaseObject, &storage.Object{Metadata: meta}).
		IfGenerationMatch(l.generation()).Context(ctx).Do()
	if err != nil {
		if leaseTaken(err) {
			return l.lose(ctx, err)
		}
		return fmt.Errorf("pinning on the update lease of project %s: %w", l.project, err)
	}
	l.setState(leaseState{gen: o.Generation, metagen: o.Metageneration})
	return nil
}

// lose records the lease as lost, once, naming whoever has it now. It is the
// first cause that is kept: a renewal that failed and a later read that sees a
// new holder are the same loss, and the first one is what happened.
func (l *UpdateLease) lose(ctx context.Context, cause error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lost == nil {
		if leaseTaken(cause) {
			cause = nil
		}
		_, there, _ := l.store.state(ctx)
		holder := UpdateLeaseHolder{}
		if there {
			holder = l.store.holder(ctx)
		}
		l.lost = &UpdateLeaseLostError{Project: l.project, Holder: holder, There: there, Cause: cause}
	}
	return l.lost
}

// Release gives the lease back: the renewal stops and the object is deleted by
// the generation this run holds. A run that lost the lease releases nothing —
// the object is another run's now — and a delete that fails is not the run's
// failure either: the lease expires five minutes after its last renewal,
// whatever it says, so the worst a failed release costs is that wait.
func (l *UpdateLease) Release(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.once.Do(func() { close(l.stop) })
	<-l.done
	if l.lostErr() != nil {
		return nil
	}
	return l.store.release(ctx, l.generation())
}

// generation is the generation this run took the lease with, which is what
// every renewal and the release name as their precondition and what a check of
// this run's own lease compares the object against.
func (l *UpdateLease) generation() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.gen
}

func (l *UpdateLease) setState(st leaseState) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// A release that raced a renewal left the object at a generation nobody
	// holds; the renewal's own answer is the truth either way, and the lost
	// flag is what decides whether this run may still write.
	if l.lost == nil {
		l.state = st
	}
}

func (l *UpdateLease) lostErr() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lost == nil {
		return nil
	}
	return l.lost
}
