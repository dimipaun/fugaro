package credsvc

// probe.go is C1.12: the probe.
//
// A credential that was backed off — a usage limit that reported no reset time
// — is not usable again by waiting. Its wait only says when the question may be
// asked, and the question is whether the credential works at all (C1.9's
// NeedsProbe): a token whose quota is gone and a token that was revoked look
// exactly alike when the upstream reports no reset. So before real work is
// routed to such a credential again, this file makes the minimal call that asks
// the question, and writes what the answer means: a success clears the mark
// (unless D142's first control holds the token for the rest of the window its
// exhaustion opened, which ProbeSucceeded decides), a failure doubles the wait
// to its cap, and a 401 is D139's broken mark, which only an operator clears
// (C1.21).
//
// The probe is called from the selection path and from nowhere else: it is due
// exactly when a selection answers that the earliest candidate is backed off
// with its wait passed (creds.ExhaustedUntil.Probe), which is the moment a run
// is about to be told to wait and might instead be served. Nothing here
// selects: after a probe the loop in forward selects again, and the state the
// probe just wrote is what the next selection reads.
//
// Four rules shape everything below.
//
//   - A probe runs only where the state says one is due: a backed-off mark
//     whose own wait has passed (Mark.NeedsProbe). Never on a broken credential
//     — a probe is not what clears a 401 — and never on an exhausted one, whose
//     reset is a time rather than a question. The credentials it can be run on
//     are the ones this call was offered AND the ones the policy admits: the
//     candidate list carries every credential in the bundle, and it is
//     creds.Select's tiers() that keeps the paid tier out of the cascade — a
//     probe decides for itself and so has to ask the same question
//     (probeCandidates). A probe that did not would spend the project's money
//     under `oauth-only` (D152) on a credential Select would never have chosen,
//     and — worse — would clear its mark, handing the next selection a usable
//     paid key under a policy that says never. The model narrows it once more:
//     a probe sends the call's own model through the credential it asks about,
//     so a provider's key may be probed only for a model a provider may serve,
//     and the Anthropic tiers only for one it may not — the whole of D3000 read
//     both ways (creds.ProviderServes). Neither the route Check 50 gates nor a
//     route that cannot run the call is one the service makes on its own.
//   - One probe per credential at a time, and one per credential per call. The
//     prober first takes a lease under creds/, conditionally, so two instances
//     that notice the same backed-off credential at the same instant do not
//     both ask: a minimal call costs a fraction of a real one, but the answer
//     is written to a SHARED token's state, and two probers racing it would
//     double the wait twice over for one exhaustion. The per-call half is the
//     forward loop's own bound: a name this call already probed is never probed
//     again by the same call, so the loop cannot spin on a mark that keeps
//     answering "probe me".
//   - Every probe is audited (C1.13), and a probe whose line cannot be written
//     is not recorded: the line is written BEFORE the mark, and a line that
//     could not be written leaves the credential exactly as it was — backed
//     off, and still waiting. That order is D143's fail-closed rule where it
//     actually bites: the mark is the write that puts a credential back in
//     rotation, so it is the write the audit line must precede. The probe's
//     answer itself is already out of this service's hands by then (it was
//     made), so what is withheld is its EFFECT, which is the whole of what this
//     service decides.
//   - Nothing about the call reaches the probe but what the question needs: its
//     path and the model it names. The headers are this service's own, and the
//     body is built here, so a run cannot shape a credential-bearing call on a
//     shared token — a run that could set a header on the probe could make a
//     probe fail and push a donated token into a longer wait, and a run's own
//     headers are exactly the thing Check 90's allow-list exists to keep off
//     the subscription path. The model is the one exception and it is the
//     question itself: a probe asks whether the credential can serve THIS
//     run's work, and the model is what the work is.
//   - The probe is the service's, not the client's. It is detached from the
//     caller's context and bounded by the service (probeBudget and
//     probeRecordBudget, together below probeLeaseTTL): the call, the audit line
//     and the mark are facts about a credential, and a run that hangs up
//     mid-probe must not be able to discard them — a detached probe's answer is
//     still recorded, and an aborted one is not mistaken for a credential that
//     failed.
//
// Nothing here writes a credential's value anywhere: not to the client (the
// probe's answer is read for its status and closed, never relayed), not to the
// log (the lines name a credential and never carry one), and not to the state
// (a mark is a state and a time). The lease node carries the run that took it,
// which is two names.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
)

// ProbeLeases is the conditional write the probe's one-at-a-time lease needs:
// the ETag discipline the state's own writes use (creds.DB, F17), on one node
// under creds/ that is not a mark and not a run's lease.
//
// It is separate from Config.State for the reason Config.DB is separate from
// it: creds.CascadeState is a selection's state and has no delete and no raw node, so
// a lease that is not a credential's mark and not a run's placement has no
// place in it. *rtdb.Client is one, and so is creds.DB.
type ProbeLeases interface {
	GetETag(ctx context.Context, path string, out any) (etag string, found bool, err error)
	PutIfMatch(ctx context.Context, path, etag string, v any) error
}

// The probe's node and its bounds.
const (
	// pathProbes is where the one-probe-at-a-time leases live: a sibling of the
	// marks, the leases and the stickiness records, under the subtree the
	// database rules deny every run token (O1, C1.3). A probe lease is keyed by
	// the credential's name, like a mark, because the shared thing it protects
	// is a credential and not a run.
	pathProbes = "creds/probes"

	// probeLeaseTTL is how long a claim stands without being refreshed. It is
	// the bound the subscription path puts on an answer's headers
	// (gateway's oauthResponseHeaderTimeout, ten minutes), which is the longest
	// a minimal non-streaming probe of either tier should take, and it is a
	// BOUND rather than a lock, exactly as creds' lease TTL is: an instance that
	// dies mid-probe stops holding the credential's probing for at most this,
	// and an instance that probes past it may find itself probing alongside
	// another. Two minimal calls cost two minimal calls; a credential that can
	// never be probed again because a dead instance's claim never lapsed costs
	// the run every call it makes.
	probeLeaseTTL = 10 * time.Minute

	// probeBudget is how long a probe's own upstream call may take once it is
	// detached from the client, and probeRecordBudget is how long the audit line
	// and the mark that record its answer may then take.
	//
	// The two together are BELOW probeLeaseTTL, and that is the point of the
	// numbers: a probe still in flight when its own claim lapses is a probe
	// another instance may start alongside (the claim is a bound, not a lock),
	// so the whole of the work is bounded under the claim it took. Five minutes
	// is also the longest a minimal, non-streaming probe is worth waiting for —
	// the subscription path's own header bound is ten
	// (oauthResponseHeaderTimeout), and a credential that has not answered one
	// token in half of it is not going to answer the run's work either — and the
	// recording gets a minute of its own rather than whatever the call left,
	// because a probe that used its whole budget must still be able to write the
	// answer it took five minutes to get. Two small writes under a minute is
	// generous on purpose: the cost of running out is a real answer discarded.
	probeBudget       = 5 * time.Minute
	probeRecordBudget = time.Minute

	// probeVersion is the API version a probe asks with: the one the client's
	// SDK sends, and the one Check 90 proved Anthropic-Version mandatory with
	// (gateway/oauth.go). Check 90's only measured fact about it is that
	// dropping it fails the call, so a probe that dropped it would fail for a
	// reason that has nothing to do with the credential.
	probeVersion = "2023-06-01"

	// probeContent and probeMaxTokens are the smallest Messages request this
	// service can make: one character in, one token out. The question a probe
	// asks is whether the credential is accepted and can serve this run's work
	// — not what it answers — so the answer is thrown away and its size is the
	// only thing worth keeping small.
	probeContent   = "."
	probeMaxTokens = 1

	// maxProbeModelBytes bounds the model a probe copies out of the run's own
	// body. A model id is a short name; the run's body is the caller's, bounded
	// only by what the gateway forwards, and this service must not build an
	// upstream body out of an unbounded run of it.
	maxProbeModelBytes = 200
)

// probeLease is one credential's probe claim: which run took it, and until
// when it stands. The run is recorded so an operator reading the subtree can
// see who is probing, and because a claim with no holder is a lock rather than
// a lease — this one lapses on its own and nothing deletes it.
type probeLease struct {
	Slug  string    `json:"slug"`
	Run   string    `json:"run"`
	Until time.Time `json:"until"`
}

// probeLeasePath is one credential's probe-lease node. The name is escaped the
// one way every node under creds/ escapes one (budget.Key, creds' own seg), so
// a name and the node it names cannot disagree with the marks' spelling. A name
// that escapes to nothing is impossible: the names come from the bundle, which
// holds no empty one.
func probeLeasePath(name string) string { return pathProbes + "/" + budget.Key(name) }

// probeCall is the minimal call a probe makes, built from the run's own call
// and the credential the probe is about: the same path — the endpoint the
// credential is being asked about is the one the run is about to use — and the
// model that credential would be served with (probeModel), with this service's
// own headers and its own body.
//
// ok is false when there is no model this service will put in a probe: the call
// is not a model call this service can make, so there is nothing to ask. The
// caller then answers the run the wait it was going to be answered anyway, which
// is the fail-closed direction — a probe of "does this token work" that asked
// something else would be answering a question nobody asked.
func probeCall(cl *call, c creds.Credential) (*call, bool) {
	model, ok := probeModel(cl, c)
	if !ok {
		return nil, false
	}
	switch cl.path {
	case MessagesPath, CountTokensPath:
	default:
		// Unreachable through ServeHTTP, which serves those two paths and
		// nothing else. A refusal rather than a panic, like every other
		// unreachable branch the service answers.
		return nil, false
	}
	return &call{
		path: cl.path,
		body: probeBody(cl.path, model),
		// The caller's own tokens travel with the probe as the scrubs they are.
		// Nothing in a probe's header set carries one — the headers are this
		// file's own — and a change that ever copied one of the caller's would
		// be scrubbed by the same call the forward path makes.
		scrubs: cl.scrubs,
		header: probeHeaders(),
	}, true
}

// probeModel is the model a probe asks about, and whether there is one this
// service will put in a probe: the model the credential the probe is ABOUT
// would serve this call with.
//
// On a call the cascade serves that is the model in the body the caller sent —
// nothing rewrites it, so the body as it stands is the caller's own. On a
// chain-served call it is the spelling of the SOURCE that holds this credential
// (chainWalk.spellingOf), which is a different reading of the same call: the
// walk rewrites the call's `model` member to each source's spelling on its way
// out and leaves the served source's there (chainWalk.next), so the body as it
// stands carries the LAST source's spelling — a route ID, a Vertex date, a
// written downgrade — which is a model that source serves and this credential
// may not, or may not be asked for on the route this credential is the key of.
// The model the run named is not the answer either, for the same reason: what
// the source would carry is the spelling the table's map gives this model on
// that kind (CS3), and a probe asks whether this credential can serve the call
// it is about to be given.
//
// A credential no source of the chain holds answers no probe: the walk serves
// nothing but a source's members (chainMembers is exactly the list probeDue
// reads), so this is unreachable, and the fail-closed direction is to ask
// nothing rather than to guess a model for it.
func probeModel(cl *call, c creds.Credential) (string, bool) {
	if cl.chain != nil {
		spelling, held := cl.chain.spellingOf(c.Name)
		if !held {
			return "", false
		}
		return probeModelValue(spelling)
	}
	return callModel(cl.body)
}

// probeBody is the body a probe sends: a Messages request asking for one token,
// or — on the count-tokens path, whose API refuses every field it does not
// take — the same body without max_tokens.
//
// The model is re-marshalled rather than pasted: it came out of a JSON
// document, and a probe body is built by this service and not assembled from a
// caller's text.
func probeBody(path, model string) []byte {
	req := probeRequest{
		Model:    model,
		Messages: []probeMessage{{Role: "user", Content: probeContent}},
	}
	if path == MessagesPath {
		req.MaxTokens = probeMaxTokens
	}
	b, err := json.Marshal(req)
	if err != nil {
		// A struct of two strings and an int cannot fail to marshal. An empty
		// body rather than a panic: send would refuse it, and a service that
		// crashes on its own bug is a service that stops answering every run.
		return nil
	}
	return b
}

// probeRequest and probeMessage are the body above. Their field names are
// Anthropic's, and they are written out rather than built as a map so the probe
// body is one shape and cannot gain a field by accident.
type probeRequest struct {
	Model     string         `json:"model"`
	MaxTokens int            `json:"max_tokens,omitempty"`
	Messages  []probeMessage `json:"messages"`
}

type probeMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// probeHeaders is the header set a probe carries: the content types the API
// needs, and the one header Check 90 proved mandatory for a subscription call —
// and nothing from the call the probe stands beside. See the file's fourth rule
// for why the caller's headers are not copied: on the subscription path they
// are exactly what Check 90's allow-list refuses, and on either tier a run must
// not be able to make a probe fail.
func probeHeaders() http.Header {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	h.Set("Anthropic-Version", probeVersion)
	return h
}

// callModel is the model the run's own body names, and whether it named one
// this service will probe with.
func callModel(body []byte) (string, bool) {
	var head struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return "", false
	}
	return probeModelValue(head.Model)
}

// probeModelValue is the bound every model a probe may carry passes, whether it
// came out of the caller's body or out of the table's own spelling for a source:
// a model id is a short name, and this service must not build an upstream body
// out of an unbounded run of anything.
func probeModelValue(model string) (string, bool) {
	if model == "" || len(model) > maxProbeModelBytes {
		return "", false
	}
	return model, true
}

// probeOutcome is what one probe's answer means for the credential's mark. The
// four are Credential's own algebra (C1.9), named here so the audit status and
// the mark are read off one value instead of two switches that can disagree.
type probeOutcome int

const (
	// probeWorked: the credential served the minimal call. Probed.
	probeWorked probeOutcome = iota
	// probeRefused: a 401 — the token is dead (D139). Broken, and out until an
	// operator clears it (C1.21).
	probeRefused
	// probeLimited: a 429 — the credential is exhausted again, with whatever
	// reset the answer named and none if it named none. Exhausted, which is the
	// same wait-doubling as a failure when no reset was named, and Since moves
	// because the credential was exhausted again.
	probeLimited
	// probeUnproven: the credential did not serve the call and nothing says the
	// token is dead: a 5xx, a 403 for a model this credential may not use, a
	// 400 for a request the service built, or a connection that never reached
	// Anthropic at all. The wait doubles. It is the fail-closed direction — an
	// unproven credential is not put back in rotation — and it is the plan's
	// own rule read literally ("a failed probe doubles the wait to the 5 h
	// cap"): only an answer that says the credential WORKS is a success.
	probeUnproven
)

// classifyProbe reads one probe's answer as a mark's worth of meaning, and the
// reset the answer named — read only for probeLimited, and zero when the answer
// named none.
func classifyProbe(resp *http.Response, err error, now time.Time) (probeOutcome, time.Time) {
	if err != nil || resp == nil {
		return probeUnproven, time.Time{}
	}
	switch status := resp.StatusCode; {
	case unauthorizedStatus(status):
		return probeRefused, time.Time{}
	case usageLimitStatus(status):
		// The same reader the forward path uses, and the same rule: the latest
		// reset the answer named, or none, which is the backed-off case.
		return probeLimited, usageLimitReset(resp.Header, now)
	default:
		if status >= 200 && status < 300 {
			return probeWorked, time.Time{}
		}
		return probeUnproven, time.Time{}
	}
}

// probeDue is the probe the selection path runs when one is owed, and it
// answers whether the call should select again. It is called with the error a
// selection answered, and it does nothing at all unless that answer is a probe
// being due.
//
// probed is this call's own record of what it has already probed: a name in it
// is never probed again by the same call, which is what bounds the forward loop
// (each probe either changes the state or is not made, and a probe that changes
// nothing would otherwise be asked for again and again).
func (s *Server) probeDue(ctx context.Context, sel *creds.Selector, id Identity, cl *call, b *Bundle, cands []creds.Credential, probed map[string]bool, err error) bool {
	var until *creds.ExhaustedUntil
	if !errors.As(err, &until) || !until.Probe {
		// Nothing a probe can answer. A refusal with no time to wait for is the
		// operator's business (a broken mark, C1.21), and a real wait is a wait:
		// the credential's reset is a time, not a question.
		return false
	}
	now := s.now()
	// The marks are the CALL's scope's (R1, C1, R8) — the same state the
	// selector this probe was owed on was built over (ServeHTTP's sc.State()) —
	// which is the workspace's own database for a workspace's call and this
	// installation's for its own. A probe that read the deployment's state
	// instead would decide on marks of a database the call never touched: on a
	// workspace it would read the installation's marks, and the spend figure
	// with them, where the workspace's own live.
	marks, merr := scopeOfCall(ctx, s).State().Marks(ctx)
	if merr != nil {
		// The state could not be read, so which credential the probe is due on
		// cannot be known. The selection's own refusal (an unreadable state,
		// which it has already answered with) is what the run is told.
		return false
	}
	c, ok := firstDue(probeCandidatesFor(cl, cands, sel), marks, now, probed)
	if !ok {
		// A selection said a probe is due and the marks say none is: the state
		// moved between the two reads (another instance probed the credential,
		// which is what the answer wanted). Refusing is the fail-closed
		// direction and the run's answer is the wait it was given.
		return false
	}
	probed[c.Name] = true
	// The probe's credential is resolved the way the call's own is (DS3.3, R6):
	// the per-secret container the candidate names first, the bundle's entry for
	// it second. A probe that looked the candidate up in the bundle under its own
	// name would find nothing there for a per-secret one — no entry is named by
	// the grammar — so it would not be made at all, and the mark would stay where
	// it is: the run would be answered a wait, again and again, for a probe
	// nobody makes (waitFloor is the bound on that loop, not its cause).
	//
	// A read that FAILED is no probe, and neither is a candidate that resolves to
	// nothing: a probe is made on the value the call itself would be served by,
	// and a failed read is exactly what withholds that value (D143). Nothing is
	// served and nothing is spent — the run is answered the wait its selection
	// gave it.
	e, ok, err := s.resolveEntry(ctx, b, c)
	if err != nil || !ok {
		// Nothing resolved. Unreachable in the shape this service deploys —
		// every candidate is the bundle's or the slip's own per-secret list, and
		// each of those resolves to an entry or to a failed read — and a refusal
		// rather than a panic, as on every other path that cannot name its state.
		return false
	}
	return s.probeOne(ctx, sel, id, creds.Run{Slug: id.Slug, ID: id.Run}, c, e, cl)
}

// probeCandidatesFor is the list one call's probe may be made on, which is the
// ORDER the call goes out on: a chain-served call's is the chain's own — the
// plan's members, exactly what forward was handed — and every other call's is
// the policy's answer (probeCandidates).
//
// The difference is the policy's tier gate, and dropping it is not a widening.
// The table REPLACES the fixed tier order (R4, D3170), so a source the walk is
// willing to serve is a source a probe may ask about, and it must be: a probe is
// the only thing that clears a backed-off mark (creds.free, Mark.NeedsProbe), so
// a member the gate dropped would leave a chain whose remaining source is the
// project's paid key under `oauth-only`, or a provider's key, permanently
// unusable — the walk serves that source, its mark never clears, and every call
// of the step is answered a wait no probe ever reaches. What a probe may be made
// on is therefore the plan's own decision, taken per source when it resolved
// each one's members (planSource: the spelling the map gives the model on that
// kind, the source's own admission, a pool member's account — D3175, D3182,
// R20). It is the same decision the walk's own Serve and Judge read, and
// creds.Selector leaves the gate out for the same reason.
func probeCandidatesFor(cl *call, cands []creds.Credential, sel *creds.Selector) []creds.Credential {
	if cl.chain != nil {
		return cands
	}
	return probeCandidates(cands, sel.Settings, sel.Model, sel.Provider)
}

// probeCandidates is the candidates a probe may run on for a call the CASCADE
// serves, which is the candidates the policy admits and this call's model may be
// served by, and not the ones the bundle holds. A chain-served call does not
// come through here (probeCandidatesFor): the table's own entry is what says
// which tiers and which providers this call may go out on.
//
// The two lists are not the same, and that is the whole reason this exists: the
// bundle's candidates are every credential the caller offered, and the tier
// filter that keeps the paid key out of the cascade under `oauth-only` lives
// inside creds.Select (Settings.tiers, D152). A probe is made on a credential
// the selection did NOT hand back — it is made because none could be handed
// back — so it cannot inherit that filter and has to apply it itself. Asking
// creds' own accessor rather than restating the rule keeps the two in step:
// Fallback.Spends is what tiers() reads, and its zero value (no written
// fallback) does not spend, which is the fail-closed direction for a Settings
// this service did not build.
//
// The tier-A half is what is left when the policy does not spend, which is
// reachableOnly's rule on the probe's side: a tier-B credential is a
// possibility only under a written `fallback: auto`. The model is the other
// half, and it is the same rule the selection applies (creds.ProviderServes,
// D3000, D3007), read in both directions: a provider's key is admitted only for
// a model a provider may serve, and the Anthropic tiers only for a model it may
// not. A probe sends this call's own model through the credential it asks
// about, so a tier-C candidate probed for a CLAUDE model would make the very
// call Check 50 gates, and a shared token or the project's key probed for a
// provider's model would ask about a route that cannot run it — and would clear
// the mark that hands the next selection exactly that credential.
//
// Tier C is admitted whenever the policy admits it, which a backed-off one
// needs as much as any other: a backed-off credential waits for a probe rather
// than for its clock (creds.free, a mark that is not Available) and would
// otherwise never be used again. A call that names no model reads as a Claude
// one (Selector.Model), so the zero value probes exactly what this gate probed
// before the model was read here.
//
// The tier-C candidate is the call's OWN provider's key or none at all: a probe
// is made on the credential the call would be served by, the selection narrows
// a list of several providers' keys to the provider the call named
// (Selector.Provider), and a probe that did not narrow it the same way would
// ask a provider about a model it does not run — and clear a mark that hands
// the next selection exactly that credential.
//
// A candidate of a tier this release does not know is dropped whichever the
// policy says. Nothing selects one — a selection refuses such a tier outright
// (creds.checkCandidates) — so no mark can be due on it, and the fail-closed
// direction is the one to answer a list this service cannot read the way it
// answers every other one.
func probeCandidates(cands []creds.Credential, set creds.Settings, model, provider string) []creds.Credential {
	byProvider := creds.ProviderServes(model)
	out := make([]creds.Credential, 0, len(cands))
	for _, c := range cands {
		switch {
		case byProvider && c.Tier == creds.TierC && provider != "" && c.Provider == provider:
		case !byProvider && c.Tier == creds.TierA:
		case !byProvider && c.Tier == creds.TierB && set.Fallback.Spends():
		default:
			continue
		}
		out = append(out, c)
	}
	return out
}

// firstDue is the candidate a probe is due on: the most overdue of the ones
// whose backed-off wait has passed. It is creds' own choice, taken here rather
// than guessed at — `earliest` picks the soonest-usable candidate the same way
// — and the most overdue one is the credential a successful probe helps soonest.
//
// Ties go to the caller's order, which is the bundle's, so a call is
// deterministic about which of two equally overdue credentials it asks about
// first.
func firstDue(cands []creds.Credential, marks map[string]creds.Mark, now time.Time, probed map[string]bool) (creds.Credential, bool) {
	var out creds.Credential
	var at time.Time
	found := false
	for _, c := range cands {
		if probed[c.Name] {
			continue
		}
		m, ok := marks[c.Name]
		if !ok || !m.NeedsProbe(now) {
			continue
		}
		if !found || m.Until.Before(at) {
			out, at, found = c, m.Until, true
		}
	}
	return out, found
}

// probeCallContext is the context a probe's upstream call runs on, and
// probeRecordContext the one its audit line and its mark run on: both detached
// from the caller — a run that hangs up mid-probe must not be the reason a
// credential's question goes unanswered — and each bounded by its own budget.
//
// They are two functions rather than two inline calls so that the bound each
// phase is given is a thing a test can read off the context it gets back,
// instead of a constant it can only add up: a recording that took the call's
// budget would leave the whole of the work at probeLeaseTTL, i.e. exactly the
// point at which another instance may probe alongside this one.
func probeCallContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), probeBudget)
}

func probeRecordContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), probeRecordBudget)
}

// probeOne makes the probe on one credential, audits it and records what it
// means, answering whether the call should select again.
//
// The order is the whole of the fail-closed rule (the file's third): the call
// is made, the answer is classified, the line is written, and only then is the
// mark. A line that could not be written leaves the mark where it was — the
// credential is still backed off and the run still waits — and the service logs
// why, in a line that names the credential and never a value. The probe itself
// cannot be un-made (it is out of this service's hands by then), so what is
// withheld is its effect, which is the part this service decides.
func (s *Server) probeOne(ctx context.Context, sel *creds.Selector, id Identity, run creds.Run, c creds.Credential, e Entry, cl *call) bool {
	probe, ok := probeCall(cl, c)
	if !ok {
		return false
	}
	// A probe is a call the workspace's own credential pays for (C1.16), so it
	// takes a reservation like any other call of the run's and settles it here
	// (WS8, F10): the bracket is the probe's own, because the probe's body is
	// this service's one-token call and not the run's request, and pricing the
	// probe by the run's own request would charge the workspace a whole context
	// for a question about a credential.
	s.withMeter(ctx, probe, id)
	claimed, cerr := s.claimProbe(ctx, e.Name, run)
	if cerr != nil {
		// The lease could not be read. No probe is made: whether one is in
		// flight is exactly what could not be established, and probing without
		// knowing is what the lease is for.
		s.log.Warn("credsvc: the probe lease could not be read", "credential", e.Name, "error", cerr)
		return false
	}
	if !claimed {
		return false
	}
	// The slot is let go as soon as this probe is done with it. The claim is
	// held against a CONCURRENT probe and not against the next one, and it is
	// the only thing that must be true while the call is in flight — so holding
	// it for its whole TTL after the answer landed would refuse the next probe
	// to whoever asks first, this instance included. That is not a theoretical
	// case: an installation whose policy sets `backoff.initial` below the claim's
	// TTL (projectpolicy accepts one minute) has a credential due for its second
	// probe long before the claim written by its first one has lapsed, and a run
	// refused there is answered a wait that is already in the past — a runner
	// re-running the stage in a loop until the claim expires. Releasing it on the
	// way out, on every path, is the fix; the TTL stays what it is, which is the
	// bound on an instance that dies mid-probe and never reaches this line.
	// WithoutCancel: letting the slot go is bookkeeping about a call that was
	// already made, so a client that hung up while the probe was in flight must
	// not be the reason the next run's probe is refused.
	defer s.releaseProbe(context.WithoutCancel(ctx), e.Name, run)
	// The probe's own work is detached from the client's context, and bounded
	// (cascade.go does the same for the one mark it writes from an answer that
	// was already streamed). A run that hangs up mid-probe must not be the
	// reason a credential's question goes unanswered: the call has already been
	// made and charged, and everything below it — the answer being read, the
	// audit line, the mark — is a fact about the credential rather than about
	// the client. Left on the client's context, a disconnect turns a successful
	// probe into a discarded one whose audit line reads "exhausted": the
	// credential keeps a wait nobody asked for, twice, if the client's own
	// abandonment is counted as the credential failing.
	//
	// Two phases, two budgets: the call, then the recording. The recording gets
	// its own budget afresh rather than inheriting whatever the call left, because
	// a probe that used its whole budget must still be able to write the answer it
	// took five minutes to get. Neither budget is the other's, and neither is
	// taken from the caller: both are probeCallContext/probeRecordContext.
	callCtx, callDone := probeCallContext(ctx)
	ans, err := s.send(callCtx, probe, e)
	callDone()
	if probe.fail != nil {
		// The workspace refused the probe before it went out — no room at the
		// ceiling, no price for the model, a month that could not be written —
		// so no call was made, nothing came back to classify and no mark is
		// owed. The refusal is carried to the call the run is waiting for,
		// which answers it and audits it: one refusal is one line, and this
		// path writes none of its own.
		cl.fail = probe.fail
		return false
	}
	if ans != nil {
		// The call was made, so it is the run's to account for (C1.16): the tier
		// it was made on is recorded on the call the run is waiting for, and the
		// answer carries it (HeaderProbe). It is recorded here, where the call
		// happened, and not after the audit line below: the call is made either
		// way, and an audit line that could not be written withholds the probe's
		// EFFECT (the mark) and never the fact that a call was spent.
		cl.probed = append(cl.probed, wireTier(c.Tier))
	}
	recordCtx, recordDone := probeRecordContext(ctx)
	defer recordDone()
	reset := time.Time{}
	var outcome probeOutcome
	if ans != nil {
		// The answer is read for its status and closed: it is a probe's answer,
		// not the run's, and not one byte of it is relayed anywhere. It is not
		// scanned for a usage limit inside a stream either — a probe asks for a
		// non-streaming answer, and a stream here would be an answer to a
		// request nobody made.
		defer ans.resp.Body.Close()
		outcome, reset = classifyProbe(ans.resp, nil, s.now())
	} else {
		outcome, reset = classifyProbe(nil, err, s.now())
	}
	// The probe's own reservation settles here, at what it was charged for. A
	// probe's answer is never read for usage — it is a probe's answer and not
	// the run's — so the one-token call settles at the worst case it reserved,
	// which is what the run's own gateway settles its probes at too (C1.16).
	//
	// A settle this service cannot write is the run's refusal and not the
	// credential's business: the run is answered the workspace's own refusal
	// (cl.fail, forwarded by the call that owed the probe), no mark is written
	// and no line of this path's is — the credential stays where it was, backed
	// off, which is the fail-closed direction when the probe's result could not
	// be recorded at all.
	if fail := s.settleCall(ctx, probe, nil); fail != nil {
		cl.fail = fail
		return false
	}
	status := probeStatus(outcome)
	if aerr := s.audit.Write(recordCtx, id.Audit(AuditEvent{
		Credential: e.Name,
		Tier:       wireTier(c.Tier),
		Purpose:    PurposeProbe,
		Status:     status,
	})); aerr != nil {
		s.log.Warn("credsvc: a probe could not be audited, so its result was not recorded",
			"credential", e.Name, "tier", wireTier(c.Tier), "status", status, "error", aerr)
		return false
	}
	var werr error
	switch outcome {
	case probeWorked:
		var m creds.Mark
		m, werr = sel.Probed(recordCtx, c.Name, c.Tier)
		if werr == nil {
			// A successful probe is how a backed-off mark is CLEARED (Probed),
			// with one exception: D142's first control holds a shared token for
			// the rest of the window its exhaustion opened, and the mark comes
			// back exhausted rather than available (ProbeSucceeded). The line
			// follows what was WRITTEN and not what the probe answered — a clear
			// logged for a mark that is still held is a mark nobody investigates.
			if m.State == creds.StateAvailable {
				s.log.Info("credsvc: a credential's mark was cleared by a successful probe",
					"credential", c.Name, "repository", id.Slug, "run", id.Run,
					"stage", stageOf(cl))
			} else {
				// The answer is a 2xx — the credential works — so it carried no
				// error type of its own; the mark line records that, rather than
				// a rate_limit_error the probe never said, which is the "why" an
				// operator reads a past hold back from.
				s.logUsageMark(id, cl, c.Name, ans.resp.StatusCode, ans.resp.Header,
					usageLimitReading{limit: true, reset: m.Until, source: "window"}, errorTypeOfBody(ans.resp.Body))
			}
		}
	case probeRefused:
		_, werr = sel.Broken(recordCtx, c.Name)
	case probeLimited:
		hdr := ans.resp.Header
		_, src := usageLimitResetSource(hdr, s.now())
		if reset.IsZero() {
			src = "backoff"
		}
		_, werr = sel.Exhausted(recordCtx, c.Name, c.Tier, reset)
		if werr == nil {
			// The answer's OWN type, as the forward path reads it: the probe's
			// 429 is the answer this hold is investigated from, and a constant
			// would name a type the answer may never have carried.
			s.logUsageMark(id, cl, c.Name, ans.resp.StatusCode, hdr,
				usageLimitReading{limit: true, reset: reset, source: src}, errorTypeOfBody(ans.resp.Body))
		}
	default:
		_, werr = sel.ProbeFailed(recordCtx, c.Name, c.Tier)
	}
	if werr != nil {
		// The mark could not be written, which is the forward path's own
		// refusal (markRefusal) and here is the same failure one step earlier:
		// the next call's selection is made from the state, so a probe whose
		// result could not be recorded is a probe whose result does not exist.
		// The run is answered the wait it was going to be answered.
		s.log.Warn("credsvc: a probe's result could not be recorded",
			"credential", e.Name, "tier", wireTier(c.Tier), "error", werr)
		return false
	}
	return true
}

// probeStatus is what the audit line says happened, in the contract's own
// vocabulary (C1.13): StatusOK for a credential that answered, and for
// everything else the status of the mark the probe leaves — ReasonExhausted for
// a credential that stays held, for longer, and ReasonBroken for a token that
// answered 401. Both of the latter are reasons a credential was not used, which
// is what ValidStatus's set is.
func probeStatus(o probeOutcome) string {
	switch o {
	case probeWorked:
		return StatusOK
	case probeRefused:
		return ReasonBroken
	default:
		return ReasonExhausted
	}
}

// claimProbe takes this run's claim on one credential's probe slot, and answers
// whether it got it.
//
// The write is conditional on the node it read, the way every write under
// creds/ is (F17): two instances reading the same lapsed lease at once must not
// both write over it, and the loser must not overwrite the winner's claim with
// its own — an unconditional write would put a second prober on the credential
// while the first one's call is still in flight. A node that moved under the
// write is read again, up to the number of attempts the state's own writes use;
// a node this service cannot read at all is not claimed either (GetETag's error
// is returned), because an unknown node under creds/ is the operator's to clear
// and guessing at it would be guessing at whether a probe is in flight.
//
// ok=false with a nil error is the answer "someone else is probing, or the
// database would not take the write": either way this call makes no probe and
// the run is answered the wait it was given. The error says only that the lease
// could not be read, which is the caller's to log and no probe is made on
// either answer.
func (s *Server) claimProbe(ctx context.Context, name string, run creds.Run) (ok bool, err error) {
	now := s.now()
	path := probeLeasePath(name)
	claim := probeLease{Slug: run.Slug, Run: run.ID, Until: now.Add(probeLeaseTTL)}
	var last error
	for i := 0; i < creds.DefaultAttempts; i++ {
		var cur probeLease
		etag, found, err := s.cfg.Probes.GetETag(ctx, path, &cur)
		if err != nil {
			return false, err
		}
		if found && cur.Until.After(now) {
			// A live claim: another instance is probing this credential now.
			// Nothing is logged — this is the mechanism working — and the run
			// waits as it would have.
			return false, nil
		}
		if err := s.cfg.Probes.PutIfMatch(ctx, path, etag, claim); err == nil {
			return true, nil
		} else {
			last = err
		}
	}
	// The node kept moving under the claim (or the database kept refusing it).
	// No probe is made, which is the same answer as a lost race, and the last
	// error is logged because a database that will not take this write is worth
	// an operator's attention while a lost race is not.
	s.log.Warn("credsvc: the probe lease could not be taken", "credential", name, "error", last)
	return false, nil
}

// releaseProbe lets one credential's probe slot go, by writing the claim that
// stands on it back with a time that is not in the future. The store has no
// delete, deliberately (creds' own rule for everything under creds/), so a
// claim is released by lapsing it rather than by removing it — which is also
// what an operator reading the subtree wants to see: the node stays, and it
// says who probed last and that they are done.
//
// Only this run's own claim is released. If the node no longer names this run,
// another instance's claim replaced this one (this probe outlasted the TTL, and
// the slot was taken again while it was still in flight), and writing over that
// would be letting go of a claim that is holding somebody else's probe — the
// one thing the claim exists to prevent.
//
// A release that cannot be written is logged and nothing else: the claim then
// lapses by its own TTL, which is the bound it already had, and the probe's own
// result is unaffected — this runs after the mark is written.
func (s *Server) releaseProbe(ctx context.Context, name string, run creds.Run) {
	now := s.now()
	path := probeLeasePath(name)
	var last error
	for i := 0; i < creds.DefaultAttempts; i++ {
		var cur probeLease
		etag, found, err := s.cfg.Probes.GetETag(ctx, path, &cur)
		if err != nil {
			last = err
			break
		}
		if !found || cur.Slug != run.Slug || cur.Run != run.ID {
			return
		}
		// Until is now, which is not "after now": claimProbe reads a claim as
		// live only while its Until is in the future, so this is the released
		// form of the same node.
		if err := s.cfg.Probes.PutIfMatch(ctx, path, etag, probeLease{Slug: run.Slug, Run: run.ID, Until: now}); err == nil {
			return
		} else {
			last = err
		}
	}
	s.log.Warn("credsvc: a probe's claim could not be released, so it stands until it lapses",
		"credential", name, "error", last)
}

// NewProbeAuditor returns the auditor this service's probed acts are written
// with (C1.13), armed with the redaction the bundle loader answers.
//
// It is the one place the two are put together, and it is why the service does
// not take an Auditor in its configuration: audit.go's own rule is that the
// code holding the values is the code that removes them, and the loader is that
// code (C1.11, F32). A service whose auditor was armed from something else — or
// not armed at all, which NewAuditor refuses — would be a service whose audit
// lines could carry a credential's value, so the arming is not a caller's
// choice to make.
//
// handler is the handler and not a logger, deliberately: see NewAuditor's own
// note on why a logger's Handler carries attrs and groups that must not reach
// this line.
func NewProbeAuditor(handler slog.Handler, l *BundleLoader) (*Auditor, error) {
	if l == nil {
		return nil, errors.New("credsvc: the audit log has no bundle loader to redact credential values with")
	}
	return NewAuditor(handler, WithAuditScrub(l.Scrub))
}

// Scrub removes every credential value the loader currently holds from s. It is
// the service's redaction as audit.go's WithAuditScrub wants it: the loader is
// the one place the service reads a credential (Q6), so it is the one place
// that can answer what a value is.
//
// It scrubs the document the loader has READ — the cache it serves calls from
// — and nothing else, which is exactly the set the service can hand out: a
// document that was replaced is not in memory any more, and the loader never
// serves one it refused. The replacement itself is the same string the
// gateway's own redaction writes into a body (redactedValue), so a value
// removed here and a value removed there read the same way.
//
// The read is under the loader's own lock, because a rotation replaces the
// cached document while calls are being served. It takes no lock of its own
// beyond that one and never calls out, so a scrub can never deadlock a Load
// (which holds the lock only to read or replace the cache, never while reading
// a source).
func (l *BundleLoader) Scrub(s string) string {
	if l == nil || s == "" {
		return s
	}
	l.mu.Lock()
	b := l.cached
	l.mu.Unlock()
	if b == nil {
		// Nothing has been read yet, so this loader holds no value to remove.
		//
		// This is reachable for an audit line, and not only for a probe's: the
		// auditor the service writes EVERY line through is armed with this
		// (NewProbeAuditor), so every refusal answered between the identity
		// check and the first bundle read — the binding, the stop switches, an
		// unreadable policy, a body this endpoint cannot read, an unreadable
		// bundle — is scrubbed here, against no values at all. That is safe
		// rather than lucky: no field of such a line can hold a credential's
		// value — the credential field is either empty (no credential was
		// chosen yet) or the App key's NAME, the one constant routeAct answers a
		// mint with, and the purpose and the status are this package's own
		// constants too, while the identity's four fields are the ones auth.go
		// has already held to
		// token.ValidSegment, ValidJobName and the account rule — and a scrubber
		// that invented a redaction for a value it does not hold would be
		// redacting text that is not a credential. A probe's own lines are
		// written after its bundle read, which is what the loader's order
		// guarantees for them.
		return s
	}
	// Every string the bundle holds that is a credential, not every entry's
	// value: the read consumer's key is credential material that is no entry's
	// value (Bundle.Secrets), and it is the one such string this service would
	// otherwise write out in full.
	for _, v := range b.Secrets() {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, redactedValue)
		}
	}
	return s
}

// The probe's own bounds for a Bitbucket token. bitbucketCountBudget is how long
// the best-effort write of a token's request count may take; the token's own
// probe reuses the model probe's two budgets (probeBudget, probeRecordBudget)
// for their reason: the answer is a fact about a credential and not about the
// run that happened to ask, so a caller that hangs up must not discard it.
const bitbucketCountBudget = 5 * time.Second

// bitbucketProbeURL is the read a Bitbucket token's probe makes: one repository
// the token covers, read through Bitbucket's own API root (R14).
//
// It is a repository read and never `GET /2.0/user`, and the reason is R14's:
// a repository token's GET /user is a 403 ("not accessible by this
// authentication mechanism"), and that call is the one every run's own
// selfUser makes, so marking a token from it would let an ordinary
// authentication answer take a working token out of service. A repository the
// token covers answers 200 for a token that works and 401 for one that does
// not, which is the question a probe asks.
//
// The host is internal/gitprov/bitbucket's constant and nothing else: a record
// carries a repository NAME and never a host (F22), so no policy, no config and
// no caller of this service can name where a token is sent.
//
// The argument is the canonical repository this package pairs and forwards by
// — "bitbucket/<workspace>/<repo>", splitCanonicalRepo's spelling — and not the
// coverage pattern a record may hold: a pattern names a family
// ("bitbucket/acme/*", R1) and nothing lists the repositories in one (F7), so a
// probe given a pattern has no repository to read. Probing it literally would
// ask Bitbucket about a repository named "*", and the 404 that answers is an
// unproven probe — the wait doubled — rather than the confirmation of a 401 the
// caller asked for. The caller that confirms a 401 holds the canonical
// repository of the call in hand (T9).
//
// ok is false for anything else, and refusing is the fail-closed direction
// since the alternative is building a path out of a caller's text: a value that
// is not two literal segments under the bitbucket provider — including a bare
// "workspace/repository" with no provider, another provider, and a wildcard
// anywhere in either half. A dot segment is refused for R14's reason as well:
// escapeSeg leaves "." and ".." as they are, so `bitbucket/../user` would build
// .../repositories/../user, which resolves to the GET /2.0/user this probe must
// never make.
func bitbucketProbeURL(canonical string) (string, bool) {
	workspace, repo, err := splitCanonicalRepo(canonical)
	if err != nil || !literalSegment(workspace) || !literalSegment(repo) {
		return "", false
	}
	return bitbucket.DefaultBaseURL + "/repositories/" + escapeSeg(workspace) + "/" + escapeSeg(repo), true
}

// literalSegment reports whether one half of a canonical is one literal path
// segment: not empty, no wildcard, and not a dot segment.
func literalSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.Contains(s, "*")
}

// bitbucketProbe is one Bitbucket token's probe: which token, its value, and
// the canonical repository it covers that the probe will read.
//
// The value is here because the probe is the one call this service makes with
// it that no run asked for; it is never logged, never audited and never
// returned, exactly as the model probe's credential is not.
type bitbucketProbe struct {
	Name       string
	Value      string
	Repository string
}

// probeBitbucketToken asks whether one Bitbucket token works, with a read of a
// repository it covers, and records what the answer means as its status.
//
// It is the probe C1.12 gives a model credential, on the token's own subject: a
// token that is backed off — a 429 that named no reset — is not usable again by
// waiting out its wait, so the question ("does this token work at all?") is
// asked before real work is routed to it. A token that is exhausted until a
// named reset is not probed, because its reset is a time rather than a
// question, and a broken one is not probed, because a probe is not what clears
// a 401 (C1.21).
//
// The classification is classifyProbe's, verbatim, and that is deliberate
// rather than convenient: a 401 is the token dead, a 429 is the token limited
// with whatever reset the answer named and none if it named none, a 2xx is the
// token working, and everything else — a 5xx, a 403 for a repository the record
// claimed, a connection that never reached Bitbucket — is unproven, which
// leaves the wait doubled rather than clearing it. Only an answer that says the
// token WORKS is a success.
//
// Nothing here selects, nothing here writes to Bitbucket, and nothing here
// audits: a probe made while serving a run's call is recorded on that call's
// own audit line (R14: a reaction is recorded on the request's single line and
// never as a second one), which is the proxy's business and not this
// function's. What it does write is the token's status, through the same
// compare-and-set every write under creds/ uses.
func (s *Server) probeBitbucketToken(ctx context.Context, st creds.TokenStatusStore, p bitbucketProbe, set creds.Settings) (creds.TokenStatus, error) {
	target, ok := bitbucketProbeURL(p.Repository)
	if !ok {
		return creds.TokenStatus{}, fmt.Errorf("credsvc: %q is not a canonical Bitbucket repository (bitbucket/<workspace>/<repo>), so a token's probe cannot read it", p.Repository)
	}
	// The probe is detached from the caller's context and bounded, for the model
	// probe's reason: the call has been made and charged by the time its answer
	// is classified, and a run that hangs up while it is in flight must not be
	// the reason a token's question goes unanswered.
	callCtx, callDone := probeCallContext(ctx)
	defer callDone()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, target, nil)
	if err != nil {
		return creds.TokenStatus{}, fmt.Errorf("credsvc: building a Bitbucket token's probe: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Value)
	resp, err := s.cfg.Client.Do(req)
	var outcome probeOutcome
	reset := time.Time{}
	if resp != nil && err == nil {
		defer resp.Body.Close()
		outcome, reset = classifyProbe(resp, nil, s.now())
	} else {
		outcome, reset = classifyProbe(nil, err, s.now())
	}
	now := s.now()
	recordCtx, recordDone := probeRecordContext(ctx)
	defer recordDone()
	written, werr := st.UpdateTokenStatus(recordCtx, p.Name, func(prev creds.TokenStatus, _ bool) (creds.TokenStatus, error) {
		switch outcome {
		case probeWorked:
			return creds.TokenSucceeded(prev, now, set), nil
		case probeRefused:
			return creds.TokenBroken(prev, now), nil
		case probeLimited:
			return creds.TokenThrottled(prev, now, reset, set), nil
		default:
			return creds.TokenUnproven(prev, now, set), nil
		}
	})
	if werr != nil {
		// The status could not be written, which is the forward path's own
		// refusal one step earlier: the next call's decision is made from the
		// state, so a probe whose answer could not be recorded is an answer that
		// does not exist. The error names the token and never its value.
		return creds.TokenStatus{}, fmt.Errorf("credsvc: recording the probe of the Bitbucket token %q: %w", p.Name, werr)
	}
	return written, nil
}

// recordBitbucketRequest counts one served request against a Bitbucket token's
// window (D2356), and it takes no decision and returns nothing: the count is
// advisory and is for display only.
//
// It is written best-effort off the request path, which is the whole of the
// rule: the caller writes it after the answer has been relayed to the run, so
// the run already has its bytes and a slow write cannot delay it, and a failed
// one is logged and dropped rather than refusing or failing a call that was
// served. Nothing selects or refuses on the count either — the plan declines a
// proactive queue until the upstream's limits are measured, and this build
// reacts to a 429 instead (TokenThrottled).
//
// The write is still bounded and still conditional: bounded by a budget of its
// own so an unreachable database does not hold this goroutine forever, and
// conditional because every write under creds/ is (F17) — two instances
// counting at once must both land rather than one overwriting the other's view
// of the window.
func (s *Server) recordBitbucketRequest(ctx context.Context, st creds.TokenStatusStore, name string) {
	countCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bitbucketCountBudget)
	defer cancel()
	if _, err := st.UpdateTokenStatus(countCtx, name, func(prev creds.TokenStatus, _ bool) (creds.TokenStatus, error) {
		return prev.RecordRequest(s.now()), nil
	}); err != nil {
		s.log.Warn("credsvc: a Bitbucket token's request count could not be recorded",
			"token", name, "error", err)
	}
}
