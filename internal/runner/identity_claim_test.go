package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
	"golang.org/x/oauth2"
)

// These are LM7's runner half: the run claims the identity the launcher was
// issued a ticket for, and the bridge that holds both mechanisms for one
// release (R7) -- the claim where the execution carries a ticket, the sealed
// object where it carries the old marker.
//
// The claim is a whole run's, not a fixture's idea of one: what the tests read
// is what the installation's credentials service saw (the fixture's upstream,
// which a cascade run sends every call of its own to) and what the run ended
// with, because the two things that can go wrong here -- claiming twice, and
// running with no identity at all -- are both invisible from inside the run.
//
// ticket is the one-time secret the launcher of this release put on the
// execution (identitywire.TicketEnv, LM6). It is a fixture's own value and
// never a credential: the stand-in below is the only service it reaches.
const ticketFixture = "fake-ticket-0f1e2d3c-not-a-credential"

// claimCall is one call the run made on the claim route, as the fixture's
// upstream read it.
type claimCall struct {
	method string
	header http.Header
	body   []byte
}

// claimCalls returns the calls the fixture's upstream read on the claim route.
// A cascade run sends every call it makes to the credentials service to the one
// host (C1.15), so this is where the run's claim is read -- and the tests that
// assert a run made none read the same list, so the absence is this upstream's
// observation and not the run's own account of itself.
func claimCalls(t *testing.T, f *anthropicfake.Fake) []claimCall {
	t.Helper()
	seen := f.Seen()
	var out []claimCall
	for i, r := range seen {
		if r.URL.Path == identitywire.ClaimPath {
			out = append(out, claimCall{method: r.Method, header: r.Header, body: f.Body(i)})
		}
	}
	return out
}

// answerClaim makes the fixture's upstream answer the claim route with answer,
// and every other path as the cascade stand-in did. n is the number of the
// claim this is (1 for the first), so a test can fail one and answer the next.
func answerClaim(t *testing.T, b *bk, answer func(n int, header http.Header, body []byte) anthropicfake.Reply) {
	t.Helper()
	model := b.fake.Func
	if model == nil {
		t.Fatal("the fixture's upstream answers no calls: a cascade run's own route through the service is what these tests read")
	}
	var mu sync.Mutex
	n := 0
	b.fake.Func = func(r *http.Request, body []byte) anthropicfake.Reply {
		if r.URL.Path != identitywire.ClaimPath {
			return model(r, body)
		}
		mu.Lock()
		n++
		this := n
		mu.Unlock()
		return answer(this, r.Header, body)
	}
}

// claimed is the fixture's run as a launch of this release leaves it: the
// execution carries a ticket and the launcher provisioned nothing else (LM6).
// The claim is the only way this run can reach an identity at all: the sealed
// object and the marker the release behind's launcher left are gone (LM18).
func claimed(t *testing.T, b *bk) {
	t.Helper()
	b.noTicket()
	b.deps.Env = append(filterEnv(b.deps.Env, identitywire.TicketEnv), identitywire.TicketEnv+"="+ticketFixture)
	b.deps.Backend.Ticket = ticketFixture
}

// claimAnswer is the service's answer to a claim that landed: the custom token
// the record's claims were signed into, as LM2's route answers it.
func claimAnswer(t *testing.T, custom string) anthropicfake.Reply {
	t.Helper()
	body, err := json.Marshal(identitywire.ClaimResponse{Token: custom, ExpiresAt: time.Now().Add(3 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return anthropicfake.Reply{Header: jsonHeader(), Body: string(body)}
}

// jsonHeader is the content type every answer of the service carries.
func jsonHeader() http.Header {
	return http.Header{"Content-Type": []string{"application/json"}}
}

// TestRunnerClaimsItsIdentity: a run whose execution carries a ticket claims
// its identity from the service, with the job's own Google ID token and a nonce
// the run drew itself, and exchanges the token the claim answered -- the run
// then lives on that identity, accounted for like any other (LM7, C1, R2).
//
// The fixture's launch minted nothing: there is no token object in the bucket
// and no marker in the job, so the claim is the only identity this run can
// reach, and a run that read the bucket instead of claiming stops before any
// agent call.
func TestRunnerClaimsItsIdentity(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	// The token the service signs for this run: the claims the record carries,
	// minted by the fixture's own signer, which is the identity the run's
	// exchange takes and the session opens on.
	custom := b.mintToken(repoSlug, runID, time.Now())
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return claimAnswer(t, custom)
	})
	claimed(t, b)

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a run that claims its identity must finish on it: rec = %+v, err = %v", rec, err)
	}
	calls := claimCalls(t, b.fake)
	if len(calls) != 1 {
		t.Fatalf("the credentials service was asked to claim %d times, want the run's one: a claim is taken once (R5)", len(calls))
	}
	c := calls[0]
	if c.method != http.MethodPost {
		t.Errorf("the claim is a %s, want a POST", c.method)
	}
	// The job's own Google ID token is what the service decides the claim by
	// (R2): nothing but its account is read, and it is the identity the job
	// presents and no other.
	if got := c.header.Get("Authorization"); got != "Bearer "+beatIDToken {
		t.Errorf("the claim's Authorization is %q, want the job's own ID token from the metadata server", got)
	}
	var req identitywire.ClaimRequest
	if err := json.Unmarshal(c.body, &req); err != nil {
		t.Fatalf("the claim's body is not the route's request: %v", err)
	}
	if req.Ticket != ticketFixture {
		t.Errorf("the claim presents the ticket %q, want the one the launcher put on the execution", req.Ticket)
	}
	if len(req.Nonce) < 16 {
		t.Errorf("the claim carries the nonce %q, want a value the run drew itself (R2)", req.Nonce)
	}
	if req.Nonce == ticketFixture {
		t.Error("the claim's nonce is the ticket: it is the run's own value, drawn here, and the service keeps only its digest")
	}

	// Nothing the run published carries the ticket. It is a secret of the
	// service's, handed to one execution, and it dies into a token at this
	// claim; the record and every line the run wrote are read back for it.
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(ticketFixture)) {
		t.Error("the run's record carries the ticket, which is a secret of the service's")
	}
	if strings.Contains(b.logs.String(), ticketFixture) {
		t.Errorf("a log line carries the ticket:\n%s", b.logs.String())
	}
}

// TestRunnerHaltsWhenTicketAlreadyClaimed: a ticket is claimed once (R5). The
// second claim is refused with one audit line, and the run that lost halts
// saying so -- no session, no cap and no kill switch would be worse than
// stopping, and a refusal is a decision: the run does not ask again.
func TestRunnerHaltsWhenTicketAlreadyClaimed(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	body, err := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ticket was already claimed"})
	if err != nil {
		t.Fatal(err)
	}
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusConflict, Header: jsonHeader(), Body: string(body)}
	})
	claimed(t, b)

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a refused claim halts the run, and a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted {
		t.Fatalf("the run did not halt on a refused claim: %+v", rec)
	}
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the halt is %+v, want the credentials service's own refusal class (%s)", rec.Halt, runstore.HaltBudgetUnavailable)
	}
	if !strings.Contains(rec.Halt.Detail, "already claimed") {
		t.Errorf("the halt's detail does not say the ticket was already claimed: %q", rec.Halt.Detail)
	}
	if !strings.Contains(rec.Halt.Detail, identitywire.RefusalIdentityRefused) {
		t.Errorf("the halt's detail does not name the contract's own code: %q", rec.Halt.Detail)
	}
	if !strings.Contains(rec.Halt.Detail, "fugaro run") {
		t.Errorf("the halt's detail names no fix: %q", rec.Halt.Detail)
	}
	if got := len(claimCalls(t, b.fake)); got != 1 {
		t.Errorf("the service was asked to claim %d times after refusing one, want one: a refusal is an answer, and asking again answers the same thing", got)
	}
	if rec.Halt.Detail == "" || !strings.Contains(rec.Halt.Detail, "already claimed") {
		t.Errorf("the detail is not the sentence a person reads: %q", rec.Halt.Detail)
	}
}

// TestRunnerRetriesThenHaltsWhenIssuerUnreachable: a service that answers no
// call is retried with backoff for a bounded time and then the run halts (R1,
// spec §Resilience). Every attempt presents the SAME nonce, because a retry
// after a lost answer must not be a second claim (R2): the first attempt may
// have landed at the service, and the nonce is what makes the second call the
// same claim rather than another one.
func TestRunnerRetriesThenHaltsWhenIssuerUnreachable(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	// No status line at all: the connection is dropped, which is what a service
	// that is not there answers a run.
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{DropBeforeHeaders: true}
	})
	claimed(t, b)

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted {
		t.Fatalf("the run did not halt on a service that answers nothing: %+v", rec)
	}
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the halt is %+v, want %s (D143: a run that cannot reach the credentials service halts like budget_unavailable)", rec.Halt, runstore.HaltBudgetUnavailable)
	}
	if !strings.Contains(rec.Halt.Detail, "could not be reached") {
		t.Errorf("the halt's detail does not say the service could not be reached: %q", rec.Halt.Detail)
	}
	if !strings.Contains(rec.Halt.Detail, "fugaro run") {
		t.Errorf("the halt's detail names no fix: %q", rec.Halt.Detail)
	}
	calls := claimCalls(t, b.fake)
	if len(calls) < 2 {
		t.Fatalf("the service saw %d claim attempts, want the retry: an attempt nothing answered is asked again", len(calls))
	}
	var nonces []string
	for _, c := range calls {
		var req identitywire.ClaimRequest
		if err := json.Unmarshal(c.body, &req); err != nil {
			t.Fatalf("a claim's body is not the route's request: %v", err)
		}
		nonces = append(nonces, req.Nonce)
	}
	for i, got := range nonces {
		if got != nonces[0] {
			t.Fatalf("attempt %d presents the nonce %q, want the first attempt's %q: a retry of a claim that may have landed is not a second claim (R2)", i+1, got, nonces[0])
		}
	}
}

// TestTheTicketIsReadFromTheJobEnvironment: the ticket is a launch fact and
// travels in the execution's environment (identitywire.TicketEnv, LM6), so this
// is where the runner reads it -- and an environment value this run cannot use
// stops it rather than leaving it to read as "no ticket", which is a launch
// this run would then run on with no identity at all (LM18: the seal the
// release behind's launcher left is gone).
func TestTheTicketIsReadFromTheJobEnvironment(t *testing.T) {
	be, err := runner.BackendFromEnv(envOf(map[string]string{identitywire.TicketEnv: ticketFixture}), false)
	if err != nil || be.Ticket != ticketFixture {
		t.Fatalf("a ticket in the job's environment = %+v, %v, want it read", be, err)
	}
	// A value the run cannot present is damage to the job's environment, and it
	// fails closed: the ticket it cannot use must not become a run that reads
	// "no ticket" and goes on with nothing to claim.
	// The last is longer than any ticket the service draws (crypto/rand, like
	// the slip's claim secret): a job's environment is not a place to carry a
	// secret this run would then put in a request.
	for _, bad := range []string{"", "two words", "a\nnewline", strings.Repeat("t", 1<<10)} {
		be, err := runner.BackendFromEnv(envOf(map[string]string{identitywire.TicketEnv: bad}), false)
		if err == nil {
			t.Errorf("the ticket %q was accepted (%+v)", bad, be)
			continue
		}
		if !be.MalformedEnv {
			t.Errorf("the ticket %q: MalformedEnv = false, so the run would read no ticket and look for an object", bad)
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the ticket %q reaches the error text: %v", bad, err)
		}
	}
}

// TestRunnerWithATicketAndNoBackendRefuses is the ticket's half of M2's
// refusal (the marker's is TestRunnerWithTheMarkerAndNoBackendRefuses): a job
// whose launcher asked an issuer for this run's identity -- which it does only
// when the project has a shared budget or a published policy -- and whose
// environment carries no database to read it in. The run stops instead of going
// on with the environment ceiling, no session and no kill switch.
//
// The two mechanisms answer M2 through one predicate (Backend.Issued), and that
// is exactly what this test holds: a run that read the ticket as "nothing was
// provisioned here" would find no backend, call this project's having published
// nothing, and run on the ceiling the policy was published to replace.
//
// The run makes no claim on the way to that refusal, and that is an
// observation of the placement rather than an incidental one: an identity is
// claimed after the ceiling is known, so a run that asked the service for one
// before knowing whether this installation has a budget would have taken it to
// spend where nothing accounts for it.
//
// Mutation (verified, run and restored): make Backend.Issued answer
// b.TokenMarked alone -- the run goes on, and both this test and
// TestRunnerWithATicketAndNoBackendRefusesBeforeTheClone fail: this one on the
// stage it reached (there is no refusal and no bootstrap halt at all), that one
// on the git credential it handed out on the way to the clone.
func TestRunnerWithATicketAndNoBackendRefuses(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "off", "")
	withBucket(g.harness)
	g.deps.Backend = runner.Backend{Ticket: ticketFixture}
	rec, err := g.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a claimed run with no backend in its job must stop: rec = %+v", rec)
	}
	for _, want := range []string{identitywire.TicketEnv, runner.RTDBURLEnv, "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	// The refusal is M2's, met where the identity was taken, and not the
	// claim's own: a run that got as far as the service would have a sentence
	// about the claim and about the service.
	if !strings.Contains(err.Error(), "carries no budget backend") {
		t.Errorf("the refusal is not the missing backend's: %v", err)
	}
	if len(g.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("the run went on: calls = %d, rec = %+v", len(g.agent.calls), rec)
	}
	if got := len(claimCalls(t, g.fake)); got != 0 {
		t.Errorf("the run claimed its identity %d times with no backend to be accounted in, want none: an identity claimed there would carry no session, no cap and no kill switch", got)
	}
}

// TestRunnerWithATicketAndNoBackendRefusesBeforeTheClone is the ticket's half of
// the same regression, met at the policy read: the refusal has to come before
// admissionCheck and before the provider is opened. Stopping later is the
// fail-open direction -- the policy read answered "no policy", so the
// allow-list was never consulted, a git credential was handed out and the
// repository was cloned on a ceiling nobody had published.
//
// Mutation (verified, run and restored): make Backend.Issued answer
// b.TokenMarked alone -- this test fails on the credential count ("N git
// credential requests were made before the refusal") and on nothing else.
func TestRunnerWithATicketAndNoBackendRefusesBeforeTheClone(t *testing.T) {
	b := admissionRun(t, "github", "acme/app", "off", "", "")
	b.deps.Backend = runner.Backend{Ticket: ticketFixture}
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a claimed run with no backend in its job must stop: rec = %+v", rec)
	}
	for _, want := range []string{identitywire.TicketEnv, runner.RTDBURLEnv, "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if b.auths == nil {
		t.Fatal("the fixture is not counting git credential requests")
	}
	if *b.auths != 0 {
		t.Errorf("%d git credential requests were made before the refusal: the run read its job's ticket as nothing having been provisioned, skipped admission and cloned", *b.auths)
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("a stage ran or an outcome was written: calls = %d, rec = %+v", len(b.agent.calls), rec)
	}
	if got := len(claimCalls(t, b.fake)); got != 0 {
		t.Errorf("the run claimed its identity %d times before the refusal, want none: the claim is taken after the ceiling is known", got)
	}
}

// TestRunnerHaltsWhenTheClaimURLIsNotThisRunToSend: the job's address for the
// credentials service is http on a host that is not this machine, and the claim
// carries the job's own Google ID token, the ticket and the nonce, so it would
// travel in cleartext. A slip is given up over this and the run goes on without
// one; a claim is not optional -- a run with a ticket holds no seal key -- so
// the run halts (D143) rather than presenting them.
//
// Mutation (verified, run and restored): drop the checkSlipServiceURL call from
// claimBudgetIdentity -- this test fails on the halt's detail (the run then
// spends the retry trying to reach the host and halts saying it could not be
// reached) and on nothing else.
func TestRunnerHaltsWhenTheClaimURLIsNotThisRunToSend(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	// A claim this run must never make: answered a success, so a run that made
	// one would go on and look like a run that claimed properly.
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return claimAnswer(t, b.mintToken(repoSlug, runID, time.Now()))
	})
	claimed(t, b)
	b.deps.Env = append(filterEnv(b.deps.Env, runner.CredentialsServiceURLEnv),
		runner.CredentialsServiceURLEnv+"=http://credentials.example.invalid:8443")

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted {
		t.Fatalf("the run did not halt on a URL it will not present its identity to: %+v", rec)
	}
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the halt is %+v, want %s", rec.Halt, runstore.HaltBudgetUnavailable)
	}
	if !strings.Contains(rec.Halt.Detail, "not https") {
		t.Errorf("the halt's detail does not say why the claim was not made: %q", rec.Halt.Detail)
	}
	if !strings.Contains(rec.Halt.Detail, "fugaro run") {
		t.Errorf("the halt's detail names no fix: %q", rec.Halt.Detail)
	}
	if got := len(claimCalls(t, b.fake)); got != 0 {
		t.Errorf("the claim was sent %d times to a URL this run refuses, want none: the token, the ticket and the nonce would be in cleartext", got)
	}
}

// TestRunnerHaltsWhenTheJobNamesNoCredentialsService: the execution carries a
// ticket -- so the installation has an issuer, and this job cannot reach it --
// and nothing of the launch can be spent anywhere else. The run halts rather
// than going on with no identity at all.
//
// Mutation (verified, run and restored): make the missing-URL arm return the
// run's usual path (nil, nil) instead of halting -- this test fails: the run
// goes on with an empty identity, and what reaches it first is the budget
// backend refusing "budget token: invalid: not a JWT" as an error, not a halt.
// A run that got that far has already been admitted with no identity at all.
func TestRunnerHaltsWhenTheJobNamesNoCredentialsService(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return claimAnswer(t, b.mintToken(repoSlug, runID, time.Now()))
	})
	claimed(t, b)
	// The job of an installation whose service address landed after this job
	// was applied (U4): the ticket is on the execution and there is nowhere to
	// present it.
	b.deps.Env = filterEnv(b.deps.Env, runner.CredentialsServiceURLEnv)

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted {
		t.Fatalf("the run did not halt with no credentials service to claim from: %+v", rec)
	}
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the halt is %+v, want %s", rec.Halt, runstore.HaltBudgetUnavailable)
	}
	for _, want := range []string{identitywire.TicketEnv, runner.CredentialsServiceURLEnv, "fugaro update"} {
		if !strings.Contains(rec.Halt.Detail, want) {
			t.Errorf("the halt's detail does not name %q: %q", want, rec.Halt.Detail)
		}
	}
	if got := len(claimCalls(t, b.fake)); got != 0 {
		t.Errorf("the claim was sent %d times with no service address in the job, want none", got)
	}
}

// mintClaimed is slug/run's custom token minted with the claims a claim answer
// carries, at at: the signer's own path with a set of the test's choosing, which
// is how a test drives an identity the service signed rather than the fixture's
// default one.
func mintClaimed(t *testing.T, b *bk, c token.Claims, at time.Time) (string, error) {
	t.Helper()
	signer, err := token.NewIAMSigner(bkSignerEmail, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.launcher"}), token.WithIAMEndpoint(b.iam.URL))
	if err != nil {
		t.Fatal(err)
	}
	return token.MintAt(context.Background(), signer, c, at)
}

// claimedClaims is the claim set of a run the service signed an identity for
// (RS7): the fixture's own run and project, the branch a coding run pushes, and
// the three ingredients the launcher asked for — the workflow it implements,
// whether it codes or reviews, and the job it landed on.
func claimedClaims(workflow string) token.Claims {
	return token.Claims{
		Slug: repoSlug, Run: runID, FX: token.ExpiryFX(time.Now(), 3*time.Hour), FP: "aurora", RB: bkRB,
		Branch: "fugaro/" + runID, Workflow: workflow, Purpose: token.PurposeCode, ProfileJob: "fugaro-p-standard-go",
	}
}

// TestTicketCarriesTheRunScopeIngredients: the three ingredients the run-scope
// contract reads off a run's identity (RS7, F26) travel from the launcher's ask
// to the claims the service signs and back onto the run, each under the name
// C-RS gives it — a field that does not marshal does not travel, and a claim
// set that lost one is an identity the service can serve nothing under.
//
// The runner's half of it is that the run ADOPTS the identity: a run on a token
// carrying the workflow it implements and the job it landed on claims, runs and
// finishes, so what the run reads back off the token is what the launcher asked
// for and not a claim set this build would refuse.
func TestTicketCarriesTheRunScopeIngredients(t *testing.T) {
	// The ask's own wire shape: the names the two sides read the ingredients
	// under, spelled once (contract-run-scope.md's table).
	ask := identitywire.TicketRequest{Workflow: "app", Purpose: identitywire.PurposeCode, ProfileJob: "fugaro-p-standard-go"}
	body, err := json.Marshal(ask)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"workflow": "app", "purpose": "code", "profile_job": "fugaro-p-standard-go"} {
		if got, ok := wire[name].(string); !ok || got != want {
			t.Errorf("the ask carries %v under %q, want %q: it is the name C-RS reads these under on both sides", wire[name], name, want)
		}
	}
	var back identitywire.TicketRequest
	if err := json.Unmarshal(body, &back); err != nil {
		t.Fatal(err)
	}
	if back.Workflow != ask.Workflow || back.Purpose != ask.Purpose || back.ProfileJob != ask.ProfileJob {
		t.Errorf("the ask does not survive its own wire: %+v, want %+v", back, ask)
	}

	// The run's own half: the identity the claim answers carries them, and the
	// run reads them back (token.ClaimsOf, the reader holdClaimedIdentity uses)
	// and runs on it.
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatalf("the signer refused this run's own identity: %v", err)
	}
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return claimAnswer(t, custom)
	})
	claimed(t, b)
	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a run on an identity carrying its own workflow and its profile job must finish on it: rec = %+v, err = %v", rec, err)
	}
	got, err := token.ClaimsOf(custom)
	if err != nil {
		t.Fatalf("the token the claim answered is not readable as this run's identity: %v", err)
	}
	if got.Workflow != "app" || got.Purpose != token.PurposeCode || got.ProfileJob != "fugaro-p-standard-go" {
		t.Errorf("the claims read back as %q/%q/%q, want the workflow, the purpose and the profile job the launcher asked for", got.Workflow, got.Purpose, got.ProfileJob)
	}
}

// TestReadOnlyLauncherRefusedCode: a launcher that holds read access only —
// one whose launch names no branch, which a review, an artifact and an evaluate
// launch alike do — is refused the code purpose, and it is refused where the
// claims are signed: the credentials service applies the signer's own rules at
// the ticket route (signableClaims), before the launch is told its run exists,
// and the mint refuses the same set (token.Claims.ValidateAt), so an ask that
// slipped past the route cannot be signed inside the run either.
//
// The other direction is the point: the read-only purpose IS signed for such a
// launcher, and the code purpose IS signed for a launcher that names the branch
// it pushes. A rule that refused the code purpose outright would stop every
// coding run.
func TestReadOnlyLauncherRefusedCode(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	readOnly := func(purpose string) token.Claims {
		c := claimedClaims("app")
		c.Branch, c.Purpose = "", purpose
		return c
	}
	if _, err := mintClaimed(t, b, readOnly(token.PurposeCode), time.Now()); err == nil {
		t.Error("the signer minted a coding identity for a launch that names no branch: a launcher with read access only may not be handed the write set a coding run is answered with (F6)")
	}
	if _, err := mintClaimed(t, b, readOnly(token.PurposeReview), time.Now()); err != nil {
		t.Errorf("the signer refused the read-only purpose to a launch that pushes nothing: %v", err)
	}
	if _, err := mintClaimed(t, b, readOnly("deploy"), time.Now()); err == nil {
		t.Error("the signer minted an identity naming a purpose no run has: a run codes or it reviews, and a reader must not guess which set a third one meant")
	}
	if _, err := mintClaimed(t, b, claimedClaims("app"), time.Now()); err != nil {
		t.Errorf("the signer refused the code purpose to a launch that names the branch it pushes: %v", err)
	}
	// A launch of an earlier release names none of the three, and the mint is
	// the one both the route and the launcher's own local mint go through: a set
	// that carries no purpose at all is signed as it always was.
	older := claimedClaims("")
	older.Workflow, older.ProfileJob = "", ""
	if _, err := mintClaimed(t, b, older, time.Now()); err != nil {
		t.Errorf("the signer refused an identity minted the way every earlier release minted its own: %v", err)
	}
}

// TestRunnerHaltsOnAnIdentityForAnotherWorkflow: the workflow claim decides
// which of the repository's declared workflow secrets a run may fetch, so an
// identity that implements another workflow than the run's own task names is
// not this run's identity — and the run reads that off the token before it
// exchanges it, rather than running on an identity that would fetch the secrets
// of a workflow it is not.
//
// Mutation (verified, run and restored): drop the workflow comparison in
// holdClaimedIdentity — this test fails: the run finishes on an identity signed
// for another workflow.
func TestRunnerHaltsOnAnIdentityForAnotherWorkflow(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		other, err := mintClaimed(t, b, claimedClaims("another"), time.Now())
		if err != nil {
			t.Fatalf("the signer refused the fixture's own identity: %v", err)
		}
		return claimAnswer(t, other)
	})
	claimed(t, b)

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted {
		t.Fatalf("the run did not halt on an identity signed for another workflow: %+v", rec)
	}
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the halt is %+v, want %s", rec.Halt, runstore.HaltBudgetUnavailable)
	}
	for _, want := range []string{"workflow", "secrets", "fugaro update"} {
		if !strings.Contains(rec.Halt.Detail, want) {
			t.Errorf("the halt's detail does not name %q: %q", want, rec.Halt.Detail)
		}
	}
	// The identity is not this run's, so no session was opened on it and the
	// stages never ran: the claim was made once and the run stopped there.
	if got := len(claimCalls(t, b.fake)); got != 1 {
		t.Errorf("the claim was sent %d times, want the run's one", got)
	}
}

// TestHoldingAnIdentityBeforeTheTaskIsRead: OpenRunBucket claims the run's
// identity before it has read the task, so the run holds no spec; a token that
// names a workflow must be held without a nil dereference.
//
// Mutation (verified, run and restored): drop the `r.spec != nil` guard in
// holdClaimedIdentity — this test panics.
func TestHoldingAnIdentityBeforeTheTaskIsRead(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("feature"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.HoldClaimedIdentityNoSpec(custom); err != nil {
		t.Fatalf("an identity naming a workflow was refused before the task was read: %v", err)
	}
}

// TestRunHoldsTheIdentityOpenRunBucketClaimed: the process claims the ticket
// once, in OpenRunBucket, and the run it then starts holds that identity. A
// second claim of the same ticket is refused (R5) and the run would halt on its
// own first claim, which is what a 0.32.0 job did on every launch.
func TestRunHoldsTheIdentityOpenRunBucketClaimed(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	answerClaim(t, b, func(n int, _ http.Header, _ []byte) anthropicfake.Reply {
		if n > 1 {
			body, _ := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ticket was already claimed"})
			return anthropicfake.Reply{Status: http.StatusForbidden, Header: jsonHeader(), Body: string(body)}
		}
		return claimAnswer(t, custom)
	})
	claimed(t, b)
	b.deps.ClaimedToken = custom

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a run that holds the identity its process claimed must finish on it: rec = %+v, err = %v", rec, err)
	}
	if got := len(claimCalls(t, b.fake)); got != 0 {
		t.Errorf("the run claimed the ticket %d times after its process had claimed it, want none: a ticket is claimed once (R5)", got)
	}
}

// TestRunHoldsAClaimedIdentityToItsTask: the identity the process claimed
// before the task was read is held to the task once it is read, so one signed
// for another workflow is refused with no second claim made.
func TestRunHoldsAClaimedIdentityToItsTask(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	other, err := mintClaimed(t, b, claimedClaims("another"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	claimed(t, b)
	b.deps.ClaimedToken = other

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the run did not halt on a held identity signed for another workflow: %+v", rec)
	}
	if got := len(claimCalls(t, b.fake)); got != 0 {
		t.Errorf("the claim was sent %d times, want none", got)
	}
}

// TestAReexecdRunClaimsWithTheNonceItsProcessDrew: the process that claims in
// OpenRunBucket may re-exec into the launcher's release (upgradeToStamp), and
// the new process claims again. A fresh nonce is a second claimant and the
// service refuses it as already claimed (R5); the same nonce is the claim's
// own retry (R2). So the nonce travels in the environment across the exec.
func TestAReexecdRunClaimsWithTheNonceItsProcessDrew(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply { return claimAnswer(t, custom) })
	claimed(t, b)
	drawn := strings.Repeat("n", 43)
	b.deps.Env = append(b.deps.Env, runner.ClaimNonceEnv+"="+drawn)

	if _, err := b.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	calls := claimCalls(t, b.fake)
	if len(calls) == 0 {
		t.Fatal("the run made no claim")
	}
	var req identitywire.ClaimRequest
	if err := json.Unmarshal(calls[0].body, &req); err != nil {
		t.Fatal(err)
	}
	if req.Nonce != drawn {
		t.Errorf("the claim carries a fresh nonce, want the one the pre-exec process drew: the service reads another nonce as a second claimant")
	}
}

// TestReexecRunReusesTheClaimNonce: a process an upgrade re-exec'd into claims
// the ticket again with the nonce the process before it drew, and the service
// answers the same identity -- its own retry (R2) and not a second claim. The
// run then completes on it, so the sequence the re-exec runs twice ends with
// one identity and one finished run.
func TestReexecRunReusesTheClaimNonce(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	shared := strings.Repeat("n", 43)
	answerClaim(t, b, func(_ int, _ http.Header, body []byte) anthropicfake.Reply {
		var req identitywire.ClaimRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		if req.Nonce != shared {
			// A nonce other than the one the pre-exec process drew is a second
			// claimant and the service refuses it (R5); the shared nonce is the
			// same claim retried and is answered.
			refused, _ := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ticket was already claimed"})
			return anthropicfake.Reply{Status: http.StatusConflict, Header: jsonHeader(), Body: string(refused)}
		}
		return claimAnswer(t, custom)
	})
	claimed(t, b)
	b.deps.UpgradedDir = "/installed"
	b.deps.Env = append(b.deps.Env, selfupgrade.EnvDir+"=/installed", runner.ClaimNonceEnv+"="+shared)

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a re-exec'd run that reuses the claim's nonce must finish on it: rec = %+v, err = %v", rec, err)
	}
	calls := claimCalls(t, b.fake)
	if len(calls) != 1 {
		t.Fatalf("the claim was sent %d times, want the run's one", len(calls))
	}
	var req identitywire.ClaimRequest
	if err := json.Unmarshal(calls[0].body, &req); err != nil {
		t.Fatal(err)
	}
	if req.Nonce != shared {
		t.Errorf("the claim presents the nonce %q, want the pre-exec process's %q: a fresh one is a second claim (R5)", req.Nonce, shared)
	}
	// One run, one record: the re-exec's two executions of this sequence do not
	// write the run down twice, and the run's budget opens once (the run would
	// halt, not succeed, on a second session or a lost claim).
	if _, err := b.store.ReadRecord(context.Background()); err != nil {
		t.Fatalf("the finished run wrote no record: %v", err)
	}
}

// TestReexecWithoutTheClaimNonceNamesTheFix: the process an upgrade re-exec'd
// into has no nonce to reuse because the image's runner predates it, so its own
// pre-exec claim is why the service refuses. The halt names that step and the
// fix -- `fugaro update`, which rebuilds the image -- and never the generic
// "start a new run", which would halt the same way on the same image.
func TestReexecWithoutTheClaimNonceNamesTheFix(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	body, err := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ticket was already claimed"})
	if err != nil {
		t.Fatal(err)
	}
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusConflict, Header: jsonHeader(), Body: string(body)}
	})
	claimed(t, b)
	// The marker of a process the upgrade re-exec'd into, with no ClaimNonceEnv:
	// the pre-exec runner did not carry the nonce across the exec.
	b.deps.UpgradedDir = "/installed"
	b.deps.Env = append(b.deps.Env, selfupgrade.EnvDir+"=/installed")

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatalf("a halt is an outcome and not an error: %v", err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("the run did not halt on the claim its pre-exec process made: %+v", rec)
	}
	detail := rec.Halt.Detail
	for _, want := range []string{"ticket", "upgrad", "fugaro update", "rebuilds the run's image"} {
		if !strings.Contains(detail, want) {
			t.Errorf("the halt does not name %q: %q", want, detail)
		}
	}
	if strings.Contains(detail, "Start a new run") {
		t.Errorf("the halt falls back to the generic fix a second run onto the same image would hit: %q", detail)
	}
}

// TestReexecHoldsItsPreclaimedIdentity: the identity the pre-exec process
// claimed travels the upgrade as Deps.ClaimedToken, so the re-exec'd run holds
// it and claims nothing again -- the claim, the budget session and the record
// are each written once however many times the upgrade re-runs the sequence.
func TestReexecHoldsItsPreclaimedIdentity(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	claimed(t, b)
	b.deps.ClaimedToken = custom
	b.deps.UpgradedDir = "/installed"
	b.deps.Env = append(b.deps.Env, selfupgrade.EnvDir+"=/installed")
	// Any claim at all is refused, so a run that succeeds proves it made none.
	body, err := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ticket was already claimed"})
	if err != nil {
		t.Fatal(err)
	}
	answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return anthropicfake.Reply{Status: http.StatusConflict, Header: jsonHeader(), Body: string(body)}
	})

	rec, err := b.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a re-exec'd run holding the identity its process claimed must finish on it: rec = %+v, err = %v", rec, err)
	}
	if got := b.claimCount(); got != 0 {
		t.Errorf("the re-exec'd run claimed the ticket %d times, want none: it holds the identity the process before it claimed (R5)", got)
	}
}

// bucketConfigFor is the launch state OpenRunBucket opens a run's bucket with,
// as exec.go builds it: the fixture's job environment and budget backend, a
// bucket of this test's own, and upgradedDir when this process is one an
// upgrade re-exec'd into. The claim route answers from the fake's own Func, so
// the test scripts it before calling this.
func bucketConfigFor(t *testing.T, b *bk, upgradedDir string) runner.RunBucketConfig {
	t.Helper()
	return runner.RunBucketConfig{
		URL: "file://" + t.TempDir(), Slug: repoSlug, RunID: runID,
		Backend: b.deps.Backend, Env: append([]string{}, b.deps.Env...),
		Execution: b.deps.Execution, Log: b.deps.Log, UpgradedDir: upgradedDir,
	}
}

// answerClaimAndNoStorage makes the fixture's upstream answer the claim route
// with answer (n is the claim's number, 1 for the first) and the storage route
// as absent (404). The absent route is what a rig's directory bucket is opened
// past: OpenRunBucket reads it as a service that serves no storage route and
// opens the bucket on the job's own credentials (C-RS).
func answerClaimAndNoStorage(t *testing.T, b *bk, answer func(n int, header http.Header, body []byte) anthropicfake.Reply) {
	t.Helper()
	model := b.fake.Func
	if model == nil {
		t.Fatal("the fixture's upstream answers no calls: a cascade run's own route through the service is what these tests read")
	}
	var mu sync.Mutex
	n := 0
	b.fake.Func = func(r *http.Request, body []byte) anthropicfake.Reply {
		switch r.URL.Path {
		case identitywire.ClaimPath:
			mu.Lock()
			n++
			this := n
			mu.Unlock()
			return answer(this, r.Header, body)
		case credsvc.StorageTokenPath:
			return anthropicfake.Reply{Status: http.StatusNotFound, Body: "this stand-in serves no storage route"}
		}
		return model(r, body)
	}
}

// storageAsks is how many times the fixture's upstream was asked for a storage
// token: the ask the re-exec's two processes each make, if the step is
// duplicated at all.
func storageAsks(b *bk) int {
	n := 0
	for _, r := range b.fake.Seen() {
		if r.URL.Path == credsvc.StorageTokenPath {
			n++
		}
	}
	return n
}

// TestOpenRunBucketReclaimsWithTheNonceThePreExecProcessDrew: the start of a
// run the upgrade re-execs is OpenRunBucket, run twice -- once in the process
// before the exec, once in the one after it. The claim those two share is the
// same claim both times: the nonce the first drew travels in the environment
// (ClaimNonceEnv) and the service answers the second with the same identity
// (R2). A fresh nonce is a second claimant, which the service refuses (R5) --
// the halt this whole sequence exists to avoid.
func TestOpenRunBucketReclaimsWithTheNonceThePreExecProcessDrew(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	nonces := map[string]int{}
	answerClaimAndNoStorage(t, b, func(_ int, _ http.Header, body []byte) anthropicfake.Reply {
		var req identitywire.ClaimRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		nonces[req.Nonce]++
		mu.Unlock()
		return claimAnswer(t, custom)
	})
	ctx := context.Background()

	pre := bucketConfigFor(t, b, "")
	var nonce string
	pre.Nonce = &nonce
	preBucket, preToken, err := runner.OpenRunBucket(ctx, pre)
	if err != nil {
		t.Fatalf("the pre-exec process could not open the run's bucket: %v", err)
	}
	preBucket.Close()
	if nonce == "" {
		t.Fatal("the pre-exec process drew no nonce to hand the process it re-execs into")
	}

	// The process the upgrade re-execs into: the same job, the marker of the
	// install, and the nonce the process before it handed across the exec.
	post := bucketConfigFor(t, b, "/installed")
	post.Env = append(post.Env, runner.ClaimNonceEnv+"="+nonce)
	postBucket, postToken, err := runner.OpenRunBucket(ctx, post)
	if err != nil {
		t.Fatalf("the re-exec'd process could not reopen the run's bucket on the same claim: %v", err)
	}
	defer postBucket.Close()

	if preToken == "" || preToken != postToken {
		t.Fatalf("the two processes hold %q and %q: the re-exec'd process takes the identity the first claimed, not a second one", preToken, postToken)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(nonces) != 1 || nonces[nonce] != 2 {
		t.Fatalf("the service read the nonces %v, want the one the pre-exec process drew, twice (R2)", nonces)
	}
	// Opening a bucket writes no record: the record, the budget session and its
	// lease belong to the process after the exec, so the steps that do NOT run
	// twice have nothing written here yet.
	if _, rerr := runstore.Open(postBucket.Bucket, repoSlug, runID).ReadRecord(ctx); rerr == nil {
		t.Error("opening the bucket wrote the run's record: the record is the post-exec process's, and nothing before the exec writes one")
	}
}

// TestOpenRunBucketRerunsTheExchangeAndStorageAskSafely: the other two steps
// both of the re-exec's processes run -- the exchange of the custom token for
// the run's Firebase identity, and the ask for the storage token -- hold no
// one-time resource, so the second execution is a second token for the same
// identity and nothing is spent twice. Both asks are counted at their own
// stand-in: the identity toolkit's exchanges, and the upstream's storage route.
func TestOpenRunBucketRerunsTheExchangeAndStorageAskSafely(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	answerClaimAndNoStorage(t, b, func(int, http.Header, []byte) anthropicfake.Reply {
		return claimAnswer(t, custom)
	})
	ctx := context.Background()

	pre := bucketConfigFor(t, b, "")
	var nonce string
	pre.Nonce = &nonce
	preBucket, _, err := runner.OpenRunBucket(ctx, pre)
	if err != nil {
		t.Fatalf("the pre-exec process could not open the run's bucket: %v", err)
	}
	preBucket.Close()
	if got := b.itk.Exchanges(); got != 1 {
		t.Fatalf("the pre-exec process exchanged the identity %d times, want its one", got)
	}

	post := bucketConfigFor(t, b, "/installed")
	post.Env = append(post.Env, runner.ClaimNonceEnv+"="+nonce)
	postBucket, _, err := runner.OpenRunBucket(ctx, post)
	if err != nil {
		t.Fatalf("the re-exec'd process could not open the run's bucket: %v", err)
	}
	defer postBucket.Close()
	if got := b.itk.Exchanges(); got != 2 {
		t.Errorf("the re-exec'd process exchanged the identity %d times, want a second: the exchange is repeatable and the process holds no session of the first", got)
	}
	if got := storageAsks(b); got != 2 {
		t.Errorf("the storage token was asked for %d times, want once per process: the ask is repeatable and holds no one-time resource", got)
	}
}

// TestOpenRunBucketAfterTheReexecNamesTheImage: an image whose runner predates
// the claim nonce claims the run's ticket before it upgrades and can hand
// nothing across the exec, so the re-exec'd process's own claim is refused as
// already claimed (identity_refused). The halt names the step and the fix that
// works -- fugaro update, which rebuilds the run's image -- and never the
// generic "start a new run", which halts the same way on the same image.
//
// Mutation (verified, run and restored): gate claimLostToPreExec on
// r.d.UpgradedDir left unset by OpenRunBucket -- this test fails, and the halt
// reads "Start a new run".
func TestOpenRunBucketAfterTheReexecNamesTheImage(t *testing.T) {
	reexecNamesTheImage(t, identitywire.RefusalIdentityRefused)
}

// TestClaimRecordTakenKeepsThePreExecDiagnosis: the service answers the taken
// ticket with its own code, and the pre-exec diagnosis reads it as it read the
// generic one.
func TestClaimRecordTakenKeepsThePreExecDiagnosis(t *testing.T) {
	reexecNamesTheImage(t, identitywire.RefusalRecordTaken)
}

func reexecNamesTheImage(t *testing.T, code string) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	refused, err := json.Marshal(credsvc.WireError{Error: code, Message: "the ticket was already claimed"})
	if err != nil {
		t.Fatal(err)
	}
	answerClaimAndNoStorage(t, b, func(n int, _ http.Header, _ []byte) anthropicfake.Reply {
		if n > 1 {
			return anthropicfake.Reply{Status: http.StatusConflict, Header: jsonHeader(), Body: string(refused)}
		}
		return claimAnswer(t, custom)
	})
	ctx := context.Background()

	pre := bucketConfigFor(t, b, "")
	var nonce string
	pre.Nonce = &nonce
	preBucket, _, err := runner.OpenRunBucket(ctx, pre)
	if err != nil {
		t.Fatalf("the pre-exec process's claim was refused, so the test proves nothing: %v", err)
	}
	preBucket.Close()

	// The re-exec'd process: the install marker is set and the environment
	// carries no nonce -- the image's runner had none to hand across.
	post := bucketConfigFor(t, b, "/installed")
	if _, _, err := runner.OpenRunBucket(ctx, post); err == nil {
		t.Fatal("the re-exec'd process advanced on a claim the service refused")
	} else {
		msg := err.Error()
		for _, want := range []string{"image's runner", "fugaro update", "rebuilds the run's image"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the refusal does not name %q: %q", want, msg)
			}
		}
		if strings.Contains(msg, "Start a new run") {
			t.Errorf("the refusal falls back to the fix a second run onto the same image would hit: %q", msg)
		}
	}
}

// TestOpenRunBucketAfterTheReexecNamesALostRace: a re-exec'd process that DID
// carry the pre-exec process's nonce and is still refused is an ordinary lost
// race -- someone claimed the ticket first -- and must read as one (Start a new
// run), never as the old-image halt whose fix (fugaro update) would not help.
// The marker alone is not the shape: the marker with no nonce is the image
// (TestOpenRunBucketAfterTheReexecNamesTheImage); the marker with a nonce is
// this.
//
// Mutation (verified, run and restored): drop the nonce half of
// claimLostToPreExec (return r.d.UpgradedDir != "") -- this test fails, and the
// lost race reads "image's runner" and sends the owner to fugaro update.
func TestOpenRunBucketAfterTheReexecNamesALostRace(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	refused, err := json.Marshal(credsvc.WireError{Error: identitywire.RefusalIdentityRefused, Message: "the ticket was already claimed"})
	if err != nil {
		t.Fatal(err)
	}
	answerClaimAndNoStorage(t, b, func(n int, _ http.Header, _ []byte) anthropicfake.Reply {
		if n > 1 {
			return anthropicfake.Reply{Status: http.StatusConflict, Header: jsonHeader(), Body: string(refused)}
		}
		return claimAnswer(t, custom)
	})
	ctx := context.Background()

	pre := bucketConfigFor(t, b, "")
	var nonce string
	pre.Nonce = &nonce
	preBucket, _, err := runner.OpenRunBucket(ctx, pre)
	if err != nil {
		t.Fatalf("the pre-exec process's claim was refused, so the test proves nothing: %v", err)
	}
	preBucket.Close()

	// The re-exec'd process: the install marker is set AND the nonce the process
	// before it drew travelled across -- a run that upgraded, not an image that
	// predates the nonce.
	post := bucketConfigFor(t, b, "/installed")
	post.Env = append(post.Env, runner.ClaimNonceEnv+"="+nonce)
	if _, _, err := runner.OpenRunBucket(ctx, post); err == nil {
		t.Fatal("the re-exec'd process advanced on a claim the service refused")
	} else {
		msg := err.Error()
		for _, want := range []string{"identity_refused", "Start a new run"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the lost race does not read as one (%q missing): %q", want, msg)
			}
		}
		if strings.Contains(msg, "image's runner") {
			t.Errorf("a re-exec'd run that carried its nonce is an ordinary lost race, not the old-image halt: %q", msg)
		}
	}
}
