package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// Every call a daemon makes outside itself goes through landCalls, so the points
// these tests stop it at are the ones it has, whatever steps a landing has then.

var errLandCall = errors.New("no answer")

type landCalls struct {
	names []string
	dead  bool
	// at runs in place of the n-th call, from 1.
	at func(n int, do func() error) error
}

func (p *landCalls) call(name string, do func() error) error {
	if p.dead {
		return errLandCall
	}
	p.names = append(p.names, name)
	if p.at == nil {
		return do()
	}
	return p.at(len(p.names), do)
}

func (p *landCalls) RoundTrip(r *http.Request) (resp *http.Response, err error) {
	err = p.call(r.Method+" "+r.URL.Path, func() (err error) {
		resp, err = http.DefaultTransport.RoundTrip(r)
		return err
	})
	if err != nil && resp != nil {
		// Read to its end, or the connection is not used again.
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		resp = nil
	}
	return resp, err
}

// calledHost embeds nothing, so a new method of LandHost does not compile here
// until it is a point too.
type calledHost struct {
	p *landCalls
	w *landWorld
}

var _ orchestrator.LandHost = calledHost{}

func (h calledHost) LandFacts(ctx context.Context, repo, run string) (f orchestrator.LandFacts, err error) {
	err = h.p.call("LandFacts", func() (err error) { f, err = h.w.host.LandFacts(ctx, repo, run); return err })
	return f, err
}

func (h calledHost) LandStanding(ctx context.Context, repo string) (policy projectpolicy.LandingPolicy, stopped string, err error) {
	err = h.p.call("LandStanding", func() (err error) { policy, stopped, err = h.w.host.LandStanding(ctx, repo); return err })
	return policy, stopped, err
}

func (h calledHost) LandReview(ctx context.Context, ask orchestrator.ReviewAsk) (r orchestrator.LandReview, err error) {
	err = h.p.call("LandReview", func() (err error) { r, err = h.w.host.LandReview(ctx, ask); return err })
	if errors.Is(err, errLandCall) {
		err = fmt.Errorf("%w: %w", orchestrator.ErrReviewUnread, err)
	}
	return r, err
}

func (h calledHost) LandJudged(ctx context.Context, ask orchestrator.ReviewAsk) (j orchestrator.LandJudged, err error) {
	err = h.p.call("LandJudged", func() (err error) { j, err = h.w.host.LandJudged(ctx, ask); return err })
	if errors.Is(err, errLandCall) {
		err = fmt.Errorf("%w: %w", orchestrator.ErrJudgeUnread, err)
	}
	return j, err
}

func (h calledHost) SetDraft(ctx context.Context, m orchestrator.LandMerge, draft bool) error {
	return h.p.call("SetDraft", func() error { return h.w.host.SetDraft(ctx, m, draft) })
}

func (h calledHost) Merge(ctx context.Context, m orchestrator.LandMerge) (out gitprov.MergeOutcome, err error) {
	err = h.p.call("Merge", func() (err error) { out, err = h.w.merge(m); return err })
	return out, err
}

type calledJobs struct {
	p *landCalls
	*preparing
}

func (j calledJobs) PrepareFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) (t orchestrator.StoredTask, err error) {
	err = j.p.call("PrepareFollowUp", func() (err error) { t, err = j.preparing.PrepareFollowUp(ctx, req); return err })
	return t, err
}

func (j calledJobs) LaunchFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) error {
	return j.p.call("LaunchFollowUp", func() error { return j.preparing.LaunchFollowUp(ctx, req) })
}

type calledRuns struct {
	p *landCalls
	*tickReader
}

func (r calledRuns) Runs(ctx context.Context, ids []string) (out []orchestrator.RunReport, err error) {
	err = r.p.call("Runs", func() (err error) { out, err = r.tickReader.Runs(ctx, ids); return err })
	return out, err
}

// landWorld is one item to land, and everything that outlives a daemon.
type landWorld struct {
	*landHarness
	jobs   *preparing
	where  string
	review bool
	merged int
	minted int
	// again counts the merges asked of a pull request that was merged already.
	again int
}

var (
	landHosts = []string{"github", "bitbucket", "bitbucket, which merges later"}
	landKinds = []string{"ordinary", "signed review", "judged draft"}
)

// landWorlds makes the same world again and again over one database server: one
// each would use up the machine's ports.
func landWorlds(t *testing.T, kind, where string) func() *landWorld {
	t.Helper()
	first := newLandWorld(t, kind, where)
	db, host := first.db.Value(""), *first.host
	return func() *landWorld {
		first.db.Set("", db)
		fresh := host
		fresh.facts = maps.Clone(host.facts)
		h := *first.harness
		h.reader, h.sink = &tickReader{}, &tickSink{}
		sweep := &sweepHarness{harness: &h, clock: &mergeClock{at: o6Now()}, health: first.health}
		return &landWorld{landHarness: &landHarness{sweep, &fresh}, jobs: &preparing{}, where: where, review: first.review}
	}
}

func newLandWorld(t *testing.T, kind, where string) *landWorld {
	t.Helper()
	w := &landWorld{where: where, jobs: &preparing{}}
	switch kind {
	case "ordinary":
		w.landHarness = oneReady(t)
	case "signed review":
		r := needsReview(t, 4)
		w.landHarness, w.review = r.landHarness, true
	case "judged draft":
		w.landHarness, _ = oneJudged(t)
		withFollowUps(w.landHarness)
		w.host.set(landRunA, func(f *orchestrator.LandFacts) { f.DraftsByHand = where != "github" })
		if why := w.pick(landPick()); why != "" {
			t.Fatal(why)
		}
	}
	return w
}

// merge is a host that merges one pull request once, and says so as where does.
func (w *landWorld) merge(m orchestrator.LandMerge) (gitprov.MergeOutcome, error) {
	pr := w.host.facts[landRunA].Read.PR
	w.host.merges = append(w.host.merges, m)
	if pr.State == gitprov.PRMerged {
		w.again++
	}
	switch {
	case pr.State != gitprov.PROpen && w.where == "github":
		return "", gitprov.ErrPRNotOpen
	case pr.State != gitprov.PROpen:
		return gitprov.MergeAlready, nil
	case pr.Draft:
		return "", fmt.Errorf("%w: it is a draft", gitprov.ErrMergeRefused)
	case w.where == landHosts[2]:
		w.merged = 1 // by itself, however often it is asked
		return gitprov.MergeStarted, nil
	}
	w.merged++
	w.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
	return gitprov.MergeDone, nil
}

// passes is what happens beside the daemons between two cycles: a merge ends, a
// review ends and a person does what a question asked.
func (w *landWorld) passes() {
	if w.merged > 0 {
		w.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
	}
	s := w.state()
	if item, _ := s.Item("wi-1"); item.Landing != nil && item.Landing.Step == orchestrator.LandStepPerson {
		w.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.Draft = f.Read.PR.Draft && !f.DraftsByHand })
	}
	w.reader.reports = nil
	for _, run := range w.reviewRuns() {
		w.reader.reports = append(w.reader.reports, orchestrator.RunReport{RunID: run, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded, PRNumber: 7})
	}
	w.clock.at = w.clock.at.Add(11 * time.Minute)
}

func (w *landWorld) reviewRuns() []string {
	var runs []string
	for _, step := range w.jobs.steps {
		if run, ok := strings.CutPrefix(step, "start "); ok && !slices.Contains(runs, run) {
			runs = append(runs, run)
		}
	}
	return runs
}

// landDaemon is one daemon process: nothing in it outlives it.
type landDaemon struct {
	*landCalls
	tick   *orchestrator.Tick
	health *orchestrator.DaemonHealth
}

func (w *landWorld) daemon() *landDaemon {
	w.t.Helper()
	p := &landCalls{}
	db, err := rtdb.New(w.db.URL, rtdb.Auth{IDToken: func() string { return "" }}, rtdb.WithHTTPClient(&http.Client{Transport: p}))
	if err != nil {
		w.t.Fatal(err)
	}
	d := &landDaemon{p, nil, orchestrator.NewDaemonHealth(db, daemonID, &stubLease{held: true}, w.clock.now)}
	d.tick = &orchestrator.Tick{Store: mustNode(w.t, db, nil), Runs: calledRuns{p, w.reader}, Launcher: calledJobs{p, w.jobs}, Caps: o6Caps(), Now: w.clock.now,
		Mint: func(time.Time) (string, error) {
			w.minted++
			return fmt.Sprintf("20261107-1000%02d-f0f0", w.minted), nil
		},
		Notifier: w.sink, SweepStore: d.health, Audit: mustAudit(w.t, db, w.clock.now),
		Land: orchestrator.LandSeams{Host: calledHost{p, w}, Policy: w.host.policy}}
	for range w.landHarness.tick.Nodes {
		d.tick.Nodes = append(d.tick.Nodes, mustShardNode(w.t, db, nil, orchestrator.ShardBacklog))
	}
	return d
}

// cycle is one cycle and its health write. What it could not do, the next does.
func (d *landDaemon) cycle() {
	_, err := d.tick.Step(context.Background())
	_ = d.health.Cycle(context.Background(), err, d.tick.States(), nil, d.tick.Sweep())
}

func (w *landWorld) settled() bool {
	s := w.state()
	item, _ := s.Item("wi-1")
	return item.Phase.Done() && !slices.ContainsFunc(s.Intents, func(it orchestrator.Intent) bool { return it.Outcome == "" })
}

// finish turns the daemons by turns until the landing is settled.
func (w *landWorld) finish(ds ...*landDaemon) {
	for range 12 {
		w.passes()
		if w.settled() {
			break
		}
		for _, d := range ds {
			d.cycle()
		}
	}
	// What was asked is closed by the next one.
	for _, d := range ds {
		d.cycle()
	}
}

// landedOnce holds the world to one merge and everything written down. again is
// how many more may be asked for: a rival's may cross the first on its way.
func (w *landWorld) landedOnce(when string, again int) bool {
	w.t.Helper()
	s := w.state()
	item, _ := s.Item("wi-1")
	asked := map[string]bool{}
	for _, d := range s.Decisions {
		asked[d.ID] = true
	}
	for _, n := range w.sink.got {
		if n.Kind == orchestrator.NotifyDecisionNeeded {
			asked[n.Subject] = true
		}
	}
	reviews, filed := 0, 0
	if w.review {
		reviews = 1
	}
	if len(w.landHarness.tick.Nodes) > 0 {
		filed = len(shardState(w.t, w.landHarness.tick.Nodes[0].(*orchestrator.Node)).WorkItems) - 2
	}
	if w.merged != 1 || w.again > again || item.Phase != orchestrator.PhaseDone || item.Landing != nil || !w.settled() ||
		len(asked) > 1 || len(w.questions()) != 0 || len(w.reviewRuns()) != reviews || filed != 0 {
		w.t.Errorf("%s: %d merges, %d more asked for, %s at %+v, settled %v, asked %v (%d open), %d reviews, %d follow-ups too many", when,
			w.merged, w.again, item.Phase, item.Landing, w.settled(), asked, len(w.questions()), len(w.reviewRuns()), filed)
		return false
	}
	return true
}

func eachLanding(t *testing.T, test func(t *testing.T, kind, where string)) {
	for _, kind := range landKinds {
		for _, where := range landHosts {
			t.Run(kind+" on "+where, func(t *testing.T) { t.Parallel(); test(t, kind, where) })
		}
	}
}

func TestRestartDuringLanding(t *testing.T) {
	stops := map[string]func(p *landCalls, do func() error) error{
		"died before":  func(p *landCalls, _ func() error) error { p.dead = true; return errLandCall },
		"died after":   func(p *landCalls, do func() error) error { _ = do(); p.dead = true; return errLandCall },
		"no answer to": func(_ *landCalls, do func() error) error { _ = do(); return errLandCall },
		"failed at":    func(*landCalls, func() error) error { return errLandCall },
	}
	eachLanding(t, func(t *testing.T, kind, where string) {
		world := landWorlds(t, kind, where)
		w := world()
		whole := w.daemon()
		whole.cycle()
		w.finish(whole)
		if !w.landedOnce("with no stop", 0) {
			return
		}
		for k := range whole.names {
			for how, stop := range stops {
				w := world()
				d := w.daemon()
				d.at = func(n int, do func() error) error {
					if n == k+1 {
						return stop(d.landCalls, do)
					}
					return do()
				}
				for range 12 {
					if d.cycle(); len(d.names) > k {
						break
					}
					w.passes()
				}
				if len(d.names) <= k {
					t.Fatalf("the daemon made %d calls, want %d", len(d.names), k+1)
				}
				if d.dead {
					d = w.daemon()
				}
				w.finish(d)
				if !w.landedOnce(fmt.Sprintf("%s call %d, %s", how, k+1, whole.names[k]), 0) {
					return
				}
			}
		}
	})
}

// A step of the landing no scenario here reaches is a step nothing restarts at.
func TestRestartDuringLandingReachesEveryHostCall(t *testing.T) {
	var names []string
	for _, kind := range landKinds {
		w := newLandWorld(t, kind, "github")
		d := w.daemon()
		d.cycle()
		w.finish(d)
		names = append(names, d.names...)
	}
	host := reflect.TypeFor[orchestrator.LandHost]()
	for i := range host.NumMethod() {
		if name := host.Method(i).Name; !slices.Contains(names, name) {
			t.Errorf("no landing here calls %s: add one that does", name)
		}
	}
}

// shared reports whether the order of two daemons' calls can matter. A read is
// as good as made with the call before it, and nothing that lands reads the audit
// log or the health node.
func shared(name string) bool {
	return !strings.HasPrefix(name, "GET ") && !strings.Contains(name, "/health") && !strings.Contains(name, "PATCH ")
}

// landTurns runs one daemon's cycle call by call.
type landTurns struct {
	*landDaemon
	ask, run, over chan struct{}
	ended          bool
}

func (d *landDaemon) turns() *landTurns {
	s := &landTurns{d, make(chan struct{}), make(chan struct{}), make(chan struct{}), false}
	d.at = func(n int, do func() error) error {
		if !shared(d.names[n-1]) {
			return do()
		}
		s.ask <- struct{}{}
		if <-s.run; d.dead {
			return errLandCall
		}
		return do()
	}
	go func() { defer close(s.over); d.cycle() }()
	s.wait()
	return s
}

// wait returns once the cycle is about to make a call, or is over.
func (s *landTurns) wait() {
	select {
	case <-s.ask:
	case <-s.over:
		s.ended, s.at = true, nil
	}
}

// step makes up to n calls that matter.
func (s *landTurns) step(n int) {
	for ; n > 0 && !s.ended; n-- {
		s.run <- struct{}{}
		s.wait()
	}
}

const toTheEnd = 1 << 20

// Two daemons in one cycle each: the first is stopped after every number of its
// calls, the second after every number of its own, and then each goes on or the
// first one dies there.
func TestTwoOrchestratorsOneLanding(t *testing.T) {
	eachLanding(t, func(t *testing.T, kind, where string) {
		world := landWorlds(t, kind, where)
		alone := world().daemon()
		alone.cycle()
		calls := len(slices.DeleteFunc(alone.names, func(name string) bool { return !shared(name) }))
		for i := range calls + 1 {
			for j, over := 0, false; !over; j++ {
				for _, dies := range []bool{false, true} {
					w := world()
					first, second := w.daemon(), w.daemon()
					a, b := first.turns(), second.turns()
					a.step(i)
					b.step(j)
					over = b.ended
					a.dead = dies
					a.step(toTheEnd)
					b.step(toTheEnd)
					if dies {
						w.finish(second)
					} else {
						w.finish(first, second)
					}
					if !w.landedOnce(fmt.Sprintf("the first stopped after %d calls (died: %v), the second after %d", i, dies, j), 1) {
						return
					}
				}
			}
		}
	})
}

// The policy goes back to manual between two calls of the first daemon, and the
// second calls the landing off. Nobody may be left with a pull request that reads
// ready and was not asked about, but for the one case state-v10.md names: the
// first died right after it marked the draft ready, and the second ended the
// landing while it read a draft.
func TestTwoOrchestratorsOneLandingCalledOff(t *testing.T) {
	t.Parallel()
	world := landWorlds(t, "judged draft", "github")
	alone := world().daemon()
	alone.cycle()
	calls := len(slices.DeleteFunc(alone.names, func(name string) bool { return !shared(name) }))
	named := 0
	for i := range calls + 1 {
		for j, over := 0, false; !over; j++ {
			for _, dies := range []bool{false, true} {
				w := world()
				first := w.daemon()
				a := first.turns()
				a.step(i)
				w.host.policy = projectpolicy.LandingManual
				second := w.daemon()
				b := second.turns()
				b.step(j)
				over = b.ended
				// The call the first was about to make still goes out.
				a.step(1)
				made := slices.DeleteFunc(slices.Clone(first.names), func(name string) bool { return !shared(name) })
				last := made[min(i, len(made)-1)]
				a.dead = dies
				b.step(toTheEnd)
				a.step(toTheEnd)
				ds := []*landDaemon{second}
				if !dies {
					first.tick.Land.Policy = projectpolicy.LandingManual
					ds = append(ds, first)
				}
				w.finish(ds...)
				if w.merged == 1 {
					// Under manual the merge read is what finds it.
					w.reader.reports = []orchestrator.RunReport{mergeReport(landRunA, 7)}
					second.tick.Merge = orchestrator.MergeWaitSeams{Log: &mergeLines{}, Reader: &mergeReader{
						open: map[string]map[int]bool{mergeRepo: {}}, states: map[string]orchestrator.MergeState{mergeKey(mergeRepo, 7): orchestrator.MergeMerged}}}
					second.cycle()
				}
				when := fmt.Sprintf("the first stopped after %d calls (died: %v), the second after %d", i, dies, j)
				item, _ := w.state().Item("wi-1")
				open := slices.ContainsFunc(w.landings(), func(it orchestrator.Intent) bool { return it.Outcome == "" })
				if w.merged > 1 || w.again > 1 || open || (item.Phase == orchestrator.PhaseDone) != (w.merged == 1) {
					t.Fatalf("%s: %d merges, %d more asked for, %s, a landing open: %v", when, w.merged, w.again, item.Phase, open)
				}
				if w.merged == 1 || w.host.facts[landRunA].Read.PR.Draft || len(w.sink.got) > 0 {
					continue
				}
				if !dies || !strings.HasPrefix(last, "SetDraft") {
					t.Errorf("%s: it is left ready in silence after %s", when, last)
				}
				named++
			}
		}
	}
	if named == 0 {
		t.Error("the case state-v10.md names no longer happens: take it out there and here")
	}
}
