// The daemon's breakers: one set per project, which every outside call asks
// before it goes out and reports to after.

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// BreakerStore keeps the set across a restart.
type BreakerStore interface {
	LoadBreakers(ctx context.Context) (BreakerSet, error)
	SaveBreakers(ctx context.Context, set BreakerSet) error
}

// ErrHeld is a call an open breaker did not let out.
var ErrHeld = errors.New("the call is held while its dependency is failing")

// Breakers is one project's breakers. A nil one holds nothing and records
// nothing.
type Breakers struct {
	// Now, Store, Forge, Compute and Log are set before the first use. A nil Now
	// is time.Now, a nil Store keeps the set in memory, a nil Forge reads every
	// repository as GitHub's, and an empty Compute is Cloud Run.
	Now     func() time.Time
	Store   BreakerStore
	Forge   func(repo string) Dependency
	Compute Dependency
	Log     func(line string)

	mu       sync.Mutex
	deps     map[Dependency]*depEntry
	restored bool
	dirty    bool
}

type depEntry struct {
	DepBreaker
	kind      FailureKind
	openedAt  time.Time
	lastError string
	// probe counts the probes let out: a failure of a call admitted before the
	// latest one says nothing about it.
	probe int
	// reset is the last reset request applied.
	reset time.Time
}

// Ticket is one admitted call.
type Ticket struct {
	b     *Breakers
	deps  []Dependency
	probe map[Dependency]int
}

func (b *Breakers) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Breakers) logf(format string, args ...any) {
	if b.Log != nil {
		b.Log(fmt.Sprintf(format, args...))
	}
}

func (b *Breakers) entry(d Dependency) *depEntry {
	if b.deps == nil {
		b.deps = map[Dependency]*depEntry{}
	}
	e := b.deps[d]
	if e == nil {
		e = &depEntry{}
		b.deps[d] = e
	}
	return e
}

// Admit lets a call out if none of its dependencies holds it. Past a retry time
// the call is that breaker's one probe.
func (b *Breakers) Admit(deps ...Dependency) (*Ticket, bool) {
	if b == nil {
		return nil, true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	// All are asked before any is moved, so a held call spends no probe.
	for _, d := range deps {
		if e := b.entry(d); e.State != DepClosed && now.Before(e.RetryAt) {
			return nil, false
		}
	}
	tk := &Ticket{b: b, deps: deps, probe: map[Dependency]int{}}
	for _, d := range deps {
		e := b.entry(d)
		if e.State != DepClosed {
			e.probe++
			b.dirty = true
		}
		e.Allow(now)
	}
	for d, e := range b.deps {
		tk.probe[d] = e.probe
	}
	return tk, true
}

// classify is ErrKind with the database's own errors tagged: a store read
// carries no tag.
func classify(err error) Failure {
	f := ErrKind(err)
	var db *rtdb.Error
	if f.Dependency == "" && errors.As(err, &db) {
		f.Dependency = DepDatabase
	}
	return f
}

func canceled(err error) bool {
	var d *DepError
	return errors.Is(err, context.Canceled) || errors.As(err, &d) && errors.Is(d.Cause, context.Canceled)
}

// Done records how the admitted call ended. A nil error answers for every
// dependency of the ticket; a work outcome for the one that gave it.
func (t *Ticket) Done(err error) {
	if t == nil {
		return
	}
	b := t.b
	b.mu.Lock()
	defer b.mu.Unlock()
	defer t.handBack()
	if err == nil {
		for _, d := range t.deps {
			b.succeed(d)
		}
		return
	}
	f := classify(err)
	switch {
	case f.Kind == FailureWork:
		if f.Dependency != "" && !canceled(err) {
			b.succeed(f.Dependency)
		}
	case f.Dependency == "":
		b.logf("an error names no dependency, so no breaker counts it: %s", safetext.OneLine(err.Error()))
	case f.Kind == FailurePermission:
		// One repository's 403 must not hold the whole project's dependency.
		b.logf("%s refused a call, so fix its access: %s", f.Dependency, safetext.OneLine(err.Error()))
	default:
		e := b.entry(f.Dependency)
		if e.State == DepHalfOpen && e.probe != t.probe[f.Dependency] {
			return
		}
		now, was := b.now(), e.State
		e.Fail(now, f.RetryAt, false)
		e.kind, e.lastError, b.dirty = f.Kind, brief(err.Error()), true
		if was == DepClosed {
			e.openedAt = now
		}
		if was != DepOpen {
			b.logf("the %s breaker is open until %s: %s", f.Dependency, e.RetryAt.UTC().Format("15:04:05Z"), safetext.OneLine(redact.Text(err.Error(), nil)))
		}
	}
}

// Release is Done for a call that never went out.
func (t *Ticket) Release() {
	if t == nil {
		return
	}
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	t.handBack()
}

// handBack returns each probe this ticket took and nothing answered, so the
// next call is the probe at once. The caller holds the lock.
func (t *Ticket) handBack() {
	for _, d := range t.deps {
		if e := t.b.entry(d); e.State == DepHalfOpen && e.probe == t.probe[d] {
			// Zero and not now: the server's clock can step back between reads.
			e.RetryAt, t.b.dirty = time.Time{}, true
		}
	}
}

func (b *Breakers) succeed(d Dependency) {
	e := b.entry(d)
	if e.State == DepClosed {
		return
	}
	if e.Succeed(); e.State == DepClosed {
		e.kind, e.lastError, e.openedAt, b.dirty = "", "", time.Time{}, true
		b.logf("the %s breaker closed", d)
	}
}

// Call makes one call through the breakers of deps, or answers ErrHeld.
func (b *Breakers) Call(call func() error, deps ...Dependency) error {
	t, ok := b.Admit(deps...)
	if !ok {
		return fmt.Errorf("%w: %v", ErrHeld, deps)
	}
	err := call()
	t.Done(err)
	return err
}

// Restore reads the stored set, once. A read that failed is tried again, and
// nothing is saved over a set that was never read.
func (b *Breakers) Restore(ctx context.Context) {
	if b == nil || b.Store == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.restored {
		return
	}
	set, err := b.Store.LoadBreakers(ctx)
	if err != nil {
		b.logf("the breakers could not be read: %s", safetext.OneLine(err.Error()))
		return
	}
	b.restored = true
	for name, s := range set {
		state := DepState(s.State)
		// A name this release does not know is no call's to clear.
		if state != DepOpen && state != DepHalfOpen || !slices.Contains(dependencies, Dependency(name)) {
			continue
		}
		// The platform this daemon left gets no more calls, so nothing would
		// close its breaker.
		if d := Dependency(name); (d == DepCloudRun || d == DepCloudBatch) && d != b.compute() {
			b.dirty = true
			continue
		}
		e := b.entry(Dependency(name))
		if e.State != DepClosed {
			continue
		}
		e.State, e.CoolOff = state, time.Duration(max(0, min(s.CoolOffSeconds, int(depCoolOffMax/time.Second))))*time.Second
		// A stored time cannot hold a dependency longer than the longest cool-off.
		e.RetryAt = s.RetryAt
		if most := b.now().Add(depCoolOffMax); e.RetryAt.After(most) {
			e.RetryAt = most
		}
		e.kind, e.openedAt, e.lastError, e.reset = FailureKind(s.Kind), s.OpenedAt, brief(s.LastError), s.ResetAt
	}
}

// Snapshot is the set in its stored form: the breakers that are not closed.
func (b *Breakers) Snapshot() BreakerSet {
	set := BreakerSet{}
	if b == nil {
		return set
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for d, e := range b.deps {
		if e.State == DepClosed {
			continue
		}
		set[string(d)] = BreakerHealth{
			State: string(e.State), Kind: string(e.kind), OpenedAt: e.openedAt, RetryAt: e.RetryAt,
			CoolOffSeconds: int(e.CoolOff / time.Second), LastError: e.lastError, ResetAt: e.reset,
		}
	}
	return set
}

// Save writes the set if it has moved since it was last written.
func (b *Breakers) Save(ctx context.Context) {
	if b == nil || b.Store == nil {
		return
	}
	// Cleared before the set is taken, so a move during the write is saved next.
	b.mu.Lock()
	dirty := b.dirty && b.restored
	if dirty {
		b.dirty = false
	}
	b.mu.Unlock()
	if !dirty {
		return
	}
	if err := b.Store.SaveBreakers(ctx, b.Snapshot()); err != nil {
		b.logf("the breakers could not be saved: %s", safetext.OneLine(err.Error()))
		b.mu.Lock()
		b.dirty = true
		b.mu.Unlock()
	}
}

func (b *Breakers) forge(repo string) Dependency {
	if b.Forge != nil {
		return b.Forge(repo)
	}
	return DepGitHub
}

// compute is the platform the daemon's runs start on.
func (b *Breakers) compute() Dependency {
	if b == nil || b.Compute == "" {
		return DepCloudRun
	}
	return b.Compute
}

// launchDeps are the dependencies one launch touches beside the database, which
// the cycle itself was admitted for.
func (b *Breakers) launchDeps(repo string) []Dependency {
	if b == nil {
		return nil
	}
	return []Dependency{b.compute(), DepCredentialsService, b.forge(repo)}
}

// MergeReader is r behind the breakers of the hosts it reads through.
func (b *Breakers) MergeReader(r MergeWaitReader) MergeWaitReader {
	if b == nil || r == nil {
		return r
	}
	return gatedMergeReader{b, r}
}

type gatedMergeReader struct {
	b *Breakers
	r MergeWaitReader
}

func (g gatedMergeReader) ListOpen(ctx context.Context, repo string) (map[int]bool, bool, error) {
	t, ok := g.b.Admit(DepCredentialsService, g.b.forge(repo))
	if !ok {
		return nil, false, ErrHeld
	}
	open, supported, err := g.r.ListOpen(ctx, repo)
	// A host with no listing was not called.
	if err == nil && !supported {
		t.Release()
	} else {
		t.Done(err)
	}
	return open, supported, err
}

func (g gatedMergeReader) State(ctx context.Context, repo string, number int) (s MergeState, err error) {
	err = g.b.Call(func() (err error) {
		s, err = g.r.State(ctx, repo, number)
		return err
	}, DepCredentialsService, g.b.forge(repo))
	return s, err
}

// Labelers is l with every host behind the breakers.
func (b *Breakers) Labelers(l LabelerLookup) LabelerLookup {
	if b == nil || l == nil {
		return l
	}
	return gatedLabelers{b, l}
}

type gatedLabelers struct {
	b *Breakers
	l LabelerLookup
}

func (g gatedLabelers) LabelerFor(ctx context.Context, repo string) (gitprov.Labeler, error) {
	host, err := g.l.LabelerFor(ctx, repo)
	if err != nil || host == nil {
		return host, err
	}
	return gatedLabeler{g.b, host, []Dependency{DepCredentialsService, g.b.forge(repo)}}, nil
}

type gatedLabeler struct {
	b    *Breakers
	l    gitprov.Labeler
	deps []Dependency
}

func (g gatedLabeler) Supported() bool { return g.l.Supported() }

func (g gatedLabeler) EnsureLabel(ctx context.Context, name, colour, description string) error {
	return g.b.Call(func() error { return g.l.EnsureLabel(ctx, name, colour, description) }, g.deps...)
}

func (g gatedLabeler) AddLabels(ctx context.Context, number int, runID string, names []string) error {
	return g.b.Call(func() error { return g.l.AddLabels(ctx, number, runID, names) }, g.deps...)
}

func (g gatedLabeler) RemoveLabels(ctx context.Context, number int, runID string, names []string) error {
	return g.b.Call(func() error { return g.l.RemoveLabels(ctx, number, runID, names) }, g.deps...)
}

func (g gatedLabeler) ListOpenPRLabels(ctx context.Context) (open map[int]gitprov.OpenPR, err error) {
	err = g.b.Call(func() (err error) {
		open, err = g.l.ListOpenPRLabels(ctx)
		return err
	}, g.deps...)
	return open, err
}

func (g gatedLabeler) PRLabels(ctx context.Context, number int) (state gitprov.PRState, names []string, err error) {
	err = g.b.Call(func() (err error) {
		state, names, err = g.l.PRLabels(ctx, number)
		return err
	}, g.deps...)
	return state, names, err
}

// tagHost names the dependency of an untagged HTTP failure, so its breaker
// counts it. Anything else stays as it is.
func tagHost(forge Dependency, err error) error {
	var (
		a *httpjson.ServiceAnswer
		s *httpjson.StatusError
	)
	if errors.As(err, &a) || errors.As(err, &s) || errors.Is(err, httpjson.ErrServiceUnreachable) {
		return TagCall(forge, err, err)
	}
	return err
}

// Land counts an outage of the host or the service on its breaker, whichever
// landing met it.
func (b *Breakers) Land(h LandHost) LandHost {
	if b == nil || h == nil {
		return h
	}
	return gatedLand{h, b}
}

type gatedLand struct {
	LandHost
	b *Breakers
}

func (g gatedLand) LandFacts(ctx context.Context, repo, runID string, tasks ...TaskPin) (f LandFacts, err error) {
	held := g.b.Call(func() error {
		f, err = g.LandHost.LandFacts(ctx, repo, runID, tasks...)
		forge := g.b.forge(repo)
		err, f.ReadErr = tagHost(forge, err), tagHost(forge, f.ReadErr)
		if err != nil {
			return err
		}
		return f.ReadErr
	}, DepCredentialsService, g.b.forge(repo))
	if errors.Is(held, ErrHeld) {
		return LandFacts{}, held
	}
	return f, err
}

func (g gatedLand) Merge(ctx context.Context, m LandMerge) (out gitprov.MergeOutcome, err error) {
	err = g.b.Call(func() (err error) {
		out, err = g.LandHost.Merge(ctx, m)
		return tagHost(g.b.forge(m.Repo), err)
	}, DepCredentialsService, g.b.forge(m.Repo))
	return out, err
}

func (g gatedLand) SetDraft(ctx context.Context, m LandMerge, draft bool) error {
	return g.b.Call(func() error {
		return tagHost(g.b.forge(m.Repo), g.LandHost.SetDraft(ctx, m, draft))
	}, DepCredentialsService, g.b.forge(m.Repo))
}

func (b *Breakers) resumeLauncher(l ResumeLauncher) ResumeLauncher {
	if b == nil || l == nil {
		return l
	}
	return gatedResume{b, l}
}

type gatedResume struct {
	b *Breakers
	l ResumeLauncher
}

func (g gatedResume) Resume(ctx context.Context, r ResumeRequest) (run string, err error) {
	err = g.b.Call(func() (err error) {
		run, err = g.l.Resume(ctx, r)
		return err
	}, g.b.compute(), DepCredentialsService)
	return run, err
}

func (g gatedResume) Close(ctx context.Context, r ResumeRequest, reason string) error {
	return g.b.Call(func() error { return g.l.Close(ctx, r, reason) }, g.b.compute(), DepCredentialsService)
}
