package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// The CLI's half of the build lease (T8; D1543, D1548, D1550, F19, F22): the
// writer that reserves a build's estimated cost before its submission and gives
// back what the build did not spend after it, so the caps bound image builds
// the way they bound runs. What it reserves is the price the Cloud Billing
// catalog carries for the build's machine type and region, times the fixed
// build timeout, and a price that is missing or unknown refuses the build
// rather than defaulting to a number of this binary's or of any config
// (internal/budget/buildcost.go; D1550).
//
// The lease is judged by internal/budget's own predicate, over the nodes the
// database rules read, so a build meets the same per-run cap, day caps,
// maxReserve and switches a run does, and in observe mode the cap refusal comes
// back as an advisory the build proceeds under (D1548). The over-cap refusal
// names the estimate, the cap, the day's counted figure — this repository's
// jobs and its settled builds together — and the one command that raises that
// cap, and it exits non-zero, because nothing was submitted.
//
// Where the money lives: the reservation goes into the day counters a run's own
// lease writes (spend/<day>/repos/<slug>/counted and spend/<day>/global/
// counted), and settling or releasing moves it back out — a release lowers
// those counters, a spend raises the day's spent leaves. Those leaves are
// written with the etag the read carried and read again when a concurrent
// writer moved them first, which is this writer's version of the guard a run's
// write gets from the rules: the CLI writes as a budget admin, so no rule
// computes its delta for it, and without the etag two writers of one counter
// could lose each other's move.
//
// Which half is written first depends on which way the half-written state
// fails. Taking a lease counts the money first and writes the lease node after
// it: the node is what a later reclaim reads to know what a dead CLI still
// holds, so an open lease whose reservation the day never counted is one
// reclaim would subtract from a counter that never held it — the day short by a
// reservation and the caps no longer biting. With the counters first that state
// cannot come about: the worst a failure leaves is a day counting a reservation
// no lease holds, which the caps still see and which nothing pays out a second
// time. Moving a lease this command already holds writes the node first and the
// counters after it, the same reason read the other way round: the day then
// holds at least what the lease still counts and never less, so a half-written
// settle or release refuses a later build rather than letting one past a cap.

// buildPricer is the price lookup a lease is sized from. internal/budget's
// Pricer is the real one: it reads the catalog once per command, on the
// caller's own credentials. It is an interface so a test can price a build
// with a book of its own, which is the one thing an estimator test cannot do
// from this side of the package.
type buildPricer interface {
	Rate(ctx context.Context, machineType, region string) (budget.BuildRate, error)
}

// imageCost is one command's build leases: one repository, one project's budget
// database, one price lookup.
//
// The machine type and the region are held as strings rather than as the config
// they came from, because there are two callers of this writer and only one of
// them has a config: `fugaro image build` and `fugaro image refresh` run at a
// checkout and read them from fugaro.yaml, while the catalog check job runs in
// a Cloud Run job with no checkout at all and carries them in its assignment
// (catalogCheckSpec.MachineType and BuildRegion, rendered from the same local
// config by fugaro update). One writer, two sources, and nothing else here
// differs between them.
type imageCost struct {
	db      *rtdb.Client
	machine string
	region  string
	// repo is the repository as a person writes it (owner/name) and slug its
	// database key. The refusal names the first and the paths are the second,
	// and both come from the same checkout the build comes from. A catalog
	// build's lease is the project's and names neither: its slug is
	// budget.CatalogBuildLeasesSlug, the project's own key.
	repo string
	slug string
	who  string
	// alsoSlugs are the lease families a reclaim closes beside the command's
	// own: the repositories a catalog build's key moved away from, whose
	// per-repository leases a release behind wrote for the same builds. A
	// lease left there by a CLI that died is reclaimed too, so the move
	// orphans nothing (D3811).
	alsoSlugs []string
	pricer    buildPricer
	now       func() time.Time
}

func newImageCost(db *rtdb.Client, machine, region, repo, slug, who string, alsoSlugs []string, pricer buildPricer) *imageCost {
	return &imageCost{db: db, machine: machine, region: region, repo: repo, slug: slug, who: who, alsoSlugs: alsoSlugs, pricer: pricer, now: time.Now}
}

// BuildOverCapError is the refusal of an image build no cap has room for
// (D1543). It carries what the operator needs to decide what to do — what the
// build reserves at most, the cap it met, what the day already counts, and the
// one command that raises that cap — and the command exits non-zero, because
// nothing was built.
type BuildOverCapError struct {
	Machine  string
	Region   string
	Estimate budget.Micros // the build timeout at the machine's rate
	Cap      budget.Micros // the cap the build met
	Scope    budget.Scope  // whose cap: the run's, the repository's day, or the project's day
	Spent    budget.Micros // the counter that cap compared; zero for the per-run cap
	Command  string        // the one `fugaro budget set` that raises it
	Detail   string        // the predicate's own words for this state
}

func (e *BuildOverCapError) Error() string {
	spent := ""
	switch e.Scope {
	case budget.ScopeRepo:
		spent = fmt.Sprintf(", with %s counted today by this repository's jobs and its settled builds", usdFixed(e.Spent.USD()))
	case budget.ScopeGlobal:
		spent = fmt.Sprintf(", with %s counted today across the project by jobs and settled builds", usdFixed(e.Spent.USD()))
	}
	return fmt.Sprintf("this image build of %s in %s reserves %s at most (the %d s build timeout at the machine's rate, read from the Cloud Billing catalog), and %s%s: raise the cap with `%s`, or build images on a smaller machine type (build.machine_type in fugaro.yaml) so each build reserves less",
		e.Machine, e.Region, usdFixed(e.Estimate.USD()), budget.MaxBuildSeconds, e.Detail, spent, e.Command)
}

// buildUnpricedError is a build whose cost could not be estimated: the catalog
// has no row for its machine in its region, or the read failed. The owner's
// ruling of 2026-11-10 is that an estimate that cannot be made never stops a
// build, so openBuildLease runs it uncounted after one line that says so, the
// way it runs a build on an installation with no budget backend.
type buildUnpricedError struct{ cause error }

func (e *buildUnpricedError) Error() string { return e.cause.Error() }
func (e *buildUnpricedError) Unwrap() error { return e.cause }

// take reserves the estimate for one build and returns the lease that holds it.
// The advisory is the cap refusal observe mode let through, which the caller
// prints: the build proceeds, and the day counts what it reserved (D1548).
//
// A build this command may not submit — a switch, no room in
// the day or the run, a price read that failed — returns an error and writes
// nothing.
func (c *imageCost) take(ctx context.Context, id string) (budget.BuildLease, *budget.Decision, error) {
	rate, err := c.pricer.Rate(ctx, c.machine, c.region)
	var noPrice *budget.NoPriceError
	switch {
	case errors.As(err, &noPrice):
		return budget.BuildLease{}, nil, &buildUnpricedError{cause: userErr("%v", err)}
	case err != nil:
		return budget.BuildLease{}, nil, &buildUnpricedError{cause: remote(fmt.Errorf("the price of this image build could not be read: %w", err))}
	}
	now := c.now()
	want := budget.BuildLease{
		State:       budget.BuildLeaseOpen,
		Repo:        c.slug,
		ID:          id,
		By:          c.who,
		MachineType: rate.MachineType,
		Region:      rate.Region,
		SKUs:        rate.SKUs,
		PriceReadAt: rate.ReadAt.UnixMilli(),
		Reserved:    rate.Estimate(),
		StartedAt:   now.UnixMilli(),
		Exp:         budget.BuildLeaseDeadline(now).UnixMilli(),
	}
	if want.Reserved <= 0 {
		return budget.BuildLease{}, nil, remote(fmt.Errorf("the rate for %s in %s came back as nothing, so there is no reservation to take", rate.MachineType, rate.Region))
	}

	path := want.Path()
	_, etag, found, err := c.readLease(ctx, path)
	if err != nil {
		return budget.BuildLease{}, nil, err
	}
	if found {
		// One id names one submission: a lease already under this id is a
		// command run twice with the same name, and the first lease may be
		// holding money this one would count twice.
		return budget.BuildLease{}, nil, userErr("a build lease already exists at /%s: a build id names one submission, so this build is not submitted under it; give the build another id, or give the first one back if its CLI died", path)
	}

	read, err := c.read(ctx, want.Day())
	if err != nil {
		return budget.BuildLease{}, nil, err
	}
	d := budget.EvaluateBuild(budget.Write{Op: budget.OpLease, Day: want.Day(), Amount: want.Reserved},
		read.State, read.Caps, read.Kills, now)
	if !d.Allow {
		return budget.BuildLease{}, nil, c.refuse(d, read.Caps, want, read.State)
	}
	// The counters first and the lease node after them: see the file's comment.
	moved, err := c.raiseCounters(ctx, want, now)
	if err != nil {
		return budget.BuildLease{}, nil, err
	}
	if err := c.putLease(ctx, path, etag, want); err != nil {
		return budget.BuildLease{}, nil, c.giveBackCounters(ctx, moved, err)
	}
	return want, d.Advisory, nil
}

// counterGuard is one more judgement of the build before a day counter is
// written: the caps a take judged it with are the caps of a read taken before
// the write, and no rule re-checks them for a writer on IAM credentials.
type counterGuard func(ctx context.Context) error

// counterMove is one day-counter leaf a take raised, and by how much: what a
// failure further along gives back.
type counterMove struct {
	Path  string
	Delta budget.Micros
}

// raiseCounters raises the two day counters a build's reservation is counted in
// — the repository's and the project's — and keeps the caps true while it does.
//
// The judgement take made ran against a read taken before the first write, and
// this writer is IAM: no rule re-checks the cap for it, so two builds racing
// for the last room under a cap, or a run's own lease landing in between, would
// both go through on the strength of that one stale read. Every leaf is
// therefore read, the build judged again against a fresh read, and only then
// written — and a leaf a concurrent writer moved is read and judged again on
// the retry (addLeaf). A build that no longer fits is refused with the refusal
// the first judgement would have given, and nothing of it is counted.
//
// The judgement takes this take's own writes back out of what it reads: a fresh
// read carries the reservations this take has already counted, and judging the
// same money twice would refuse a build that fits.
func (c *imageCost) raiseCounters(ctx context.Context, want budget.BuildLease, now time.Time) ([]counterMove, error) {
	var moved []counterMove
	day := want.Day()
	guard := func(ctx context.Context) error {
		again, err := c.read(ctx, day)
		if err != nil {
			return err
		}
		again.State.Repo = withoutThisTake(again.State.Repo, budget.PathSpendRepo(day, c.slug), moved)
		again.State.Global = withoutThisTake(again.State.Global, budget.PathSpendGlobal(day), moved)
		d := budget.EvaluateBuild(budget.Write{Op: budget.OpLease, Day: day, Amount: want.Reserved},
			again.State, again.Caps, again.Kills, now)
		if !d.Allow {
			return c.refuse(d, again.Caps, want, again.State)
		}
		return nil
	}
	for _, counter := range []string{budget.PathSpendRepo(day, c.slug), budget.PathSpendGlobal(day)} {
		if err := c.addLeaf(ctx, counter+"/counted", want.Reserved, guard); err != nil {
			return nil, c.giveBackCounters(ctx, moved, err)
		}
		moved = append(moved, counterMove{Path: counter + "/counted", Delta: want.Reserved})
	}
	return moved, nil
}

// withoutThisTake is a fresh counter read with this take's own counted money
// taken back out of it: what a judgement of the same build would have seen
// before this take wrote. A subtraction that goes below zero is a concurrent
// release of the reservation itself — "nothing counted" is the honest figure,
// and not the negative node the predicate refuses as corrupt.
func withoutThisTake(c budget.Counters, counter string, moved []counterMove) budget.Counters {
	for _, m := range moved {
		if m.Path == counter+"/counted" {
			c.Counted -= m.Delta
		}
	}
	if c.Counted < 0 {
		c.Counted = 0
	}
	return c
}

// giveBackCounters takes back what a take raised when the take does not finish,
// and says what it could not take back. A counter it could not is a day
// counting money no lease holds: the caps still see it — the safe direction,
// since nothing pays it out a second time — and the error names it, because
// nothing else can.
func (c *imageCost) giveBackCounters(ctx context.Context, moved []counterMove, cause error) error {
	var stuck []string
	for i := len(moved) - 1; i >= 0; i-- {
		if err := c.addLeaf(ctx, moved[i].Path, -moved[i].Delta, nil); err != nil {
			stuck = append(stuck, moved[i].Path)
		}
	}
	if len(stuck) > 0 {
		return remote(fmt.Errorf("%w\n/%s could not be given back: the day counts money no lease holds, which the caps still see and no release pays out a second time", cause, strings.Join(stuck, "/, /")))
	}
	return remote(fmt.Errorf("%w\nnothing of this build is counted and no lease holds it", cause))
}

// settle records what the build really spent and gives the rest back. actual is
// the build's own figure — Cloud Build's billed build time — and never more
// than the lease holds.
func (c *imageCost) settle(ctx context.Context, l budget.BuildLease, actual budget.Micros) (budget.BuildLease, error) {
	after, err := l.Settle(actual)
	if err != nil {
		return budget.BuildLease{}, userErr("settling the build lease at /%s: %v", l.Path(), err)
	}
	return c.transition(ctx, l, after)
}

// release gives the whole reservation back: the build never ran, or its
// submission failed before Cloud Build billed anything.
func (c *imageCost) release(ctx context.Context, l budget.BuildLease) (budget.BuildLease, error) {
	after, err := l.Release()
	if err != nil {
		return budget.BuildLease{}, userErr("releasing the build lease at /%s: %v", l.Path(), err)
	}
	return c.transition(ctx, l, after)
}

// reclaim closes the leases a CLI that died mid-build left open, and reports
// how many it closed. A command calls it before it submits a build, so a
// reservation no process holds any more is given back before this build is
// judged against the day.
//
// It closes its own lease family and every family in alsoSlugs — a catalog
// build's key moved to the project's, and a release behind left the same
// builds' leases under the repositories' (leaseSlugs) — so the move abandons
// nothing and no reservation stays counted for good.
//
// A lease whose build may still be running is left alone: only a lease past its
// own deadline is abandoned (internal/budget's BuildLease.Abandoned), and a
// lease the predicate would refuse a release for — one from a day older than
// yesterday — is closed without a counter write, because the counter it
// reserved from belongs to a day no cap compares against any more and paying it
// back there would change a figure nothing reads.
func (c *imageCost) reclaim(ctx context.Context) (int, error) {
	now, today := c.now(), budget.Day(c.now())
	closed := 0
	for _, slug := range c.leaseSlugs() {
		n, err := c.reclaimFamily(ctx, slug, now, today)
		closed += n
		if err != nil {
			return closed, err
		}
	}
	return closed, nil
}

// leaseSlugs is every lease family this command reclaims: its own, and the
// repositories a catalog build's key moved away from (alsoSlugs), whose
// per-repository leases a release behind wrote for the same builds.
func (c *imageCost) leaseSlugs() []string {
	slugs := make([]string, 0, 1+len(c.alsoSlugs))
	slugs = append(slugs, c.slug)
	for _, s := range c.alsoSlugs {
		if s != "" && s != c.slug && !slices.Contains(slugs, s) {
			slugs = append(slugs, s)
		}
	}
	return slugs
}

func (c *imageCost) reclaimFamily(ctx context.Context, slug string, now time.Time, today int64) (int, error) {
	var leases map[string]budget.BuildLease
	if _, err := c.db.Get(ctx, budget.PathBuildLeases(slug), &leases); err != nil {
		return 0, remote(fmt.Errorf("the build leases at /%s could not be read, so no abandoned one could be given back: %w", budget.PathBuildLeases(slug), err))
	}
	closed := 0
	for _, key := range slices.Sorted(maps.Keys(leases)) {
		l := leases[key]
		// The child key is the id escaped for a path (budget.Key), while the
		// lease carries the id as it was taken: comparing the two raw would read
		// every lease whose id holds a dot, a slash or another character RTDB
		// forbids in a key as one whose name does not match the node it was read
		// from, leave it open and keep its reservation counted for good. A key
		// that does not unescape is not one this writer made, and the write below
		// would go to a node of its own — so it is left alone, which is the side
		// that keeps the money counted.
		id, err := budget.Unkey(key)
		if err != nil || l.ID != id || l.Repo != slug || !l.Abandoned(now) {
			continue
		}
		after, err := l.Reclaim()
		if err != nil {
			continue // an open lease with no deadline: whether its build is still running is not something this can answer
		}
		if l.Day() < today-1 {
			if err := c.closeStale(ctx, l, after); err != nil {
				return closed, err
			}
			closed++
			continue
		}
		if _, err := c.transition(ctx, l, after); err != nil {
			return closed, err
		}
		closed++
	}
	return closed, nil
}

// transition moves a lease this command holds: it re-reads the node, refuses if
// another process closed the lease while this one was building, and writes the
// move.
func (c *imageCost) transition(ctx context.Context, before, after budget.BuildLease) (budget.BuildLease, error) {
	path := before.Path()
	if path == "" {
		return budget.BuildLease{}, remote(fmt.Errorf("this build lease does not name the node it belongs at (repo %q, id %q)", before.Repo, before.ID))
	}
	cur, etag, found, err := c.readLease(ctx, path)
	if err != nil {
		return budget.BuildLease{}, err
	}
	switch {
	case !found:
		return budget.BuildLease{}, remote(fmt.Errorf("the build lease at /%s is gone: another process released it, and this build's money is accounted for there", path))
	case cur.State != before.State || cur.Released != before.Released || cur.Settled != before.Settled:
		return budget.BuildLease{}, remote(fmt.Errorf("the build lease at /%s is %s there and %s here: another process closed it while this one was building, so nothing was written", path, oneLine(cur.State), oneLine(before.State)))
	}
	return after, c.writeWith(ctx, path, etag, before, after)
}

// closeStale closes a reclaimed lease whose day no longer takes a release,
// without touching a counter: see reclaim.
func (c *imageCost) closeStale(ctx context.Context, before, after budget.BuildLease) error {
	path := before.Path()
	cur, etag, found, err := c.readLease(ctx, path)
	if err != nil || !found || cur.State != before.State {
		return err
	}
	if err := c.db.PutIfMatch(ctx, path, etag, after); err != nil {
		return remote(fmt.Errorf("closing the abandoned build lease at /%s: %w", path, err))
	}
	return nil
}

// putLease writes the lease's own node.
func (c *imageCost) putLease(ctx context.Context, path, etag string, after budget.BuildLease) error {
	if err := c.db.PutIfMatch(ctx, path, etag, after); err != nil {
		if errors.Is(err, rtdb.ErrPrecondition) {
			return remote(fmt.Errorf("the build lease at /%s changed while it was written: run the build again", path))
		}
		return remote(fmt.Errorf("writing the build lease at /%s: %w", path, err))
	}
	return nil
}

// writeWith moves a lease this command already holds: the node first and the
// day's counters after it, the other way round from a take and for the reason
// the file's comment gives — the day then holds at least what the lease still
// counts, so a failure here refuses a later build rather than letting one past
// a cap.
//
// The repository counter is the lease's own (before.Repo), not the command's
// slug: a take counts under the command's key, but a reclaim may close a lease
// of another family (reclaim), and its money is counted in that family's day.
func (c *imageCost) writeWith(ctx context.Context, path, etag string, before, after budget.BuildLease) error {
	if err := c.putLease(ctx, path, etag, after); err != nil {
		return err
	}
	day := after.Day()
	repo := budget.PathSpendRepo(day, before.Repo)
	for _, counter := range []string{repo, budget.PathSpendGlobal(day)} {
		for _, m := range []struct {
			leaf  string
			delta budget.Micros
		}{
			{"/counted", after.Outstanding() - before.Outstanding()},
			{"/spent", after.Settled - before.Settled},
		} {
			if m.delta == 0 {
				continue
			}
			if err := c.addLeaf(ctx, counter+m.leaf, m.delta, nil); err != nil {
				return remote(fmt.Errorf("%w\nthe build lease at /%s is written as %s and the day's counters are not, so the day still counts what this build gave back: `fugaro budget show` says what it holds, and the counters of %s are /%s and /%s",
					err, path, oneLine(after.State), budget.DayDate(day), repo, budget.PathSpendGlobal(day)))
			}
		}
	}
	return nil
}

// addLeaf moves one day-counter leaf by delta, conditionally: the leaf is read,
// guard — when there is one — given its last look at the state, and the leaf
// written with the etag that read carried; a leaf a concurrent writer moved is
// read and judged again, so neither writer's move is lost and a cap judged
// before the write is still true at it. A counter is never written as a
// negative, which is a state the predicate refuses and no release can be right
// about.
func (c *imageCost) addLeaf(ctx context.Context, path string, delta budget.Micros, guard counterGuard) error {
	for attempt := 1; attempt <= setAttempts; attempt++ {
		var cur budget.Micros
		etag, found, err := c.db.GetETag(ctx, path, &cur)
		if err != nil {
			return fmt.Errorf("reading /%s: %w", path, err)
		}
		if !found && delta < 0 {
			return fmt.Errorf("/%s holds nothing, so the money this build gives back is not there to give", path)
		}
		if cur+delta < 0 {
			return fmt.Errorf("/%s holds %s, and this build gives back more than that", path, usdFixed(cur.USD()))
		}
		if guard != nil {
			if err := guard(ctx); err != nil {
				return err
			}
		}
		if err := c.db.PutIfMatch(ctx, path, etag, cur+delta); err == nil {
			return nil
		} else if !errors.Is(err, rtdb.ErrPrecondition) {
			return fmt.Errorf("writing /%s: %w", path, err)
		}
		// Another process moved this counter: read it again, judge it again and
		// add to what is there now.
	}
	return fmt.Errorf("/%s kept changing under the write (%d attempts)", path, setAttempts)
}

// read is the caps, switches and counters a lease is judged against, for one
// day, read the way the database rules read them: an unreadable node refuses
// the build (fail closed).
func (c *imageCost) read(ctx context.Context, day int64) (budget.BuildRead, error) {
	read, err := budget.ReadBuildState(ctx, c.db, c.slug, day)
	if err != nil {
		return budget.BuildRead{}, remote(fmt.Errorf("the budget database could not be read, so this image build is not submitted (fail closed): %w", err))
	}
	return read, nil
}

func (c *imageCost) readLease(ctx context.Context, path string) (budget.BuildLease, string, bool, error) {
	var l budget.BuildLease
	etag, found, err := c.db.GetETag(ctx, path, &l)
	if err != nil {
		return budget.BuildLease{}, "", false, remote(fmt.Errorf("reading /%s: %w", path, err))
	}
	return l, etag, found, nil
}

// refuse words a decision that does not allow the build. A cap the build met is
// the one an operator can raise, so it gets BuildOverCapError and names the
// command; a switch, an unset cap and maxReserve are states to fix on their own
// terms, and the predicate's own words are the refusal.
func (c *imageCost) refuse(d budget.Decision, caps budget.Caps, want budget.BuildLease, st budget.BuildState) error {
	switch d.Reason {
	case budget.ReasonRepoDailyCap, budget.ReasonGlobalDailyCap, budget.ReasonRunCap:
		over := &BuildOverCapError{Machine: want.MachineType, Region: want.Region, Estimate: want.Reserved,
			Scope: d.Scope, Detail: oneLine(d.Detail)}
		switch d.Reason {
		case budget.ReasonRepoDailyCap:
			over.Command, over.Cap = c.repoDailyCommand(caps)
			over.Spent = st.Repo.Counted
		case budget.ReasonGlobalDailyCap:
			over.Command = "fugaro budget set --global --daily <usd>"
			over.Cap, _ = caps.GlobalDaily()
			over.Spent = st.Global.Counted
		case budget.ReasonRunCap:
			over.Command, over.Cap = c.perRunCommand(caps)
		}
		return &ExitError{Code: ExitUserError, Err: over}
	case budget.ReasonMaxReserve:
		return userErr("this image build is not submitted: %s; raise it with `fugaro budget set --global --max-reserve <usd>` once you have read what a %s build can cost, or build images on a machine type whose %d s timeout fits under the limit",
			oneLine(d.Detail), want.MachineType, budget.MaxBuildSeconds)
	default:
		return userErr("this image build is not submitted: %s", oneLine(d.Detail))
	}
}

// repoDailyCommand is the one `fugaro budget set` that raises the daily cap a
// build met, and the value it raises: the repository's own cap when it has one,
// else the default for repositories without one. The predicate compares the
// repository's day counter against the repository's own side first, so raising
// any other side would change nothing about this build.
//
// A lease with no repository (c.repo empty) is a catalog build's, charged to
// the project's key: no `--repo` reaches that key, so the cap it met is the
// default for repositories without one and the command names the default.
func (c *imageCost) repoDailyCommand(caps budget.Caps) (string, budget.Micros) {
	if c.repo != "" && caps.Repo != nil && caps.Repo.DailyMicros != nil {
		return "fugaro budget set --repo " + c.repo + " --daily <usd>", *caps.Repo.DailyMicros
	}
	cap, _ := caps.RepoDaily()
	return "fugaro budget set --defaults --daily <usd>", cap
}

// perRunCommand is the same for the per-run cap. The predicate takes it as the
// smaller of two sides — the repository's own or the default for repositories
// without one on one side, the project's on the other (Caps.PerRun) — so the
// command names the side that is set and smaller, and the repository's own cap
// is distinguished from the defaults because raising the one the repository
// does not fall back on would change nothing. A lease with no repository (a
// catalog build's, repoDailyCommand) has no repository side to name.
func (c *imageCost) perRunCommand(caps budget.Caps) (string, budget.Micros) {
	repo, repoSet := caps.RepoPerRun()
	global, globalSet := caps.GlobalPerRun()
	switch {
	case repoSet && (!globalSet || repo <= global):
		if c.repo != "" && caps.Repo != nil && caps.Repo.PerRunMicros != nil {
			return "fugaro budget set --repo " + c.repo + " --per-run <usd>", repo
		}
		return "fugaro budget set --defaults --per-run <usd>", repo
	case globalSet:
		return "fugaro budget set --global --per-run <usd>", global
	default:
		// No per-run cap anywhere refuses with ReasonNoCap, not with this
		// error, so this arm is the unreachable one.
		return "fugaro budget set --defaults --per-run <usd>", 0
	}
}
