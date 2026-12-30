package credsvc

// LM1's tests: the ticket route (identity_ticket.go) and the checks of R4 it
// makes before it writes anything.
//
// What each test is for, in one line: a verified caller gets its run's ticket
// and the record says so; another caller's ask for the same run is refused
// (R5); the same caller's re-ask before a claim replaces the ticket (R6); a
// claimed record and a run that has ended are refused; a repository this
// installation does not serve and an account that is not its job's are
// refused; the expiry is bounded by the installation's own maximum and refused
// and not clamped; and every refusal of a VERIFIED caller writes exactly one
// audit line — no more, no fewer.
//
// The handler is called the way the mount calls it, with the caller the mount
// has already verified: verifying a Google ID token is LM3's act and
// its own test, and what is under test here is everything that happens after
// it. The route's own body is read by the handler (readCall), so the calls
// below carry a body and no bearer, exactly as the mount's will.
//
// Everything is hermetic (Convention 9): the record goes to internal/gcpfake's
// Realtime Database through the real store, and the run's outcome is read from
// the same fake. Every value that stands for a secret is drawn at run time
// (Convention 2) — the ticket under test is one this service drew, read out of
// the answer it made.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	// testIssuer is the account an installation's identities are signed as
	// (IdentityConfig.Signer). It is a name and not a key: the issuer's own
	// credentials are LM2's and the deployment's.
	testIssuer = "fugaro-issuer@aurora-dev.iam.gserviceaccount.com"
	// testOtherLauncher is a SECOND address on the fixture's launcher roster,
	// which is what makes TestTicketRefusedForAnotherCallersRun a test of the
	// record's caller rather than of the roster: both addresses may ask, and
	// only one of them owns the run.
	testOtherLauncher = "launcher-2@example.invalid"
	// The installation's other job accounts are the package's own fixtures and
	// not respelled here: testSharedSA with testSharedProfile and testSharedRepo
	// is a shared project job's (auth_test.go), testReviewSA is the profile job's
	// (review_test.go), and testOrchestratorSA is the resident orchestrator's
	// (mergemint_test.go).
	// testAskRuntime is the runtime the asks in this file name, and testMaxRuntime
	// the maximum the fixture's installation issues (IdentityConfig.MaxRuntime).
	// One is inside the other with room to state both ends.
	testAskRuntime = time.Hour
	testMaxRuntime = 24 * time.Hour
)

// tickets is the fixture: the service with its identity half wired the way a
// deployment wires it (I1), over a fake database the records are written to and
// the run's outcome is read from.
type tickets struct {
	*svc
	// db is the raw tree, which is where a test reads what a call left: the
	// store's own readers would hide a record written under a node nothing
	// serves.
	db    *gcpfake.RTDB
	store IssuanceStore
	scope *fakeTicketScope
}

// newTickets is the fixture. The configuration it sets is the deployment's
// three parts and nothing else: the database client (the same *rtdb.Client the
// records are written with, which is what makes installationScope.Outcomes
// answer at all — it asks the configuration for a Getter and answers nil for
// anything else), the issuer, and the store and scope check.
func newTickets(t *testing.T, mutate ...func(*svc, *Config)) *tickets {
	t.Helper()
	client, db, store := ticketStore(t)
	scope := &fakeTicketScope{}
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		cfg.DB = client
		// The sibling account is bound to the fixture's own repository and runs
		// as a job of its own, so an ask that names it is refused by the
		// ACCOUNT check — which is what
		// TestTicketRefusesAForeignAccount turns on.
		cfg.Identity = IdentityConfig{
			Signer:     testIssuer,
			MaxRuntime: testMaxRuntime,
			Store:      store,
			Scope:      scope,
			// The installation this fixture is: one that has opted in to Batch,
			// which is what makes its ticket route issue a ticket for an ask
			// that names a job (R17). BR22's tests are the ones that turn the
			// input off, and they turn it off where it stands here.
			BatchEnabled: true,
		}
		for _, m := range mutate {
			m(s, cfg)
		}
	})
	return &tickets{svc: s, db: db, store: store, scope: scope}
}

// fakeTicketScope is the launch-scope check as a test drives it: it admits
// every ask (the real one is LM23's and LM24's), and a test either refuses with
// an error of its own or faults. Both lists are kept so a test can state that
// the check was asked ONCE, with the caller and the whole ask.
type fakeTicketScope struct {
	refuse error
	fault  error
	asks   []identitywire.TicketRequest
	seen   []IdentityCaller
}

func (f *fakeTicketScope) Check(_ context.Context, caller IdentityCaller, ask identitywire.TicketRequest) error {
	f.asks = append(f.asks, ask)
	f.seen = append(f.seen, caller)
	if f.fault != nil {
		return f.fault
	}
	return f.refuse
}

// person is a caller the mount verified as a roster person, and jobAccount one
// verified as a run's job (which the ticket route does not admit).
func (f *tickets) person(addr string) IdentityCaller {
	return IdentityCaller{Address: addr, Class: identitywire.ClassPerson}
}

// goodAsk is the ask a launcher of this installation makes: the fixture's own
// repository and run, its job's account, the launcher's own name, a branch, and
// a runtime inside the installation's maximum. The ask NAMES its repository
// (R2, T8): the installation resolves none from the slug, so an ask that named
// none would be refused before any of this is judged. Its job is the first
// profile job the fixture's policy maps the repository to (RS1).
func (f *tickets) goodAsk() identitywire.TicketRequest {
	return identitywire.TicketRequest{
		Slug:              f.slug,
		Repo:              testRepo,
		Run:               f.run,
		Account:           testJobSA,
		Launcher:          testLauncherAccount,
		Branch:            "fugaro/" + f.run,
		MaxRuntimeSeconds: int(testAskRuntime / time.Second),
		ProfileJob:        firstMappedJob(f.policy.shared, testRepo),
	}
}

// firstMappedJob is the first profile job p maps repo to, or "" where it maps
// none.
func firstMappedJob(p *projectpolicy.Policy, repo string) string {
	if jobs := profileJobsFor(p, repo); len(jobs) > 0 {
		return gcp.ProfileJobName(jobs[0].Profile, jobs[0].Entry)
	}
	return ""
}

// ask calls the handler with one ask, and raw with a body the test wrote itself
// (a body that is not this contract, which is the only way to send one).
func (f *tickets) ask(t *testing.T, caller IdentityCaller, ask identitywire.TicketRequest) (*httptest.ResponseRecorder, []byte) {
	t.Helper()
	body, err := json.Marshal(ask)
	if err != nil {
		t.Fatalf("building the ask: %v", err)
	}
	return f.raw(t, caller, string(body))
}

func (f *tickets) raw(t *testing.T, caller IdentityCaller, body string) (*httptest.ResponseRecorder, []byte) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, identitywire.TicketPath, strings.NewReader(body))
	rec := httptest.NewRecorder()
	f.server.identityTicket(context.Background(), rec, caller, r)
	return rec, rec.Body.Bytes()
}

// issued reads one answer as the ticket it is, checking the shape a credential
// has to have before the tests below build on it.
func (f *tickets) issued(t *testing.T, rec *httptest.ResponseRecorder, body []byte) identitywire.TicketResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("the ask is answered %d, want 200: %s", rec.Code, body)
	}
	var ans identitywire.TicketResponse
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("the answer is not one this contract can read: %v (%s)", err, body)
	}
	// The ticket is the record's own two names and the secret, in the one
	// spelling the mint and the claim share (joinIdentityTicket and its inverse,
	// identity_claim.go): the claim's caller holds no run identity, so the ticket
	// is the only thing that tells it which record to read, and a mint that
	// spelled it another way would be a ticket no run could claim. That the two
	// names are the ask's own is what the claim's tests state, by claiming a
	// ticket this route minted (identity_claim_test.go).
	parts := strings.Split(ans.Ticket, identityTicketSeparator)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		t.Fatalf("the ticket is %q, want the record's slug and run and a secret", ans.Ticket)
	}
	if len(parts[2]) != ticketBytes*2 {
		t.Fatalf("the ticket's secret is %d characters, want %d", len(parts[2]), ticketBytes*2)
	}
	if _, err := hex.DecodeString(parts[2]); err != nil {
		t.Fatalf("the ticket's secret is not hex: %v", err)
	}
	if !ans.ExpiresAt.Equal(f.now.Add(ticketLifetime)) {
		t.Errorf("the ticket expires at %s, want the lifetime every ticket of this release has (%s)", ans.ExpiresAt, f.now.Add(ticketLifetime))
	}
	return ans
}

// refused checks one refusal whole: the status, the contract's code, the audit
// status it was recorded under, the caller on the line, and that there is
// exactly one line.
func (f *tickets) refused(t *testing.T, rec *httptest.ResponseRecorder, body []byte, caller string, wantStatus int, wantCode, wantAudit string) WireError {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("the ask is answered %d, want %d: %s", rec.Code, wantStatus, body)
	}
	e := refusal(t, rec.Code, body)
	if e.Error != wantCode {
		t.Errorf("the refusal is %q, want the contract's %q: %s", e.Error, wantCode, e.Message)
	}
	if got := e.Message; !strings.HasPrefix(got, requestRefused) && wantStatus == StatusRequestRefused {
		t.Errorf("the refusal reads %q, want the service's own prefix %q first", got, requestRefused)
	}
	line := f.oneLine(t, caller)
	if got := line["status"]; got != wantAudit {
		t.Errorf("the refusal is recorded as %v, want %q", got, wantAudit)
	}
	if got := line["purpose"]; got != PurposeSlipGrant {
		t.Errorf("the line carries purpose %v, want %q: the act is the launcher's ask for a run it has not started", got, PurposeSlipGrant)
	}
	return e
}

// oneLine reads the ONE audit line a refusal owes, with the caller on it.
func (f *tickets) oneLine(t *testing.T, caller string) map[string]any {
	t.Helper()
	lines := auditLines(t, f.audit)
	if len(lines) != 1 {
		t.Fatalf("the call wrote %d audit lines, want exactly 1: %v", len(lines), lines)
	}
	checkAuditShape(t, lines[0])
	if got := lines[0]["caller"]; got != caller {
		t.Errorf("the line names caller %v, want the verified caller %q: it is the one fact this line carries", got, caller)
	}
	for _, field := range []string{"run", "repository", "job"} {
		if got := lines[0][field]; got != "" {
			t.Errorf("the line carries %s %v, want none: the run and the repository are the ask's own bytes and not values this service verified (a grant's refusal line names no run either)", field, got)
		}
	}
	return lines[0]
}

// noLines states that a call wrote no audit line at all: an issue is not
// audited (a StatusOK line requires a credential, and this route issues none)
// and neither is a refusal made before the caller was verified.
func (f *tickets) noLines(t *testing.T) {
	t.Helper()
	if got := f.audit.String(); got != "" {
		t.Errorf("the call wrote an audit line, want none: %s", got)
	}
}

// record reads one record back through the store the service wrote it with.
func (f *tickets) record(t *testing.T, slug, run string) identitywire.Record {
	t.Helper()
	rec, found, err := f.store.Get(context.Background(), slug, run)
	if err != nil {
		t.Fatalf("reading the record back: %v", err)
	}
	if !found {
		t.Fatalf("the run %q has no issuance record", run)
	}
	return rec
}

// nothingWritten states that no record was written anywhere: a refused ask
// leaves the node exactly as it was, and a call that never reached the store
// leaves no node at all.
func (f *tickets) nothingWritten(t *testing.T) {
	t.Helper()
	if got := f.db.Value("creds/issuance"); got != nil {
		t.Errorf("the refused ask wrote a record: %v", got)
	}
}

// TestTicketRecordCarriesTheRunScopeIngredients: the three ingredients the
// run-scope contract reads off a run's identity (RS7, F26) travel from the ask
// to the record unchanged — the route judges the account and the scope, and the
// launcher's own word about the workflow, the purpose and the job is what the
// claim is signed from.
//
// The record is where they have to land: the claim route re-checks the signing
// against what the record holds (R4), so a value the record dropped is a claim
// set the run never carries and a git token chosen off a purpose nobody named.
func TestTicketRecordCarriesTheRunScopeIngredients(t *testing.T) {
	f := newTickets(t)
	ask := f.goodAsk()
	ask.Workflow = "web"
	ask.Purpose = identitywire.PurposeCode
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.issued(t, rec, body)

	claims := f.record(t, f.slug, f.run).Claims
	if claims.Workflow != "web" {
		t.Errorf("the record's claims carry workflow %q, want the ask's own: the workflow decides which declared secrets the run may fetch (F16)", claims.Workflow)
	}
	if claims.Purpose != token.PurposeCode {
		t.Errorf("the record's claims carry purpose %q, want the ask's own %q: the purpose is what the git token's permission set is chosen by (F5, F6)", claims.Purpose, token.PurposeCode)
	}
	if claims.ProfileJob == "" || claims.ProfileJob != ask.ProfileJob {
		t.Errorf("the record's claims carry profile job %q, want the ask's own: it is the launcher's word, and RS1 is what holds it to the policy's mapping", claims.ProfileJob)
	}
}

// TestTicketIssuedToRosterCaller is LM1's headline: a verified caller gets a
// ticket for the slug and run it asked for, the whole of R4's checks having
// passed, and the record is written once with what the service will sign at the
// claim.
//
// It also states the three things the answer must never be: cached, logged, and
// stored. The ticket is a credential — the run exchanges it, with its job's own
// identity token, for an identity of that run (R2) — so it appears in the
// answer and in nothing else: not on the service's own line, not on an audit
// line, and not in the database, which keeps its digest.
func TestTicketIssuedToRosterCaller(t *testing.T) {
	f := newTickets(t)
	ask := f.goodAsk()
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	ans := f.issued(t, rec, body)

	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("the answer is cacheable with %q, want no-store: its body carries the ticket", got)
	}
	got := f.record(t, f.slug, f.run)
	if got.Caller != testLauncherAccount || got.Class != identitywire.ClassPerson {
		t.Errorf("the record names caller %q class %q, want the verified caller %q as a %q", got.Caller, got.Class, testLauncherAccount, identitywire.ClassPerson)
	}
	if !got.At.Equal(f.now) {
		t.Errorf("the record is stamped %s, want this service's now (%s)", got.At, f.now)
	}
	if got.ExpectedAccount != testJobSA {
		t.Errorf("the record expects account %q, want the ask's own %q: the claim is what it fences", got.ExpectedAccount, testJobSA)
	}
	if got.TicketHash != identitywire.Digest(ans.Ticket) {
		t.Errorf("the record keeps %q, want the digest of the ticket it answered: the ticket itself is stored nowhere", got.TicketHash)
	}
	if got.Claimed.Account != "" {
		t.Errorf("the record is already claimed by %q, want an unclaimed ticket", got.Claimed.Account)
	}
	if got.Attempt != "" {
		t.Errorf("the record carries attempt %q, want none: no class but the orchestrator has one to name", got.Attempt)
	}
	claims := got.Claims
	if claims.Slug != budget.Key(ask.Slug) || claims.Run != budget.Key(ask.Run) {
		t.Errorf("the claims name %q/%q, want the ask's own slug and run", claims.Slug, claims.Run)
	}
	if claims.FP != testProject {
		t.Errorf("the claims carry project %q, want this installation's own %q: the launcher does not name it, the service derives it", claims.FP, testProject)
	}
	if claims.RB != testLauncherAccount || claims.Branch != ask.Branch {
		t.Errorf("the claims carry rb %q branch %q, want the ask's own", claims.RB, claims.Branch)
	}
	if want := token.ExpiryFX(f.now, testAskRuntime); !claims.FX.Equal(want) {
		t.Errorf("the claims expire at %s, want %s: the identity is bounded by the runtime the ask named", claims.FX, want)
	}

	// The scope check was asked once, with the verified caller and the ask it
	// was made for: the check's other side is LM23's and LM24's, and what this
	// route owes it is the whole ask.
	if len(f.scope.asks) != 1 {
		t.Fatalf("the launch scope was asked %d times, want exactly 1", len(f.scope.asks))
	}
	if len(f.scope.seen) != 1 || f.scope.seen[0].Address != testLauncherAccount {
		t.Errorf("the scope check saw %+v, want the verified caller", f.scope.seen)
	}
	if f.scope.asks[0].Run != ask.Run || f.scope.asks[0].Account != ask.Account || f.scope.asks[0].Attempt != ask.Attempt {
		t.Errorf("the scope check saw %+v, want the ask whole", f.scope.asks[0])
	}

	f.noLines(t)
	node, _ := json.Marshal(f.db.Value(identitywire.PathRecord(f.slug, f.run)))
	if strings.Contains(string(node), ans.Ticket) {
		t.Errorf("the ticket is written to the database: %s", node)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "ticket was issued") || !strings.Contains(logs, ask.Run) {
		t.Errorf("the service's own line does not name the issue: %s", logs)
	}
	if strings.Contains(logs, ans.Ticket) {
		t.Errorf("a log line carries the ticket: %s", logs)
	}
}

// TestTicketRefusedForAnotherCallersRun is the red step's subject and R5: the
// ticket of a run is re-issued to the caller on the record and to nobody else,
// whatever a second verified caller asks. The refusal tells it what to do — a
// new attempt takes a new run id — and the record is left exactly as it was, so
// the owner's ticket is still the live one.
func TestTicketRefusedForAnotherCallersRun(t *testing.T) {
	f := newTickets(t)
	firstRec, firstBody := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
	first := f.issued(t, firstRec, firstBody)

	rec, body := f.ask(t, f.person(testOtherLauncher), f.goodAsk())
	e := f.refused(t, rec, body, testOtherLauncher, StatusRequestRefused, identitywire.RefusalRecordTaken, ErrorRequestRefused)
	if !strings.Contains(e.Message, "run id") {
		t.Errorf("the refusal does not name what to do about it: %s", e.Message)
	}
	got := f.record(t, f.slug, f.run)
	if got.Caller != testLauncherAccount || got.TicketHash != identitywire.Digest(first.Ticket) {
		t.Errorf("the refused ask changed the record: caller %q ticket %q", got.Caller, got.TicketHash)
	}
}

// TestTicketReplacedBeforeClaim is R6: before the ticket is claimed, the same
// caller asking again gets a NEW ticket and the old one dies — it dies because
// the node now holds the digest of the new one and nothing else remembers a
// ticket, so there is nothing to unwind. Both asks were served, so neither
// wrote an audit line.
func TestTicketReplacedBeforeClaim(t *testing.T) {
	f := newTickets(t)
	firstRec, firstBody := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
	first := f.issued(t, firstRec, firstBody)
	rec, secondBody := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
	second := f.issued(t, rec, secondBody)

	if first.Ticket == second.Ticket {
		t.Fatalf("the re-ask answered the same ticket: R6 is a replacement, and a ticket kept alive beside the new one is a second way in")
	}
	got := f.record(t, f.slug, f.run)
	if got.TicketHash != identitywire.Digest(second.Ticket) {
		t.Errorf("the record keeps %q, want the digest of the re-issued ticket: the first ticket must be dead", got.TicketHash)
	}
	if got.TicketHash == identitywire.Digest(first.Ticket) {
		t.Errorf("the record still holds the first ticket's digest")
	}
	f.noLines(t)
}

// TestTicketRefusedAfterClaimOrOutcome is R4's last two checks on the record:
// a claimed ticket is never re-issued (the identity was signed from that
// record), and a run that has already written its outcome is over.
func TestTicketRefusedAfterClaimOrOutcome(t *testing.T) {
	t.Run("a claimed ticket", func(t *testing.T) {
		f := newTickets(t)
		firstRec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		ans := f.issued(t, firstRec, body)
		claim := identitywire.Claim{Account: testJobSA, At: f.now, NonceHash: identitywire.Digest("the-nonce-the-run-drew")}
		if _, err := f.store.Claim(context.Background(), f.slug, f.run, claim); err != nil {
			t.Fatalf("claiming the record: %v", err)
		}

		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalRecordTaken, ErrorRequestRefused)
		if !strings.Contains(e.Message, "claimed") {
			t.Errorf("the refusal does not say the ticket was claimed (nor that a new attempt takes a new run id): %s", e.Message)
		}
		got := f.record(t, f.slug, f.run)
		if got.TicketHash != identitywire.Digest(ans.Ticket) || got.Claimed.Account != testJobSA {
			t.Errorf("the refused ask changed the claimed record: %+v", got)
		}
	})

	t.Run("a run that has ended", func(t *testing.T) {
		f := newTickets(t)
		run := otherRun()
		// The outcome is written under the database's own day, which is the
		// day the scan reads (budget.Day of this service's clock here, because
		// the fake's is this fixture's).
		f.db.Set(budget.PathOutcome(budget.Day(f.now), f.slug, run), map[string]any{"status": "done"})
		ask := f.goodAsk()
		ask.Run = run

		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		if !strings.Contains(e.Message, "over") {
			t.Errorf("the refusal does not say the run is over: %s", e.Message)
		}
		if got := f.db.Value(identitywire.PathRecord(f.slug, run)); got != nil {
			t.Errorf("a ticket was written for a run that has ended: %v", got)
		}
	})
}

// TestTicketRefusesAForeignAccount is R4's fourth check: the account must be a
// job account the repository's runs go out on. Since T8 the repository is not
// looked up in an installation's table at all — it is the name the ask carries,
// judged by the project's published allow-list — so a foreign account is the
// route's own membership check.
func TestTicketRefusesAForeignAccount(t *testing.T) {
	t.Run("an account that is not this repository's job", func(t *testing.T) {
		f := newTickets(t)
		ask := f.goodAsk()
		ask.Account = testOtherSA
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		if !strings.Contains(e.Message, "account") {
			t.Errorf("the refusal does not name the account: %s", e.Message)
		}
		f.nothingWritten(t)
	})
}

// TestTicketExpiryBounded is R4's expiry check: an ask for more than the
// installation's configured maximum is REFUSED, never clamped, because a
// shorter identity than the run needs is a run that halts in the middle of its
// work — worse than a launch that fails where the person is still standing. An
// installation that configured no maximum issues nothing at all, which is the
// fail-closed reading of a value nobody set.
func TestTicketExpiryBounded(t *testing.T) {
	t.Run("over the maximum", func(t *testing.T) {
		f := newTickets(t)
		ask := f.goodAsk()
		ask.MaxRuntimeSeconds = int(testMaxRuntime/time.Second) + 1
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		if !strings.Contains(e.Message, strconv.Itoa(int(testMaxRuntime/time.Second))) {
			t.Errorf("the refusal does not name the maximum this installation issues: %s", e.Message)
		}
		f.nothingWritten(t)
	})

	t.Run("exactly the maximum", func(t *testing.T) {
		f := newTickets(t)
		ask := f.goodAsk()
		ask.MaxRuntimeSeconds = int(testMaxRuntime / time.Second)
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.issued(t, rec, body)
		got := f.record(t, f.slug, f.run)
		if want := token.ExpiryFX(f.now, testMaxRuntime); !got.Claims.FX.Equal(want) {
			t.Errorf("the claims expire at %s, want %s: the bound includes its own end", got.Claims.FX, want)
		}
	})

	t.Run("no runtime at all", func(t *testing.T) {
		f := newTickets(t)
		ask := f.goodAsk()
		ask.MaxRuntimeSeconds = 0
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		f.nothingWritten(t)
	})

	t.Run("an installation with no maximum", func(t *testing.T) {
		f := newTickets(t, func(_ *svc, cfg *Config) { cfg.Identity.MaxRuntime = 0 })
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		f.nothingWritten(t)
	})
}

// TestTicketRefusesTheClassTheShapeAndTheFields is everything the route refuses
// before it reads anything of the installation: a class the route does not
// admit, an ask that names no repository or no run, an attempt no class but the
// orchestrator may name, and — the contract's own point — a body naming a field
// this wire does not have. A uid or a claim set in an ask must be refused BY
// NAME, because a wire that took one would be a caller choosing its own
// identity (R2).
func TestTicketRefusesTheClassTheShapeAndTheFields(t *testing.T) {
	t.Run("a class the route does not admit", func(t *testing.T) {
		f := newTickets(t)
		caller := IdentityCaller{Address: testJobSA, Class: identitywire.ClassJobAccount}
		rec, body := f.ask(t, caller, f.goodAsk())
		f.refused(t, rec, body, testJobSA, StatusUnverified, identitywire.RefusalCallerNotAdmitted, ReasonNotAdmitted)
		if len(f.scope.asks) != 0 {
			t.Errorf("the launch scope was asked for a caller the route does not admit")
		}
		f.nothingWritten(t)
	})

	for _, tc := range []struct {
		name   string
		mutate func(*identitywire.TicketRequest)
		names  string
	}{
		{"a repository slug of no shape", func(a *identitywire.TicketRequest) { a.Slug = "" }, "slug"},
		{"a run id of no shape", func(a *identitywire.TicketRequest) { a.Run = "not-a-run-id" }, "run id"},
		{"an ask that names no runtime", func(a *identitywire.TicketRequest) { a.MaxRuntimeSeconds = -1 }, "runtime"},
		{"an attempt from a class that has none", func(a *identitywire.TicketRequest) { a.Attempt = "wi-1:1" }, "attempt"},
		{"an attempt no orchestrator could have written", func(a *identitywire.TicketRequest) { a.Attempt = "wi-1:0" }, "attempt"},
		// RS7's own rule, and the one the acceptance names: a launcher with
		// read access only is the one whose ask names no branch — a review, an
		// artifact and an evaluate launch alike — and the code purpose is what
		// the git token's WRITE set is chosen by (F6). A read-only launch
		// handed it would be a review run that may push.
		{"an ask that names the code purpose and no branch", func(a *identitywire.TicketRequest) {
			a.Branch = ""
			a.Purpose = identitywire.PurposeCode
		}, "purpose"},
		{"a purpose no run has", func(a *identitywire.TicketRequest) { a.Purpose = identitywire.Purpose("deploy") }, "purpose"},
		{"a local placement", func(a *identitywire.TicketRequest) { a.Placement = identitywire.PlacementLocal }, "local run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTickets(t)
			ask := f.goodAsk()
			tc.mutate(&ask)
			rec, body := f.ask(t, f.person(testLauncherAccount), ask)
			e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
			if !strings.Contains(e.Message, tc.names) {
				t.Errorf("the refusal does not name the %s: %s", tc.names, e.Message)
			}
			f.nothingWritten(t)
		})
	}

	t.Run("a body naming a field of its own", func(t *testing.T) {
		f := newTickets(t)
		// The ask is well formed and carries ONE field this wire does not have,
		// which is what a caller reaching for its own identity sends.
		raw, err := json.Marshal(map[string]any{
			"slug": f.slug, "run": f.run, "account": testJobSA,
			"launcher": testLauncherAccount, "max_runtime_seconds": 3600,
			"uid": "a-uid-the-call-chose",
		})
		if err != nil {
			t.Fatalf("building the body: %v", err)
		}
		rec, body := f.raw(t, f.person(testLauncherAccount), string(raw))
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		if !strings.Contains(e.Message, "uid") {
			t.Errorf("the refusal does not name the field it refused: %s", e.Message)
		}
		f.nothingWritten(t)
	})

	t.Run("a body that is not this contract", func(t *testing.T) {
		f := newTickets(t)
		rec, body := f.raw(t, f.person(testLauncherAccount), "{not json")
		f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		f.nothingWritten(t)
	})

	t.Run("an attempt from the orchestrator", func(t *testing.T) {
		f := newTickets(t)
		ask := f.goodAsk()
		ask.Attempt = "wi-1:1"
		ask.ContextRepos = nil
		caller := IdentityCaller{Address: testOrchestratorSA, Class: identitywire.ClassOrchestrator}
		rec, body := f.ask(t, caller, ask)
		f.issued(t, rec, body)
		if got := f.record(t, f.slug, f.run); got.Attempt != "wi-1:1" {
			t.Errorf("the record carries attempt %q, want the orchestrator's own reference: it is what says which attempt the run belongs to", got.Attempt)
		}
	})
}

// TestTicketRefusesWhenTheScopeSaysNoOrFaults is R16 at this route: the scope
// check's refusal is the CALLER's and is answered as the launch-scope refusal,
// while a fault is the SERVICE's — a roles record nobody could read is not an
// empty one, and answering a person "no launch scope" when the service could
// not tell would halt a run that holds its scope on a 403 (a run's gateway
// reads one as a missing invoke grant).
func TestTicketRefusesWhenTheScopeSaysNoOrFaults(t *testing.T) {
	t.Run("the scope refuses the caller", func(t *testing.T) {
		f := newTickets(t)
		f.scope.refuse = errors.New("this caller holds no launch action on this repository")
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		e := f.refused(t, rec, body, testLauncherAccount, StatusUnverified, identitywire.RefusalNoLaunchScope, ReasonNotAdmitted)
		if !strings.Contains(e.Message, "launch action") {
			t.Errorf("the refusal does not carry the checker's own sentence: %s", e.Message)
		}
		f.nothingWritten(t)
	})

	t.Run("the scope faults", func(t *testing.T) {
		f := newTickets(t)
		f.scope.fault = &ScopeFault{What: "the roles node", Err: errors.New("the database could not be read")}
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable)
		if logs := f.logs.String(); !strings.Contains(logs, "could not be judged") {
			t.Errorf("the service's own line does not name the fault: %s", logs)
		}
		f.nothingWritten(t)
	})
}

// TestTicketRefusesWhenTheServiceItselfCannotAnswer is the fail-closed floor:
// every way this service can fail to make the decision is answered as the
// service's own failure and never as a verdict about the caller.
//
// The no-issuer case keeps the contract's "not served" — the code a CLI
// bridges on (R7) — and it is the one case where a caller IS verified, so it
// owes the audit line the mount's own "not served" does not. The wiring faults
// (no store, no scope, no project to claim) are deliberately NOT "not served":
// a CLI reading that would sign the run's identity locally with a row this
// installation may already have moved.
func TestTicketRefusesWhenTheServiceItselfCannotAnswer(t *testing.T) {
	t.Run("no issuer is configured", func(t *testing.T) {
		f := newTickets(t, func(_ *svc, cfg *Config) { cfg.Identity.Signer = "" })
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		e := f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, identitywire.RefusalNotServed, ErrorStateUnavailable)
		if !strings.Contains(e.Message, "fugaro update") {
			t.Errorf("the refusal does not name the fix: %s", e.Message)
		}
		f.nothingWritten(t)
	})

	for _, tc := range []struct {
		name   string
		mutate func(*svc, *Config)
	}{
		{"no issuance store", func(_ *svc, cfg *Config) { cfg.Identity.Store = nil }},
		{"no scope check", func(_ *svc, cfg *Config) { cfg.Identity.Scope = nil }},
		{"no project to claim", func(s *svc, _ *Config) { s.auth.cfg.Project = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTickets(t, tc.mutate)
			rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
			e := f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable)
			if e.Error == identitywire.RefusalNotServed {
				t.Errorf("a wiring fault is answered 'not served': a CLI would bridge on it and sign the identity locally")
			}
			f.nothingWritten(t)
		})
	}

	t.Run("the record cannot be written", func(t *testing.T) {
		f := newTickets(t)
		f.db.DenyNext(1)
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable)
		if logs := f.logs.String(); !strings.Contains(logs, "record could not be written") {
			t.Errorf("the service's own line does not name the failure: %s", logs)
		}
		f.nothingWritten(t)
	})

	t.Run("the run's outcome cannot be read", func(t *testing.T) {
		f := newTickets(t)
		f.db.DenyRead("outcomes")
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable)
		f.nothingWritten(t)
	})
}

// ---------------------------------------------------------------------------
// The profile job's account (RS1, F4)
// ---------------------------------------------------------------------------

const (
	// testProfileEntry is the catalog entry the fixture's repository is mapped
	// to, testProfileDefault the entry the catalog marks default — what a
	// repository the map does not name runs — and testProfileOther an entry the
	// catalog holds that this repository is neither mapped to nor defaulted on.
	// The three are distinct so that each name below says which half of the
	// mapping it is about: the map's member, the catalog's default, or neither.
	testProfileEntry   = "node"
	testProfileDefault = "go"
	testProfileOther   = "rust"
)

// rs1ProfileDoc is one profile at one provider and one repository, in the shape
// the published node spells a profile: the provider decides which repositories
// it may serve (projectpolicy.Admits reads it first) and the list is what it is
// bound to.
func rs1ProfileDoc(provider string, repos ...string) string {
	return `{"provider": "` + provider + `", "cpu": 2, "memory": "8Gi", "timeout_class": "6h", "allow_repos": ["` + strings.Join(repos, `", "`) + `"]}`
}

// rs1Mapping is the fixture's repository mapped to an entry of the catalog, and
// rs1NoMapping the same node with no repository-to-image map at all: the two
// states repoEntriesFor is read in, and the two the arm's answer is the same
// for (a repository runs a profile job either way) while the JOBS differ (its
// own entry's, or the catalog's default).
var (
	rs1Mapping   = `"repo_images": {"` + testRepo + `": "` + testProfileEntry + `"}`
	rs1NoMapping = `"repo_images": {}`
)

// rs1Catalog is the fixture's catalog, with the default mark on its first entry
// exactly when marked: the entry a repository the map does not name runs is the
// one the catalog marks, and `base` (config.DefaultCatalogEntry) where it marks
// none, which is the job the deployer deploys for it.
func rs1Catalog(marked bool) string {
	def := ""
	if marked {
		def = `, "default": true`
	}
	return `{"name": "` + testProfileDefault + `"` + def + `, "source": {"kind": "dockerfile", "repo": "` + testRepoPath + `", "path": "Dockerfile"}},
				{"name": "` + testProfileEntry + `", "source": {"kind": "dockerfile", "repo": "` + testRepoPath + `", "path": "web/Dockerfile"}},
				{"name": "` + testProfileOther + `", "source": {"kind": "dockerfile", "repo": "` + testRepoPath + `", "path": "cli/Dockerfile"}}`
}

// rs1PolicyNode is an installation's published node with everything F4's arm
// reads: two profiles that admit the fixture's repository (so the arm is judged
// over more than one of them), one at the other provider that does not, and the
// two things the arm's answer is computed from — the repository-to-image map
// and the catalog — spelled by the caller, because those two are the whole of
// repoEntriesFor's input and every state the arm differs over is a combination
// of them.
//
// The third entry is in the catalog and in neither half of the mapping, which
// is the entry TestTicketRefusesJobNotMapped is about: the account is only
// admitted for a repository the policy really gives a profile job.
func rs1PolicyNode(mapping string, catalogMarked bool) string {
	return `{
			"version": 16,
			"budget": ` + testBudgetDoc + `,
			"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"],
			"accounts": {
				"default": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]}
			},
			"credentials": {"fallback": "auto"},
			"job_shapes": {
				"standard": ` + rs1ProfileDoc("github", testRepo) + `,
				"strict": ` + rs1ProfileDoc("github", testRepo) + `,
				"elsewhere": ` + rs1ProfileDoc("bitbucket", "bitbucket/"+testRepoPath) + `
			},
			"image_catalog": {"entries": [` + rs1Catalog(catalogMarked) + `]},
			` + mapping + `
		}`
}

// rs1Policy is that node with the fixture's mapping and a catalog whose default
// entry is marked: the installation F4's arm is judged in.
func rs1Policy(t *testing.T) func(*svc, *Config) {
	t.Helper()
	return rs1PolicyFrom(t, rs1Mapping, true)
}

// rs1PolicyFrom is the same node with the two inputs spelled by the caller.
func rs1PolicyFrom(t *testing.T, mapping string, catalogMarked bool) func(*svc, *Config) {
	t.Helper()
	doc := rs1PolicyNode(mapping, catalogMarked)
	return func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, doc)
	}
}

// profileAccount is the address a profile job's runs call as, at the fixture's
// own project: the ONE account of the class (spec item 5), which J2a creates,
// spelled at the domain every account of this installation is spelled at.
func profileAccount() string {
	return ProfileJobAccount(testFirebase)
}

// profileRun is the fixture's run id with a fresh suffix. A run is one record
// owned by one caller (R5, R6), so a test that issues several tickets needs
// several runs — and this keeps the launch day, and so every other check about
// the ask, exactly where the fixture put it.
func profileRun(f *tickets, n int) string {
	return f.run[:len(f.run)-4] + strconv.Itoa(1000+n)
}

// TestTicketAdmitsProfileJobAccountByClaims is F4 and the red step: a launch
// whose account is the profile-job class's — the ONE account J2a creates (spec
// item 5, ProfileJobAccountID), at the address C-RS derives — is issued its
// ticket for a repository the published policy gives a profile job. No arm of
// this route admitted that account before RS1: the three arms above read the
// installation's tables, and a profile job has no row there.
//
// The account is the CLASS and not the job (spec item 5, "One service account
// for every job"; D3612 declined one per catalog entry). Which job called is
// the launcher's word and arrives as C-RS's `job` claim, which RS7 puts on the
// ask; what this route owes in the meantime is the policy's answer about the
// repository, which is the set of pairs pinned below.
func TestTicketAdmitsProfileJobAccountByClaims(t *testing.T) {
	f := newTickets(t, rs1Policy(t))

	ask := f.goodAsk()
	ask.Account = profileAccount()
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.issued(t, rec, body)
	if got := f.record(t, f.slug, f.run).ExpectedAccount; got != ask.Account {
		t.Errorf("the record expects account %q, want the ask's own %q: the claim is what it fences", got, ask.Account)
	}
	// An issue is not audited (a StatusOK line requires a credential, and this
	// route issues none), whatever account the ticket is bound to.
	f.noLines(t)

	// The one account's spelling, pinned where a drift between this service and
	// the deployment would refuse every honest launch of a profile job: the ID
	// is J2a's to create (and a test that pinned it nowhere could not see the
	// two move apart), and the address is that ID at the installation's own
	// project — the domain every account of this installation is spelled in.
	if ProfileJobAccountID != identitywire.ProfileJobAccountID {
		t.Errorf("the profile-job account's ID is %q, and C-RS spells it %q: J2a creates the account both files name, so the two spellings must be one", ProfileJobAccountID, identitywire.ProfileJobAccountID)
	}
	if got, want := profileAccount(), ProfileJobAccountID+"@"+testFirebase+".iam.gserviceaccount.com"; got != want {
		t.Errorf("the profile-job account's address is %q, want %q", got, want)
	}

	// The jobs the policy gives this repository, pinned at the rule the arm is
	// built on: a repository MAPPED to an entry runs that entry's job and NOT
	// the catalog's default one beside it — its runs trust the writers of its
	// mapped entry's Dockerfiles and no others (implementation-plan.md's
	// constraint for RS1) — while a repository the map does not name runs the
	// default entry's job (spec item 3), and one whose catalog marks no default
	// runs `base`, the job the deployer deploys then. Every profile serves every forge
	// (job-model P4), so the one a release behind wrote for Bitbucket is one too.
	for _, tc := range []struct {
		name    string
		mapping string
		marked  bool
		want    []profileJob
	}{
		{
			"the mapped entry alone, and not the catalog's default beside it",
			rs1Mapping, true,
			[]profileJob{{Profile: "elsewhere", Entry: testProfileEntry}, {Profile: "standard", Entry: testProfileEntry}, {Profile: "strict", Entry: testProfileEntry}},
		},
		{
			"the catalog's default, for a repository the map does not name",
			rs1NoMapping, true,
			[]profileJob{{Profile: "elsewhere", Entry: testProfileDefault}, {Profile: "standard", Entry: testProfileDefault}, {Profile: "strict", Entry: testProfileDefault}},
		},
		{
			"base, for a repository the map does not name and a catalog that marks no default",
			rs1NoMapping, false,
			[]profileJob{{Profile: "elsewhere", Entry: config.DefaultCatalogEntry}, {Profile: "standard", Entry: config.DefaultCatalogEntry}, {Profile: "strict", Entry: config.DefaultCatalogEntry}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := decodeTestPolicy(t, rs1PolicyNode(tc.mapping, tc.marked))
			if got := profileJobsFor(p, testRepo); !slices.Equal(got, tc.want) {
				t.Errorf("the jobs the policy gives %s are %v, want %v", testRepo, got, tc.want)
			}
		})
	}

	// The job NAME is the only thing that tells a repository's profile jobs
	// apart — every one of them is called by the same account — and it is what
	// RS7 puts on the ask: the profile and the entry are both in it, truncated
	// and hashed as every name of this installation is (F13: the entry in the
	// segment the provider occupies today).
	if gcp.ProfileJobName("standard", testProfileEntry) == gcp.ProfileJobName("standard", testProfileDefault) {
		t.Errorf("the jobs of two catalog entries are one name: the entry is part of the name, and a repository's entries are different jobs")
	}
	if gcp.ProfileJobName("standard", testProfileEntry) == gcp.ProfileJobName("strict", testProfileEntry) {
		t.Errorf("the jobs of two profiles are one name: the profile is part of the name, and a profile's CPU and memory are its own")
	}

	// The repository's own access check is the one before this arm, and the arm
	// adds no second verdict: a caller the launch scope refuses is refused
	// without the account ever being judged.
	t.Run("a caller the launch scope refuses", func(t *testing.T) {
		f := newTickets(t, rs1Policy(t))
		f.scope.refuse = errors.New("the caller holds no launch scope on this repository")
		ask := f.goodAsk()
		ask.Account = profileAccount()
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.refused(t, rec, body, testLauncherAccount, StatusUnverified, identitywire.RefusalNoLaunchScope, ReasonNotAdmitted)
		f.nothingWritten(t)
	})
}

// TestTicketAdmitsProfileJobAccountOnAConvergedInstallation is J5c's state read
// by this route: the switch has retired every per-repository job and emptied
// the shared and the review tables, so the installation holds no account row at
// all — and the project its accounts live in is the one its deployment spells
// (Config.GCPProject). A profile job is still the class that serves it. The arm
// holds the ask's account to the project the deployment names
// (installationAccountDomain), and with no row left to read that spelling is
// the only source: a service that read the three job tables alone would answer
// "" and refuse every ask a run of that installation makes.
func TestTicketAdmitsProfileJobAccountOnAConvergedInstallation(t *testing.T) {
	f := newTickets(t, rs1Policy(t), func(s *svc, cfg *Config) {
		cfg.GCPProject = testFirebase
	})

	ask := f.goodAsk()
	ask.Account = profileAccount()
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.issued(t, rec, body)
}

// TestTicketRefusesJobNotMapped is F4's other half, and the reason the arm is
// built by COMPUTING the policy's jobs rather than by recognising an address:
// an ask carrying the profile-job account for a repository the policy gives no
// profile job is refused like any other foreign account.
//
// Each subtest is one way the repository can be the wrong one for the ask: the
// policy admits no profile on it, the project is not this installation's, or
// the node could not be read at all — which is the service's own failure and
// never a verdict about the caller (D143,
// pairShared's own reading of an unreadable node). The job the ask names is
// held to the policy's mapping too (RS1): the account proves the class, the job
// name is the launcher's word, and a ticket for a job the policy does not map is
// one whose run every call would refuse (profileJobScope).
func TestTicketRefusesJobNotMapped(t *testing.T) {
	for _, tc := range []struct{ name, job string }{
		{"a job name the policy maps nothing to", "fugaro-p-chk981-nosuch"},
		{"a catalog entry the repository is not mapped to", gcp.ProfileJobName("standard", testProfileOther)},
		{"no job at all", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTickets(t, rs1Policy(t))
			ask := f.goodAsk()
			ask.Account = profileAccount()
			ask.ProfileJob = tc.job
			rec, body := f.ask(t, f.person(testLauncherAccount), ask)
			e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
			if tc.job != "" && strings.Contains(e.Message, tc.job) {
				t.Errorf("the refusal repeats the ask's job name: %s", e.Message)
			}
			f.nothingWritten(t)
		})
	}

	t.Run("each mapped job is issued", func(t *testing.T) {
		f := newTickets(t, rs1Policy(t))
		for i, profile := range []string{"standard", "strict"} {
			ask := f.goodAsk()
			ask.Run = profileRun(f, i)
			ask.Branch = "fugaro/" + ask.Run
			ask.Account = profileAccount()
			ask.ProfileJob = gcp.ProfileJobName(profile, testProfileEntry)
			rec, body := f.ask(t, f.person(testLauncherAccount), ask)
			f.issued(t, rec, body)
		}
	})

	t.Run("a repository no profile of the policy admits", func(t *testing.T) {
		// The account is a profile job's of THIS policy, and the ask is for the
		// installation's other repository: the account proves the class and not
		// the repository, so it is the policy's own answer about the repository
		// one level down that has to refuse it.
		// The default profile reads the project's enrolment, not its own list
		// (D3421), so the other repository is left out of the enrolment.
		doc := strings.ReplaceAll(rs1PolicyNode(rs1Mapping, true),
			`["`+testRepo+`", "`+testOtherRepo+`"]`, `["`+testRepo+`"]`)
		f := newTickets(t, func(s *svc, _ *Config) { s.policy.shared = decodeTestPolicy(t, doc) })
		ask := f.goodAsk()
		ask.Slug = testSlug(t, testOtherRepoPath)
		ask.Repo = testOtherRepo
		ask.Account = profileAccount()
		ask.ProfileJob = gcp.ProfileJobName("standard", testProfileDefault)
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		if !strings.HasSuffix(e.Message, refusalJobShape) {
			t.Errorf("the refusal is %q, want it to end %q", e.Message, refusalJobShape)
		}
		f.nothingWritten(t)
	})

	t.Run("a repository the map does not name still runs the default entry's job", func(t *testing.T) {
		// The other side of the same rule: the entry is the catalog's default
		// and this repository is named by no map, which is what its workflows
		// run (spec item 3), so the ask is admitted.
		f := newTickets(t, rs1PolicyFrom(t, rs1NoMapping, true))
		ask := f.goodAsk()
		ask.Account = profileAccount()
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.issued(t, rec, body)
	})

	t.Run("a profile job at another project", func(t *testing.T) {
		f := newTickets(t, rs1Policy(t))
		ask := f.goodAsk()
		ask.Account = ProfileJobAccount("another-project")
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
		f.nothingWritten(t)
	})

	t.Run("a policy the service cannot read", func(t *testing.T) {
		f := newTickets(t, rs1Policy(t), func(s *svc, _ *Config) {
			s.policy.sharedErr = errors.New("the database refused the read")
		})
		ask := f.goodAsk()
		ask.Account = profileAccount()
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable)
		if logs := f.logs.String(); !strings.Contains(logs, "published policy could not be read") {
			t.Errorf("the service's own line does not name the failed read: %s", logs)
		}
		f.nothingWritten(t)
	})
}

// T2's tests: the repository the ticket route signs into the record's claims
// (D3740). The name is the one the installation's own table holds for the ask's
// slug, held to ValidateRepoClaim's form and hash and to the project's published
// allow-list (AdmitRepo, read through the scope's policy hook) — and it is
// signed for every class the route admits, the orchestrator's included, because
// the launch scope never judges that class against a repository (R8).

// TestTicketSignsTheRepositoryClaim: the name the installation's own table holds
// for the ask's slug travels into the record's claims, so a reader resolves a
// run's repository from its verified identity once the table is gone (R1).
func TestTicketSignsTheRepositoryClaim(t *testing.T) {
	t.Run("a person on the roster", func(t *testing.T) {
		f := newTickets(t)
		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		f.issued(t, rec, body)
		if got := f.record(t, f.slug, f.run).Claims.Repo; got != testRepo {
			t.Errorf("the record's claims carry repository %q, want the installation's own %q (D3740)", got, testRepo)
		}
	})

	// R8: the orchestrator's ask is bound to an attempt of its own record and
	// judged by no launch scope (LM24), so this route is the only place its
	// repository meets the project's allow-list — and a name it did not meet
	// would strand orchestrated runs the moment the table goes (phase 2).
	t.Run("the resident orchestrator", func(t *testing.T) {
		f := newTickets(t)
		ask := f.goodAsk()
		ask.Attempt = "wi-1:1"
		ask.ContextRepos = nil
		caller := IdentityCaller{Address: testOrchestratorSA, Class: identitywire.ClassOrchestrator}
		rec, body := f.ask(t, caller, ask)
		f.issued(t, rec, body)
		if got := f.record(t, f.slug, f.run).Claims.Repo; got != testRepo {
			t.Errorf("the orchestrator's run is signed repository %q, want the installation's own %q (R8)", got, testRepo)
		}
	})
}

// TestTicketRefusesARepositoryThePolicyDoesNotAdmit: the name is admitted by the
// project's published allow-list, read through the scope's own policy hook
// (D3740, R5), and a repository the list does not admit is refused with the
// launch scope's own refusal — it is the same fact the gate refuses one step
// earlier. It holds for the orchestrator's class too (R8), which the launch
// scope never judges against a repository.
func TestTicketRefusesARepositoryThePolicyDoesNotAdmit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		caller  IdentityCaller
		attempt identitywire.AttemptID
	}{
		{"a person on the roster", IdentityCaller{Address: testLauncherAccount, Class: identitywire.ClassPerson}, ""},
		{"the resident orchestrator", IdentityCaller{Address: testOrchestratorSA, Class: identitywire.ClassOrchestrator}, "wi-1:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTickets(t)
			// A published policy that admits another repository and not this
			// one: the profile-job account arm reads the same policy, so the ask
			// is refused there and nothing is signed.
			f.policy.shared.AllowRepos = []string{testOtherRepo}
			ask := f.goodAsk()
			ask.Attempt = tc.attempt
			ask.ContextRepos = nil
			rec, body := f.ask(t, tc.caller, ask)
			f.refused(t, rec, body, tc.caller.Address, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
			f.nothingWritten(t)
		})
	}
}

// TestTicketRefusesAnAskThatNamesNoRepository is R2 and T8's red step at this
// route: the repository name is the launcher's to send, and the installation's
// table that answered an ask naming none is gone. A slug names its repository
// back only against a table, so an ask that carries no name can be signed no
// repository at all — and it is a launcher of the release behind, whose own
// answer names the one fix.
func TestTicketRefusesAnAskThatNamesNoRepository(t *testing.T) {
	f := newTickets(t)
	ask := f.goodAsk()
	ask.Repo = ""
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	e := f.refused(t, rec, body, testLauncherAccount, StatusUnverified, identitywire.RefusalRepoRequired, ReasonNotAdmitted)
	if !strings.Contains(e.Message, "fugaro update") {
		t.Errorf("the refusal does not name the fix: %s", e.Message)
	}
	f.nothingWritten(t)
}

// TestTicketRefusesAnAskWithNoPublishedPolicy: R5 in phase 2. The ask carries
// the repository's own name, but the project has published no policy — so there
// is no allow_repos list that could admit it, and the name cannot be judged. A
// project with NO published policy is a different thing from one that published
// an empty allow-list, but both sign nothing (T8).
func TestTicketRefusesAnAskWithNoPublishedPolicy(t *testing.T) {
	f := newTickets(t, func(s *svc, _ *Config) { s.policy.sharedFound = false })
	ask := f.goodAsk()
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
	f.nothingWritten(t)
}

// TestTicketSignsTheNameTheAskCarries: T7/D3740. A launcher that carries the
// run's canonical repository is signed that name, held to the form and hash a
// table entry was held to (the route's shape check) and to the project's
// published allow-list. Since T8 it is the only source of one.
func TestTicketSignsTheNameTheAskCarries(t *testing.T) {
	f := newTickets(t)
	ask := f.goodAsk()
	ask.Repo = testRepo
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.issued(t, rec, body)
	if got := f.record(t, f.slug, f.run).Claims.Repo; got != testRepo {
		t.Errorf("the record's claims carry repository %q, want the name the ask carried, %q (T7)", got, testRepo)
	}
}

// TestTicketRefusesANameThatIsNotTheSlugsRepository: the ask's own name is held
// to the same rule a table entry was (ValidateRepoClaim): it must be canonical
// and hash to the run's slug. testOtherRepo is canonical but hashes to another
// repository's slug, so the ask names a repository that is not its own and is
// refused at the shape check — before anything of the installation is read, and
// long before a name is signed.
func TestTicketRefusesANameThatIsNotTheSlugsRepository(t *testing.T) {
	f := newTickets(t)
	ask := f.goodAsk()
	ask.Repo = testOtherRepo
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
	f.nothingWritten(t)
}

// TestTicketAnswersUnavailableWhenThePolicyCannotBeRead: a policy node nobody
// could read is the service's own failure and never an allow-list that admits
// nothing (R5, R16). A run's gateway reads a 403 as a missing invoke grant and
// halts, so a launch that holds its scope must not be told it does not.
func TestTicketAnswersUnavailableWhenThePolicyCannotBeRead(t *testing.T) {
	f := newTickets(t, func(s *svc, _ *Config) { s.policy.sharedErr = errors.New("the database refused the read") })
	rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
	f.refused(t, rec, body, testLauncherAccount, StatusUnavailable, ErrorStateUnavailable, ErrorStateUnavailable)
	if logs := f.logs.String(); !strings.Contains(logs, "could not be read") {
		t.Errorf("the service's own line does not name the fault: %s", logs)
	}
	f.nothingWritten(t)
}

// TestTicketRefusesAnAskOverTheCap: the repository claim is never dropped, so
// an ask whose claim set does not fit the cap a custom token may carry is
// refused rather than signed without a repository (T8, F6, R1).
//
// Phase 1 dropped the name and let the installation's table answer for the run;
// the table is gone, so a name that does not fit is a run with no repository at
// all and the launcher has to narrow the ask.
func TestTicketRefusesAnAskOverTheCap(t *testing.T) {
	f := newTickets(t)

	// One ask with a short context repo: the set the route builds for it, and
	// the width the padding below is measured against.
	base := f.goodAsk()
	base.ContextRepos = []string{"acme/pad"}
	res, body := f.ask(t, f.person(testLauncherAccount), base)
	f.issued(t, res, body)
	full := f.record(t, f.slug, f.run).Claims
	if full.Repo != testRepo {
		t.Fatalf("the record of an ask inside the cap carries repository %q, want the ask's %q", full.Repo, testRepo)
	}

	// The context repo that puts the set one byte over the cap. The ask is for
	// a run of its own, so a record written for it would be a record this
	// refusal left and not the one the ask above earned.
	pad := token.MaxClaimsBytes + 1 - token.ClaimsSize(full)
	if pad <= 0 {
		t.Fatalf("the set is %d bytes, already over the %d cap: this test cannot state the boundary", token.ClaimsSize(full), token.MaxClaimsBytes)
	}
	const overCapRun = "20261020-090001-ab12"
	ask := f.goodAsk()
	ask.Run = overCapRun
	ask.ContextRepos = []string{"acme/pad" + strings.Repeat("p", pad)}
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
	if _, found, err := f.store.Get(context.Background(), f.slug, overCapRun); err != nil || found {
		t.Errorf("the refused ask wrote a record (found=%v, err=%v): a claim set that does not fit the cap is refused before anything is stored", found, err)
	}
}

// rs1NoCatalogNode is the fixture's node with no image_catalog at all: the
// state of an installation that has published none (the owner's sandbox).
func rs1NoCatalogNode(mapping string) string {
	return strings.Replace(rs1PolicyNode(mapping, false), `"image_catalog": {"entries": [`+rs1Catalog(false)+`]},`, "", 1)
}

// TestTicketAdmitsProfileJobOnAnInstallationWithNoCatalog is the sandbox's
// launch: no catalog, an admitted github repository, profile `standard`. The
// deployer deploys the `base` profile job there (ProfileJobEntries), so the
// service admits the ask onto it; before the fix it refused every such launch.
func TestTicketAdmitsProfileJobOnAnInstallationWithNoCatalog(t *testing.T) {
	doc := rs1NoCatalogNode(rs1NoMapping)
	p := decodeTestPolicy(t, doc)
	if p.ImageCatalog != nil {
		t.Fatalf("the fixture still carries a catalog")
	}
	f := newTickets(t, func(s *svc, _ *Config) { s.policy.shared = decodeTestPolicy(t, doc) })
	ask := f.goodAsk()
	ask.Account = profileAccount()
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.issued(t, rec, body)
	if !slices.Contains(profileJobsFor(p, testRepo), profileJob{Profile: "standard", Entry: config.DefaultCatalogEntry}) {
		t.Errorf("the jobs the policy gives %s are %v, want standard on %s among them", testRepo, profileJobsFor(p, testRepo), config.DefaultCatalogEntry)
	}
}

// TestProfileJobsForAreDeployedJobs holds the service's admission to the
// deployer's job set (projectpolicy.ProfileJobEntries × the policy's profiles,
// what infra.ProfileJobs deploys): every pair the service admits for a
// repository is a deployed job, an admitted repository is admitted on exactly
// the profiles that admit it, and a repository the project does not admit gets
// none. A pair admitted and not deployed is a launch onto no job; a deployed
// job never admitted is the refusal the sandbox hit.
func TestProfileJobsForAreDeployedJobs(t *testing.T) {
	notAdmitted := strings.ReplaceAll(rs1PolicyNode(rs1Mapping, true),
		`["`+testRepo+`", "`+testOtherRepo+`"]`, `["`+testRepo+`"]`)
	for _, tc := range []struct {
		name, doc string
		repo      string
		entry     string // the one entry the repository runs; "" for none
	}{
		{"no catalog", rs1NoCatalogNode(rs1NoMapping), testRepo, config.DefaultCatalogEntry},
		{"no catalog, mapped", rs1NoCatalogNode(rs1Mapping), testRepo, testProfileEntry},
		{"a catalog with no default", rs1PolicyNode(rs1NoMapping, false), testRepo, config.DefaultCatalogEntry},
		{"a catalog with a default", rs1PolicyNode(rs1NoMapping, true), testRepo, testProfileDefault},
		{"repo_images names the repository", rs1PolicyNode(rs1Mapping, true), testRepo, testProfileEntry},
		{"repo_images names another repository", rs1PolicyNode(rs1Mapping, true), testOtherRepo, testProfileDefault},
		{"a repository the project does not admit", notAdmitted, testOtherRepo, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := decodeTestPolicy(t, tc.doc)
			deployed := map[profileJob]bool{}
			for _, name := range p.JobShapeNames() {
				for _, entry := range p.ProfileJobEntries() {
					deployed[profileJob{Profile: name, Entry: entry}] = true
				}
			}
			var want []profileJob
			if tc.entry != "" {
				for _, name := range p.JobShapeNames() {
					if ok, err := p.Admits(name, tc.repo); err == nil && ok {
						want = append(want, profileJob{Profile: name, Entry: tc.entry})
					}
				}
			}
			got := profileJobsFor(p, tc.repo)
			if !slices.Equal(got, want) {
				t.Errorf("the service admits %v for %s, want %v", got, tc.repo, want)
			}
			for _, j := range got {
				if !deployed[j] {
					t.Errorf("the service admits %v, which the deployer does not deploy (%v)", j, p.ProfileJobEntries())
				}
			}
		})
	}
}

func workflowPinPolicy(t *testing.T, pins string) func(*svc, *Config) {
	t.Helper()
	return rs1PolicyFrom(t, rs1Mapping+`, "workflow_images": {`+pins+`}`, true)
}

func (f *tickets) askJob(t *testing.T, workflow, entry string) (*httptest.ResponseRecorder, []byte) {
	t.Helper()
	ask := f.goodAsk()
	ask.Account = profileAccount()
	ask.Workflow = workflow
	ask.ProfileJob = gcp.ProfileJobName("standard", entry)
	return f.ask(t, f.person(testLauncherAccount), ask)
}

func TestTicketAdmitsTheWorkflowImagesJob(t *testing.T) {
	f := newTickets(t, workflowPinPolicy(t, `"`+testRepo+`/web": "`+testProfileOther+`"`))
	rec, body := f.askJob(t, "web", testProfileOther)
	f.issued(t, rec, body)
}

func TestTicketRefusesAnotherWorkflowsJob(t *testing.T) {
	for _, tc := range []struct{ name, workflow, entry string }{
		{"the repository's job for a pinned workflow", "web", testProfileEntry},
		{"the pinned job for an unpinned workflow", "api", testProfileOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTickets(t, workflowPinPolicy(t, `"`+testRepo+`/web": "`+testProfileOther+`"`))
			rec, body := f.askJob(t, tc.workflow, tc.entry)
			e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
			if !strings.HasSuffix(e.Message, refusalJobNotMapped) {
				t.Errorf("the refusal is %q, want it to end %q", e.Message, refusalJobNotMapped)
			}
			f.nothingWritten(t)
		})
	}
}

func TestTicketFallsThroughADroppedWorkflowKey(t *testing.T) {
	// A key update dropped is an absent key, and the node refuses an empty one.
	f := newTickets(t, workflowPinPolicy(t, `"`+testRepo+`/api": "`+testProfileOther+`"`))
	rec, body := f.askJob(t, "web", testProfileEntry)
	f.issued(t, rec, body)
}

func TestTicketRefusesAnUnadmittingProfileWithItsOwnReason(t *testing.T) {
	doc := strings.ReplaceAll(rs1PolicyNode(rs1Mapping, true), `["`+testRepo+`", "`+testOtherRepo+`"]`, `["`+testRepo+`"]`)
	f := newTickets(t, func(s *svc, _ *Config) { s.policy.shared = decodeTestPolicy(t, doc) })
	ask := f.goodAsk()
	ask.Slug, ask.Repo = testSlug(t, testOtherRepoPath), testOtherRepo
	ask.Account = profileAccount()
	ask.ProfileJob = gcp.ProfileJobName("standard", testProfileDefault)
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
	if !strings.HasSuffix(e.Message, refusalJobShape) {
		t.Errorf("the refusal is %q, want it to end %q", e.Message, refusalJobShape)
	}
}

// A profile's own allow_repos does not narrow Admits: `elsewhere` serves what
// the project enrols, so its job for the repository is a mapped job.
func TestTicketRefusesAProfileThatDoesNotAdmitTheRepo(t *testing.T) {
	f := newTickets(t, rs1Policy(t))
	ask := f.goodAsk()
	ask.Account = profileAccount()
	ask.ProfileJob = gcp.ProfileJobName("nosuch", testProfileEntry)
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
	if !strings.HasSuffix(e.Message, refusalJobNotMapped) {
		t.Errorf("the refusal is %q, want it to end %q", e.Message, refusalJobNotMapped)
	}
}

func TestTicketRefusalIsShortAndNamesUpdate(t *testing.T) {
	if got := requestRefused + refusalJobNotMapped; len(got) >= 140 || !strings.Contains(got, "fugaro update") {
		t.Errorf("the ticket's refusal is %d bytes and reads %q", len(got), got)
	}
}

func TestRunScopeAdmitsTheWorkflowImagesJob(t *testing.T) {
	s := newSvcWith(t, workflowPinPolicy(t, `"`+testRepo+`/web": "`+testProfileOther+`"`))
	id := Identity{JobClass: ClassProfileJob, Repo: testRepo, Slug: s.slug}
	for _, tc := range []struct {
		workflow, entry string
		ok              bool
	}{
		{"web", testProfileOther, true},
		{"web", testProfileEntry, false},
		{"api", testProfileEntry, true},
		{"api", testProfileOther, false},
	} {
		scope := identitywire.RunScope{Repo: s.slug, Workflow: tc.workflow, Job: gcp.ProfileJobName("standard", tc.entry)}
		err := s.server.profileJobScope(context.Background(), id, scope, true)
		if (err == nil) != tc.ok {
			t.Errorf("workflow %q on %q: err = %v, want ok %v", tc.workflow, tc.entry, err, tc.ok)
		}
		if err != nil && !strings.HasSuffix(err.Error(), refusalRunJob) {
			t.Errorf("the refusal is %q, want it to end %q", err, refusalRunJob)
		}
	}
}

// localAsk is goodAsk for a run on the person's own machine, on a project that
// allows it: it names the profile job and no account.
func (f *tickets) localAsk(mode projectpolicy.LocalRunsMode) identitywire.TicketRequest {
	f.policy.shared.LocalRuns = &projectpolicy.LocalRuns{Mode: mode}
	ask := f.goodAsk()
	ask.Account, ask.Placement = "", identitywire.PlacementLocal
	return ask
}

func TestLocalTicketPersonOnly(t *testing.T) {
	for _, class := range []identitywire.CallerClass{identitywire.ClassServiceAccount, identitywire.ClassOrchestrator, identitywire.ClassJobAccount} {
		f := newTickets(t)
		caller := IdentityCaller{Address: testLauncherAccount, Class: class}
		rec, body := f.ask(t, caller, f.localAsk(projectpolicy.LocalRunsAll))
		f.refused(t, rec, body, caller.Address, StatusUnverified, identitywire.RefusalCallerNotAdmitted, ReasonNotAdmitted)
		f.nothingWritten(t)
	}
	f := newTickets(t)
	ask := f.localAsk(projectpolicy.LocalRunsAll)
	ask.Account = testJobSA
	rec, body := f.ask(t, f.person(testLauncherAccount), ask)
	f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
	f.nothingWritten(t)

	rec, body = f.ask(t, f.person(testLauncherAccount), f.localAsk(projectpolicy.LocalRunsNoSecrets))
	f.issued(t, rec, body)
	got := f.record(t, f.slug, f.run)
	if got.Placement != identitywire.PlacementLocal || got.Caller != testLauncherAccount || got.ExpectedAccount != "" || got.Claims.ProfileJob == "" {
		t.Errorf("the local record is %+v", got)
	}
}

func TestLocalTicketRefusedWhenOff(t *testing.T) {
	for name, tc := range map[string]struct {
		mode   projectpolicy.LocalRunsMode
		repos  projectpolicy.LocalRunsRepos
		route  any
		status int
		code   string
		audit  string
	}{
		"absent":        {},
		"off":           {mode: projectpolicy.LocalRunsOff},
		"repo off":      {mode: projectpolicy.LocalRunsAll, repos: projectpolicy.LocalRunsRepos{testRepo: projectpolicy.LocalRunsOff}},
		"workspace":     {mode: projectpolicy.LocalRunsAll, route: map[string]any{"version": 1, "address": "https://ws.example.invalid", "github": "workspace"}},
		"bad route":     {mode: projectpolicy.LocalRunsAll, route: map[string]any{"version": 99}, status: StatusUnavailable, code: ErrorStateUnavailable, audit: ErrorStateUnavailable},
		"project route": {mode: projectpolicy.LocalRunsAll, route: map[string]any{"version": 1, "address": "https://ws.example.invalid"}, status: http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTickets(t)
			ask := f.localAsk(tc.mode)
			if tc.mode == "" {
				f.policy.shared.LocalRuns = nil
			} else {
				f.policy.shared.LocalRuns.Repos = tc.repos
			}
			if tc.route != nil {
				f.db.Set(creds.RoutePath(f.slug), tc.route)
			}
			rec, body := f.ask(t, f.person(testLauncherAccount), ask)
			if tc.status == http.StatusOK {
				f.issued(t, rec, body)
				return
			}
			if tc.status == 0 {
				tc.status, tc.code, tc.audit = StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused
			}
			f.refused(t, rec, body, testLauncherAccount, tc.status, tc.code, tc.audit)
			f.nothingWritten(t)
		})
	}
}

func TestLocalTicketExpiresAtTimeout(t *testing.T) {
	f := newTickets(t)
	rec, body := f.ask(t, f.person(testLauncherAccount), f.localAsk(projectpolicy.LocalRunsAll))
	f.issued(t, rec, body)
	if got, want := f.record(t, f.slug, f.run).Claims.FX, token.ExpiryFX(f.now, testAskRuntime); !got.Equal(want) {
		t.Errorf("fx = %s, want %s", got, want)
	}
}
