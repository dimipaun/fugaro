package credsvc

// B2's tests: the service frees an ended run's lease when a refusal is only
// about leases, and says whose lease holds the credential. A live run's lease
// is never touched, and a failed outcome read keeps it (fail closed).

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// outcomeDB is the fixture's database as a Getter: the patcher the service
// writes through, and the outcomes the fixture's own run database holds. fail
// is a path fragment whose read errors, which is how a test makes one
// holder's outcome unreadable without breaking the caller's own verification.
type outcomeDB struct {
	*fakePatcher
	get  *fakeDB
	fail string
}

func (o *outcomeDB) Get(ctx context.Context, path string, out any) (bool, error) {
	if o.fail != "" && strings.Contains(path, o.fail) {
		return false, errors.New("the outcome could not be read")
	}
	return o.get.Get(ctx, path, out)
}

// ReleaseLease is the installation store's release capability, as the real
// store has it.
func (s *fakeStore) ReleaseLease(_ context.Context, run creds.Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.leases, runKey(run))
	return nil
}

func (s *fakeStore) leaseCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.leases)
}

func (s *fakeStore) hasLease(run creds.Run) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.leases[runKey(run)]
	return ok
}

// leaseFixture is the pause fixture with an outcome-readable database.
type leaseFixture struct {
	*pauses
	odb *outcomeDB
}

func newLeaseFixture(t *testing.T) *leaseFixture {
	t.Helper()
	var odb *outcomeDB
	p := newPauses(t, func(s *svc, cfg *Config) {
		odb = &outcomeDB{fakePatcher: s.nodes, get: s.db}
		cfg.DB = odb
	})
	p.withPause("1s", "1m", "24h")
	return &leaseFixture{pauses: p, odb: odb}
}

// holderRun is the id of another run of the fixture's repository.
func (f *leaseFixture) holderRun(suffix string) creds.Run {
	return creds.Run{Slug: f.slug, ID: f.now.Format("20060102-150405") + "-" + suffix}
}

// hold writes another run's lease on a credential, lapsing in d.
func (f *leaseFixture) hold(t *testing.T, r creds.Run, credential string, d time.Duration) {
	t.Helper()
	if err := f.state.SetPlacement(context.Background(), r, credential,
		creds.Lease{Credential: credential, Until: f.now.Add(d)}); err != nil {
		t.Fatalf("writing a lease: %v", err)
	}
}

// holdAll leases the credential the call would go out on, one run per suffix,
// and puts the other candidate under a long usage limit: the earliest wait is
// then only about leases, and one release is all the call needs.
func (f *leaseFixture) holdAll(t *testing.T, d time.Duration, suffixes ...string) []creds.Run {
	t.Helper()
	if _, err := f.state.UpdateMark(context.Background(), config.DefaultClaudeAccount, func(creds.Mark, bool) (creds.Mark, error) {
		return creds.Mark{State: creds.StateExhausted, Until: f.now.Add(2 * time.Hour)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var runs []creds.Run
	for _, sfx := range suffixes {
		r := f.holderRun(sfx)
		f.hold(t, r, testAccount, d)
		runs = append(runs, r)
	}
	return runs
}

func (f *leaseFixture) end(r creds.Run) {
	f.svc.db.set(budget.PathOutcome(budget.Day(f.now), r.Slug, r.ID))
}

func (f *leaseFixture) staged(t *testing.T, sl aSlip, stage string) (*http.Response, []byte) {
	t.Helper()
	return f.slipCall(t, sl, "held", func(r *http.Request) { r.Header.Set(HeaderStage, stage) })
}

func readExhausted(t *testing.T, resp *http.Response, body []byte) ExhaustedUntil {
	t.Helper()
	if resp.StatusCode != StatusExhaustedUntil {
		t.Fatalf("the answer is %d, want the typed wait: %s", resp.StatusCode, body)
	}
	eu, ok, err := ReadExhaustedUntil(resp.StatusCode, body)
	if err != nil || !ok {
		t.Fatalf("the answer is not a typed wait (ok %v): %v %s", ok, err, body)
	}
	return eu
}

func TestLeaseOfAFinishedRunDoesNotBlockTheNext(t *testing.T) {
	f := newLeaseFixture(t)
	f.serveCalls(1)
	sl := f.claimedSlip(t, 3600, testAccount)
	holders := f.holdAll(t, 5*time.Minute, "ef56", "ab98")
	for _, h := range holders {
		f.end(h)
	}
	resp, body := f.staged(t, sl, "implement")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is answered %d, want 200: run B was refused on a finished run's lease: %s", resp.StatusCode, body)
	}
	for _, h := range holders {
		if f.state.hasLease(h) {
			t.Errorf("the lease of the finished run %s is still held", h.ID)
		}
	}
}

func TestLeaseOfALiveRunIsKept(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	holders := f.holdAll(t, 5*time.Minute, "ef56", "ab98")
	f.end(holders[0]) // one ended, one live: only the ended one may go
	resp, body := f.staged(t, sl, "implement")
	readExhausted(t, resp, body)
	if f.state.hasLease(holders[0]) {
		t.Error("the lease of the ended run was kept")
	}
	if !f.state.hasLease(holders[1]) {
		t.Fatal("the lease of a live run was dropped")
	}
}

func TestLeaseKeptWhenOutcomeUnreadable(t *testing.T) {
	t.Run("a read error", func(t *testing.T) {
		f := newLeaseFixture(t)
		sl := f.claimedSlip(t, 3600, testAccount)
		holders := f.holdAll(t, 5*time.Minute, "ef56", "ab98")
		for _, h := range holders {
			f.end(h)
		}
		f.odb.fail = "-ef56"
		waited(t, f, sl, "implement")
		if !f.state.hasLease(holders[0]) {
			t.Error("the lease was dropped although its run's outcome could not be read")
		}
		if f.state.hasLease(holders[1]) {
			t.Error("the readable ended run's lease was kept: the control that the release works at all")
		}
	})
	t.Run("a bad run id", func(t *testing.T) {
		f := newLeaseFixture(t)
		sl := f.claimedSlip(t, 3600, testAccount)
		f.holdAll(t, 5*time.Minute)
		bad := creds.Run{Slug: f.slug, ID: "not-a-run-id"}
		f.hold(t, bad, testAccount, 5*time.Minute)
		waited(t, f, sl, "implement")
		if !f.state.hasLease(bad) {
			t.Error("the lease of a run id that names no launch was dropped")
		}
	})
}

func TestPauseRouteDropsTheRunsLease(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	if err := f.state.SetPlacement(context.Background(), f.credsRun(), testAccount,
		creds.Lease{Credential: testAccount, Until: f.now.Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	f.pauseOK(t, sl)
	if f.state.hasLease(f.credsRun()) {
		t.Fatal("a run that paused still holds its lease")
	}
}

var heldCauseRE = regexp.MustCompile(`^[a-z0-9-]+: held by run [a-z0-9]{4} until \d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`)

func TestHeldCauseNamesTheHolder(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.holdAll(t, 5*time.Minute, "ef56")
	eu := waited(t, f, sl, "implement")
	if !strings.Contains(eu.Why, ": held by run ef56 until "+f.now.Add(5*time.Minute).UTC().Format(time.RFC3339)) {
		t.Fatalf("the cause is %q, want it to name the credential, the holder and the time", eu.Why)
	}
}

func waited(t *testing.T, f *leaseFixture, sl aSlip, stage string) ExhaustedUntil {
	t.Helper()
	resp, body := f.staged(t, sl, stage)
	return readExhausted(t, resp, body)
}

func TestHeldCauseNamesNoValue(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.holdAll(t, 5*time.Minute, "ef56")
	eu := waited(t, f, sl, "implement")
	if !heldCauseRE.MatchString(eu.Why) {
		t.Fatalf("the cause %q is more than a credential name, a short run id and a time", eu.Why)
	}
	for _, l := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(l, "held by run") && strings.Contains(strings.ToLower(l), "fake-") {
			t.Errorf("a log line carries a credential-shaped value: %s", l)
		}
	}
}

func TestLeaseHoldNotInConsidered(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.holdAll(t, 5*time.Minute, "ef56")
	eu := waited(t, f, sl, "implement")
	for _, tr := range eu.Tried {
		t.Errorf("the wire's tried list names %q: a lease hold is no new reason", tr.Name)
	}
	if strings.Contains(eu.Why, "tried:") {
		t.Errorf("the cause %q has a tried tail for a lease hold", eu.Why)
	}
	for _, l := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(l, "action=") && strings.Contains(l, testAccount+" (") {
			t.Errorf("the decision line's tried list names the lease-held credential: %s", l)
		}
	}
}

func TestLeaseWaitOncePerStage(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.holdAll(t, 5*time.Minute, "ef56")
	if a := waited(t, f, sl, "implement").Action; a != runstore.ActionWait {
		t.Fatalf("the first lease-only wait of the stage decides %q, want wait", a)
	}
	if a := waited(t, f, sl, "implement").Action; a != runstore.ActionPause {
		t.Fatalf("the second lease-only wait of the stage decides %q, want the old decision (pause)", a)
	}
	if a := waited(t, f, sl, "review").Action; a != runstore.ActionWait {
		t.Fatalf("the first lease-only wait of another stage decides %q, want wait", a)
	}
}

func TestLeaseWaitWithARenewingHolder(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	for i, want := range []runstore.PauseAction{runstore.ActionWait, runstore.ActionPause, runstore.ActionPause} {
		f.holdAll(t, 5*time.Minute, "ef56") // the holder renews its lease
		if a := waited(t, f, sl, "implement").Action; a != want {
			t.Fatalf("wait %d decides %q, want %q: a renewing holder must not hold the run in the job for ever", i+1, a, want)
		}
	}
}

func TestLeaseOnlyWaitUnderTheTTLWaitsInJob(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.holdAll(t, creds.DefaultLeaseTTL, "ef56")
	if a := waited(t, f, sl, "implement").Action; a != runstore.ActionWait {
		t.Fatalf("a lease-only wait of the TTL decides %q with wait_in_job at 1s, want wait", a)
	}
}

func TestLeaseOnlyWaitOverTheTTLPauses(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.holdAll(t, creds.DefaultLeaseTTL+time.Minute, "ef56") // hand-built: a real lease is at most the TTL away
	if a := waited(t, f, sl, "implement").Action; a != runstore.ActionPause {
		t.Fatalf("a lease-only wait over the TTL decides %q, want pause", a)
	}
}

func TestUsageLimitWaitStillPauses(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	for _, c := range []string{testAccount, config.DefaultClaudeAccount} {
		if _, err := f.state.UpdateMark(context.Background(), c, func(creds.Mark, bool) (creds.Mark, error) {
			return creds.Mark{State: creds.StateExhausted, Until: f.now.Add(5 * time.Minute)}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if a := waited(t, f, sl, "implement").Action; a != runstore.ActionPause {
		t.Fatalf("a usage-limit wait decides %q, want pause as before", a)
	}
}

// TestChainWaitFreesAnEndedHoldersLease: a routing-chain call's answer carries
// the lease fields, so its release fires too (the pool rule's answer included).
func TestChainWaitFreesAnEndedHoldersLease(t *testing.T) {
	ctx := context.Background()
	chain := []routing.Source{{Kind: routing.KindPool, Pool: slipTestPoolName}}
	pools := []config.Pool{{Name: slipTestPoolName, Owner: testLauncherAccount, Members: []string{testPoolCredential}}}
	var odb *outcomeDB
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		odb = &outcomeDB{fakePatcher: s.nodes, get: s.db}
		cfg.DB = odb
	})
	installTable(t, routing.Table{{Match: testModel, Chain: chain}})
	s.src.docs = [][]byte{chainBundleDoc(t)}
	s.policy.shared = decodeTestPolicy(t, chainPolicyDoc(t, pools...))
	chainAdmits(t, s)
	slip := chainBinding(coverage(chain...), "")

	holder := creds.Run{Slug: s.slug, ID: s.now.Format("20060102-150405") + "-ef56"}
	if err := s.state.SetPlacement(ctx, holder, testPoolCredential,
		creds.Lease{Credential: testPoolCredential, Until: s.now.Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.walk(t, callBody("held"), slip).next(ctx, map[string]bool{})
	var until *creds.ExhaustedUntil
	if !errors.As(err, &until) || !until.LeaseOnly || len(until.Holders) != 1 || until.Holders[0].Run != holder.ID {
		t.Fatalf("the chain answered %v, want a lease-only wait naming the holder", err)
	}
	if s.server.freeEndedLeases(ctx, err) || !s.state.hasLease(holder) {
		t.Fatal("a live holder's lease was dropped")
	}
	s.db.set(budget.PathOutcome(budget.Day(s.now), holder.Slug, holder.ID))
	if !s.server.freeEndedLeases(ctx, err) || s.state.hasLease(holder) {
		t.Fatal("an ended holder's lease was not dropped from the chain's answer")
	}
	if c, _, err := s.walk(t, callBody("held"), slip).next(ctx, map[string]bool{}); err != nil || c.Name != testPoolCredential {
		t.Fatalf("after the release the chain answered %q / %v, want the member", c.Name, err)
	}
}

// TestWorkspaceScopeFreesNoLease: the release is the installation scope's only.
func TestWorkspaceScopeFreesNoLease(t *testing.T) {
	if _, ok := Scope(workspaceScope{}).(leaseReleaser); ok {
		t.Fatal("a workspace scope can release a lease")
	}
	if _, ok := Scope(installationScope{}).(leaseReleaser); !ok {
		t.Fatal("the installation scope cannot release a lease")
	}
}

// leaseOnlyAnswer is the answer a selection gives when the holders' leases alone
// hold the credential.
func leaseOnlyAnswer(holders ...creds.Run) error {
	var hs []creds.Lease
	for _, h := range holders {
		hs = append(hs, creds.Lease{Slug: h.Slug, Run: h.ID})
	}
	return &creds.ExhaustedUntil{Earliest: testAccount, LeaseOnly: true, Holders: hs}
}

func TestWorkspaceScopedCallFreesNoLease(t *testing.T) {
	f := newLeaseFixture(t)
	hs := f.holdAll(t, 5*time.Minute, "ef56")
	f.end(hs[0])
	ctx := withScope(context.Background(), workspaceScope{})
	if f.svc.server.freeEndedLeases(ctx, leaseOnlyAnswer(hs...)) || !f.state.hasLease(hs[0]) {
		t.Fatal("a workspace-scoped call dropped a lease")
	}
	if !f.svc.server.freeEndedLeases(context.Background(), leaseOnlyAnswer(hs...)) || f.state.hasLease(hs[0]) {
		t.Fatal("the control, an installation call, did not drop the ended run's lease")
	}
}

func TestFreeingALeaseClearsItsStageWaits(t *testing.T) {
	f := newLeaseFixture(t)
	hs := f.holdAll(t, 5*time.Minute, "ef56")
	f.end(hs[0])
	srv := f.svc.server
	srv.leaseWaits.first(hs[0].Slug, hs[0].ID, "implement")
	srv.freeEndedLeases(context.Background(), leaseOnlyAnswer(hs...))
	if !srv.leaseWaits.first(hs[0].Slug, hs[0].ID, "implement") {
		t.Fatal("the freed run's once-per-stage record was kept")
	}
}

func TestDroppedLeaseLineNamesTheShortIdOnly(t *testing.T) {
	f := newLeaseFixture(t)
	hs := f.holdAll(t, 5*time.Minute, "ef56")
	f.end(hs[0])
	f.svc.server.freeEndedLeases(context.Background(), leaseOnlyAnswer(hs...))
	var line string
	for _, l := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(l, "dropped the lease of a finished run") {
			line = l
		}
	}
	if !strings.Contains(line, "held_by=ef56") || strings.Contains(line, hs[0].ID) || strings.Contains(strings.ToLower(line), "fake-") {
		t.Fatalf("the line is %q, want the short id alone and no credential data", line)
	}
}

// TestReadyRouteAnswersWhenTheHolderEnds is #7557: a run waiting for another
// run's lease asks whether a call would be served, and the yes takes the slot
// and sends nothing upstream.
func TestReadyRouteAnswersWhenTheHolderEnds(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	holders := f.holdAll(t, 5*time.Minute, "ef56")
	eu := waited(t, f, sl, "implement")
	if got := LeaseHolder(eu.Why); got != "ef56" {
		t.Fatalf("LeaseHolder(%q) = %q, want ef56", eu.Why, got)
	}
	ask := func() (*http.Response, []byte) {
		return f.slipPost(t, CredentialReadyPath, `{"model":"`+testModel+`"}`, f.jobIdentities(), withSlip(sl.id, sl.secret))
	}
	resp, body := ask()
	if held := readExhausted(t, resp, body); held.Action != "" {
		t.Fatalf("an ask decided the action %q: only a stage's call may", held.Action)
	}
	sent := f.up.Count()
	f.end(holders[0])
	if resp, body = ask(); resp.StatusCode != http.StatusOK {
		t.Fatalf("the holder ended and the ask is answered %d: %s", resp.StatusCode, body)
	}
	if f.state.hasLease(holders[0]) || !f.state.hasLease(f.credsRun()) {
		t.Fatal("the slot did not move from the ended run to the asking one")
	}
	if n := f.up.Count(); n != sent {
		t.Fatalf("an ask sent %d calls upstream", n-sent)
	}
}

// A call that itself exhausts one account and then meets another run's lease
// waits for the lease: the cause names its holder, so the run wakes early.
func TestMixedRefusalNamesTheLeaseHolder(t *testing.T) {
	f := newLeaseFixture(t)
	sl := f.claimedSlip(t, 3600, testAccount)
	f.hold(t, f.holderRun("ef56"), testAccount, 5*time.Minute)
	f.up.Script = []anthropicfake.Reply{{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"7200"}},
		Body: `{"type":"error","error":{"type":"` + rateLimitEventType + `","message":"usage limit reached"}}`}}
	eu := waited(t, f, sl, "implement")
	if f.up.Count() != 1 || len(eu.Tried) != 1 || eu.Tried[0].Reason != ReasonExhausted {
		t.Fatalf("%d calls went out and %v was tried, want one account exhausted by this call", f.up.Count(), eu.Tried)
	}
	if got := LeaseHolder(eu.Why); got != "ef56" || eu.Action != runstore.ActionWait {
		t.Fatalf("LeaseHolder(%q) = %q with action %q, want ef56 and a wait", eu.Why, got, eu.Action)
	}
	if !eu.ResetAt.Equal(f.now.Add(5 * time.Minute).UTC().Truncate(time.Millisecond)) {
		t.Fatalf("the wait ends at %s, want the lease's own end", eu.ResetAt)
	}
}

func TestLeaseHolderReadsOnlyALeaseCause(t *testing.T) {
	for _, why := range []string{"", "no credential usable until 2026-12-30T20:58:09Z", "main: 429 rate_limit_error"} {
		if got := LeaseHolder(why); got != "" {
			t.Errorf("LeaseHolder(%q) = %q, want none", why, got)
		}
	}
}
