package credsvc

// chain.go is CS1: the credentials service's serving path for a call the
// project's routing table routes.
//
// # What this file decides, and what it does not
//
// The model a call is routed by is the one in its BODY and never a header
// (chain_wire.go's second rule): a body that names none is refused, and no
// header is read for it. The model is resolved to its entry (routing.Resolve,
// RT1) and the entry's chain is offered in the CHAIN'S OWN ORDER, which is what
// replaces the fixed tier order (R4, D3170): a pool by its rule, the launcher's
// pool through C2's lookup, the project's Anthropic key, a provider's key,
// Vertex. A source is skipped where it cannot serve this call — a key, a
// provider key or Vertex the repository is not admitted to (D3182), a pool
// member whose account does not admit the repository (R20), an empty
// launcher's pool, an exhausted source (D3180) — and a source the run's grant
// does not cover is never served at all.
//
// Skip is a decision about a source and never about the call: the walk moves on
// to the chain's next source, and only when the chain is spent does the call
// meet a refusal — exhausted with the earliest reset where something becomes
// usable, the selection's own refusals otherwise (refuseSelection). Nothing is
// downgraded silently: every CREDENTIAL that was dropped is named with its
// reason on the refusal the run and the operator read (Tried), and the answer
// names the source that served.
//
// # What a skip is recorded as, and what is not recorded
//
// Tried is the wire's list of CREDENTIALS (credsvc/wire.go): a name, a tier and
// one of the four reasons. A source dropped for a reason that is not about a
// credential has no credential to name and is therefore in no tried list — a
// source the run's grant does not cover, a launcher's pool nothing designated,
// a pool with no servable member, and a Vertex source this release cannot serve
// (CS4 lands that) all leave the chain quietly, and the CHAIN the call was
// served by is what the answer's own source member says. A credential-level
// skip — a key the repository is not admitted to, an account the repository is
// not admitted to — is named, because it is one of the four reasons and it is
// exactly what the run's halt message is built from.
//
// # Where a chain's credentials come from, and the one narrowing it does not read
//
// A chain is served out of the SCOPE's offering and the repository's own
// entries, and out of nothing else. A source of one of the two pool kinds is
// narrowed by C1's OfferingReader before its members are judged (planSource):
// the bundle's own credentials for an installation, the workspace's shared node
// over them for a member, so a member's table can never serve it a credential
// its own administrator did not share (R5, R8). A source of the three
// single-credential kinds is read out of the bundle BY THE REPOSITORY'S OWN
// NAME (ownNamedEntry, D3008), which is the same rule the cascade's own path
// applies to them after its pool intersection — the offering deliberately does
// not hold them, so intersecting them with it would drop the repository's own
// key from every chain that names it.
//
// What this path reads of a repository is its own credentials and nothing a
// repository RECORDED: every source is built from the run's own verified slug
// (ownNamedEntry, D3008), and no per-repository auth narrows a chain.
//
// # The two halves this file does not own
//
// The TABLE arrives through PublishedTable below: it is RT4's member of the
// published policy, and this file reads it from the node (published).
//
// The LAUNCHER'S POOL arrives through LauncherPools, C2's routing.LauncherPool:
// PL4 assigns the real lookup in credsvc.NewServer, and D3180's answer for a
// project nothing has designated is that no pool is designated.
//
// # R16: a placement is sticky for one step
//
// The chain is walked from its first source at EVERY call, and no placement this
// path writes is read back as a sticky choice: D154's stickiness held a run on
// one credential for the whole run, and R16 amends it to one step. Within a step
// the placement is stable for the reason the walk is deterministic — the same
// chain is offered in the same order, and the first source that can serve is the
// answer — and a source that becomes usable mid-step takes the call back, which
// is the walk's own rule and not a second one (this file never reads
// Store.Current; the chain is walked from the top on every call of the step).
// The placement is still written (creds.Selector.Place, .Serve): the license
// that caps a shared account (D142) and the run's own record of where it is are
// not stickiness, and both are still owed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// PublishedTable answers the routing table a project's published policy carries,
// and whether it carries one at all.
//
// It is a seam because the side that walks a chain has to be written and its
// tests have to run before a node carries a table, and because a test serves a
// call by a chain by installing its own table here (chain_test.go). Its default
// is the node's own member, and "this project publishes no table" is the state
// every installation not yet migrated is in: a project with no table is served
// by the paths it was served by before this contract existed. A project that
// publishes a table with NO ENTRY for a model is not the same situation, and the
// walk refuses that call (R22).
var PublishedTable = func(p *projectpolicy.Policy) (routing.Table, bool) {
	if p == nil || p.ModelRouting == nil {
		return nil, false
	}
	return p.ModelRouting.Entries, true
}

// LauncherPools is C2's lookup for "the launcher's pool" (routing.LauncherPool,
// D3176): the pool one run is served from, resolved from the principal the run's
// slip carries and the pool a launch named with `--pool` (CS12).
//
// PL4 assigns the real lookup, in credsvc.NewServer, from the Server it builds,
// so every process that serves a call holds one. A process that built no server
// holds none, and nothing is designated for it.
var LauncherPools routing.LauncherPool

// designatedPool is the pool a launcher's own designation names, and found=false
// where nothing is designated (D3180) — including a process that built no Server
// and therefore holds no lookup.
func designatedPool(ctx context.Context, p routing.Principal, named string) (routing.PoolRef, bool, error) {
	if LauncherPools == nil {
		return routing.PoolRef{}, false, nil
	}
	return LauncherPools.LauncherPool(ctx, p, named)
}

// ---------------------------------------------------------------------------
// A call's chain, as the walk offers it
// ---------------------------------------------------------------------------

// chainSource is one source of a call's chain: what the table said about it,
// what the answer carries for it, and the credential material this service may
// serve it with.
type chainSource struct {
	// name is the source as the answer and the run's record carry it (C1's
	// SourceName): the kind, and the name of the one that kind names. It is
	// never a value.
	name routing.SourceName
	// first is whether this is the CHAIN'S first source, which is what the
	// answer's fallback member is decided by: a call served by any other source
	// fell back, whatever the reason the ones before it were skipped for.
	first bool
	// model is the CANONICAL Claude id of the model this source serves: the
	// source's own Model where it names one — a written downgrade, which
	// spec.md requires to be written — and the model the call asked for
	// otherwise (CS3's sourceModel). It is what the answer's HeaderModel
	// carries, because it is what the gateway prices the call by.
	model string
	// spelling is how that model is written on THIS source, which is what the
	// request's `model` member becomes on the way out (CS3's rewriteModel): the
	// Claude API takes the pin's own id, a provider takes its route's, Vertex
	// its dated one. A source with no spelling for the model is never sent it
	// (D3175) and never reaches a chain at all.
	spelling string
	// members are the credentials this source may serve with: one for each of
	// the kinds that is a single credential of the project, and a pool's
	// members in the pool's owned order for the two pool kinds. An empty list
	// is a source with nothing usable, which the walk skips (D3180).
	members []creds.Credential
	// vertex is the table's own source where this source's kind is Vertex, and
	// nil for every other kind. Vertex is served on the SERVICE's identity and
	// out of no credential of the bundle (CS4's serveVertex), so a chain cannot
	// carry it as a credential: the walk hands this source itself to that
	// function, and the one member above — the built-in credential's name, which
	// is the name serveVertex writes the source's own facts under — exists so
	// that the chain's order, its marks and its "already sent" bookkeeping work
	// over a Vertex source exactly as they work over any other.
	vertex *routing.Source
	// pool is set exactly for the two pool kinds, and it is what C2's picker
	// needs: the reference whose rule and threshold travel with it, so the
	// picker reads the pool's configuration no second time.
	pool routing.PoolRef
	// pooled is whether this source's member is chosen by C2's picker rather
	// than being the one credential of a single-credential source. It is not
	// pool.Pool != "": a launcher's pool with a reference but no members is
	// still a pooled source, and answering it as a single-credential one would
	// send the call to whichever member happened to be first with no rule
	// behind it.
	pooled bool
	// personal is whether this pooled source's members are a PERSON's own
	// containers (PL9) rather than a credential of the project's bundle. The
	// two pool blocks' narrowings — the scope's offering and a repository's
	// admission — are the project's answers about the project's credentials, and
	// neither has anything to say about a token of the launcher's own: the
	// personal name is served to its owner or refused (R7, D2974), which is the
	// rule the slip's own candidate is read by (cascade.go's personalCandidate).
	personal bool
}

// personalPoolOffering is a personal pool's members as a chain source's: one
// entry per container the pool walks, at the tier the person's own token is
// served at (creds.TierA, the subscription token's). The container a member
// names is built from the subject the service VERIFIED — the same rule the write
// held every name to (personalPoolRecord, R9) — so nothing here is a name a
// caller could have chosen, and a node carrying one this cannot build is an
// error rather than a silent drop.
//
// Every entry is marked a container (creds.Credential.Container), which is what
// keeps a member whose container is not there from being served the project's
// bundle credential of the same bare name: the member is the person's own and
// the bundle entry is the project's, and R6's fall would serve the wrong one.
func personalPoolOffering(rec PersonalPoolRecord, principal routing.Principal) ([]creds.Credential, error) {
	out := make([]creds.Credential, 0, len(rec.Members))
	for _, m := range rec.Members {
		name, err := secretname.User(principal.ID, m)
		if err != nil {
			return nil, fmt.Errorf("credsvc: a personal pool's member is not a container of its owner's: %w", err)
		}
		out = append(out, creds.Credential{Name: name, Tier: creds.TierA, Container: true})
	}
	return out, nil
}

// chainPlan is a call's chain: the sources the walk offers, in the chain's own
// order, and what became of the credentials that were dropped.
type chainPlan struct {
	// model is the model the call names, read from its body.
	model string
	// sources are the sources the walk offers, in the chain's own order.
	sources []chainSource
	// skipped is every credential dropped on the way, in the chain's own order:
	// a refusal's sentence and the run's own halt message are built from it
	// (Tried), so a dropped credential is never silent.
	skipped []Tried
}

// chainServed is what the answer carries about a chain call's source (C1's
// three members): the source that served, whether it was the chain's first, and
// the model that served. Only a caller that sent the stage header ever sees it
// (chainAnswer, SentStage).
type chainServed struct {
	source   routing.SourceName
	fallback bool
	model    string
}

// chainRefusal is a refusal the walk answers with before any credential is
// touched: the status, the wire type and the sentence, all three of which the
// caller writes (refuseCall) so that every refusal of this path is audited by
// the one path that audits refusals — exactly one line, and no value in it.
type chainRefusal struct {
	status int
	typ    string
	what   string
}

func (r *chainRefusal) Error() string { return r.what }

// chainWalk is one call's walk over its chain. It is built per call and holds
// nothing across calls: the chain is walked from its first source at every call
// (R16), and the `sent` set the loop below hands it is this call's own.
type chainWalk struct {
	plan *chainPlan
	sel  *creds.Selector
	// pick is C2's picker, asked once per pool source and never for a
	// single-credential one (PL3's PoolRule, which is what the service wires).
	pick creds.PoolPicker
	run  creds.Run
	// cl is the call being walked, held for exactly one thing: the request's
	// `model` member becomes the served source's spelling on the way out
	// (rewriteModel), and it is written from asked rather than from the body as
	// it stands, so a retry to another source rewrites the AGENT'S model and
	// never the previous source's spelling of it.
	cl *call
	// asked is the body as the agent wrote it.
	asked []byte
	// now is the service's clock, and it is the walk's own copy rather than a
	// second reading of a wait: a wait the selector or the picker answered is
	// turned back into the instant it was measured from (an ExhaustedUntil
	// carries both), so the earliest reset of the whole chain is one instant and
	// never two clocks' worth of arithmetic.
	now func() time.Time
	// served is the source that answered, written by next and read by the
	// answer (answer, chainAnswer).
	served *chainServed
	// vertex is the Vertex source the attempt next answered goes to, and nil for
	// every other source: it is what tells the loop to hand the source itself to
	// serveVertex instead of resolving a credential for it (cascade.go forward),
	// and it is written and cleared by next, so it is the answer about the
	// attempt the loop is holding and never about an earlier one.
	vertex *routing.Source
}

// next answers the credential this call's next attempt goes to, and it is the
// whole of the chain's order: the sources are offered in the order the table
// wrote them, a source that cannot serve is skipped, and the earliest reset of
// anything that is only exhausted is what the call waits for when the chain is
// spent.
//
// sent is what this call has already attempted, by credential name: a retry
// after a 401 or a usage limit is a fresh walk that may not re-send to a
// credential this call has already spent, exactly as retryPool is for the
// cascade's own path.
func (w *chainWalk) next(ctx context.Context, sent map[string]bool) (creds.Credential, time.Duration, error) {
	var (
		earliestAt   time.Time
		haveEarliest bool
		probe        bool
		held         []creds.Credential
		about        string
	)
	w.vertex = nil
	for i := range w.plan.sources {
		src := &w.plan.sources[i]
		c, wait, err := w.offer(ctx, src, sent)
		if err != nil {
			var until *creds.ExhaustedUntil
			if errors.As(err, &until) {
				// The credentials a source is waiting on are kept as the walk
				// goes, and the name the instant belongs to is the WINNING
				// source's: a cause built from this answer has to name the
				// account whose reset is the earliest, and a chain's answer is
				// one credential of one source however many were walked
				// (ExhaustedUntil.Earliest, heldCause).
				held = mergeHeld(held, until.Held)
				if !haveEarliest || until.At.Before(earliestAt) {
					earliestAt, haveEarliest, probe = until.At, true, until.Probe
					about = until.Earliest
				}
				continue
			}
			// ErrNoCredential, and anything the state could not answer: this
			// source serves nothing now and its own wait was not a time. The
			// next source of the chain is still the call's, and the state's own
			// error is not swallowed — a store that could not be read is
			// answered by the last source's refusal rather than silently
			// turned into "exhausted".
			if !isSelectionRefusal(err) {
				return creds.Credential{}, 0, err
			}
			continue
		}
		if c.Name == "" {
			continue
		}
		if wait > 0 {
			if at := w.now().Add(wait); !haveEarliest || at.Before(earliestAt) {
				earliestAt, haveEarliest, probe = at, true, false
			}
			continue
		}
		// The rewrite is the rule for a source whose call IS this body with
		// another model written in it (CS3), and it is not a Vertex source's:
		// Vertex's call is another wire entirely with the model in the URL path
		// (serveVertex), and it is handed the body as the agent wrote it,
		// because the model it translates is read out of that body and is the
		// CANONICAL id. Writing Vertex's own spelling there instead would hand
		// serveVertex a spelling no run may call — the map answers how a
		// canonical id is written on a source and answers nothing for a
		// spelling itself — and the call would be refused as a model nobody
		// measured.
		if src.spelling != "" && src.vertex == nil && w.cl != nil {
			body, err := rewriteModel(w.asked, src.spelling)
			if err != nil {
				// A body this service cannot read one model out of — the walk
				// already read one out of it to resolve the chain, so this is
				// a body that changed shape under the walk, and it is the
				// call's refusal rather than a skip.
				return creds.Credential{}, 0, err
			}
			w.cl.body = body
		}
		w.vertex = src.vertex
		w.served = &chainServed{source: src.name, fallback: !src.first, model: src.model}
		return c, 0, nil
	}
	if haveEarliest {
		wait := earliestAt.Sub(w.now())
		if wait < 0 {
			wait = 0
		}
		return creds.Credential{}, wait, &creds.ExhaustedUntil{At: earliestAt, Wait: wait, Probe: probe, Held: held, Earliest: about}
	}
	return creds.Credential{}, 0, creds.ErrNoCredential
}

// mergeHeld adds a source's held credentials to the walk's own list, in the
// order the walk met them and each name once: two sources can be waiting on the
// same credential — a pool's member is a source's member — and a cause that
// named it twice would spend its bound saying one thing twice.
func mergeHeld(held, add []creds.Credential) []creds.Credential {
	if len(add) == 0 {
		return held
	}
	seen := make(map[string]bool, len(held)+len(add))
	for _, c := range held {
		seen[c.Name] = true
	}
	for _, c := range add {
		if c.Name == "" || seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		held = append(held, c)
	}
	return held
}

// offer is one source's answer: the credential it serves with, or the reason it
// does not.
//
// A credential this call has ALREADY used is never used again (forward's sent
// set), but a source left with nothing unsent is not an empty one: it is still
// judged, and never served from. The difference is a whole behaviour — a
// credential the call spent and left a mark on is one the call can wait for,
// and a walk that answered "this source serves nothing" there would tell a run
// at a usage limit that no credential becomes usable by waiting
// (refuseSelection's state_unavailable) where the mark holds the reset it may
// wait out. It is retryPool's rule, which is what the cascade's own retry does:
// ask over the whole set again, and never send to what was already sent.
func (w *chainWalk) offer(ctx context.Context, src *chainSource, sent map[string]bool) (creds.Credential, time.Duration, error) {
	if src.pooled {
		members := chainRemaining(src.members, sent)
		// Every member this source could serve with has been attempted: the
		// pool is asked over the WHOLE set all the same, and never served from.
		// What comes back is then the state's own answer — the earliest reset
		// of a pool whose members are all exhausted — and a member the picker
		// hands back is one this call has already sent to, which is the one
		// thing this loop must not do.
		spent := len(members) == 0 && len(src.members) > 0
		if spent {
			members = src.members
		}
		// The pool's own rule judges and picks in one answer (PickInPool), so
		// the member it answers is already free: the walk records the placement
		// (Place) and never judges it a second time. The one rule it does not
		// apply is the policy's tier gate, which the chain replaces (R4).
		c, wait, err := w.pick.PickInPool(ctx, src.pool, w.run, members)
		if err != nil {
			return creds.Credential{}, wait, err
		}
		if spent {
			return creds.Credential{}, 0, creds.ErrNoCredential
		}
		if err := w.sel.Place(ctx, w.run, c); err != nil {
			return creds.Credential{}, 0, err
		}
		return c, 0, nil
	}
	var spent []creds.Credential
	for _, c := range src.members {
		if sent[c.Name] {
			spent = append(spent, c)
			continue
		}
		wait, err := w.sel.Serve(ctx, w.run, c)
		if err != nil {
			return creds.Credential{}, wait, err
		}
		return c, 0, nil
	}
	// Nothing in this source is left to serve with, so the credentials it was
	// spent on are judged once more and never served (Judge): a mark among them
	// is the reset the call waits for, and it is judged after the unsent ones
	// so that a source which can still serve does.
	for _, c := range spent {
		wait, err := w.sel.Judge(ctx, w.run, c)
		if err != nil {
			return creds.Credential{}, wait, err
		}
	}
	return creds.Credential{}, 0, creds.ErrNoCredential
}

// chainMembers is every credential a chain may serve with, in the chain's own
// order and with the pool kinds flattened. It is what forward's C1.12 probe is
// handed (probeDue reads a candidate list), and nothing else reads it: the walk
// itself never consults it, because a pool's members are the picker's to choose
// from and a flattened list would lose the rule that chose them.
//
// It is the PROBE's list entire — every member of it is one a probe may be made
// on — because which sources may serve is this plan's own decision and not the
// policy's (probeCandidatesFor): a member the policy's tier gate dropped here
// would be a source the walk serves whose mark no probe ever clears, which is a
// chain that can be walked into a dead end.
func chainMembers(plan *chainPlan) []creds.Credential {
	var out []creds.Credential
	for _, src := range plan.sources {
		// A Vertex source is left out: this list is the credentials a probe may
		// be made on, a probe is a call through the credential it asks about,
		// and Vertex is served on the service's own identity and out of no
		// credential at all (CS4). The member above is the walk's own
		// bookkeeping, and probing it would ask the bundle for an entry that is
		// not there.
		if src.vertex != nil {
			continue
		}
		out = append(out, src.members...)
	}
	return out
}

// spellingOf answers how this call's model is written on the source that holds
// this credential, and whether any source of the chain holds it at all.
//
// It exists for the probe (probe.go's probeModel): a probe is made on ONE
// credential of the chain, and the model it may ask about is the one that
// credential's own source would serve this call with — the spelling the walk
// writes into the body on the way out (next). The body as it stands is not that
// answer: after an attempt it holds the LAST source's spelling, which is another
// source's model and may be a route ID or a Vertex date this credential cannot
// serve at all. The walk itself never has to look a credential up: it holds the
// source it is offering.
func (w *chainWalk) spellingOf(name string) (string, bool) {
	for _, src := range w.plan.sources {
		for _, c := range src.members {
			if c.Name == name {
				return src.spelling, true
			}
		}
	}
	return "", false
}

// isSelectionRefusal reports whether err is one of the two the walk answers by
// moving to the chain's next source: a credential that serves nothing now
// (ErrNoCredential) and a pool handed no members at all. Everything else —
// a state that could not be read — is the call's answer and not a skip, because
// a store that failed is not a chain that is spent.
func isSelectionRefusal(err error) bool {
	return errors.Is(err, creds.ErrNoCredential) || errors.Is(err, creds.ErrNoCandidates)
}

// remaining is the members this call has not already attempted, in the pool's
// owned order.
func chainRemaining(members []creds.Credential, sent map[string]bool) []creds.Credential {
	out := make([]creds.Credential, 0, len(members))
	for _, c := range members {
		if sent[c.Name] {
			continue
		}
		out = append(out, c)
	}
	return out
}

// ---------------------------------------------------------------------------
// The chain of one call
// ---------------------------------------------------------------------------

// chainFor answers the chain this call is served by, and whether the routing
// table decides it at all.
//
// served=false is "this call goes by the path it went by before this contract":
// the project publishes no table (PublishedTable). Every other answer is a plan
// or a refusal, and the refusal is a *chainRefusal the caller writes itself.
func (s *Server) chainFor(ctx context.Context, cl *call, id Identity, canonical string, shared *projectpolicy.Policy, b *Bundle, binding *slipBinding) (*chainPlan, bool, error) {
	if id.JobClass == ClassReview {
		// A review caller is the one caller whose candidate list is not this
		// service's to narrow: the pairing has already resolved the ONE
		// credential it may be served by, and the class buys no other
		// (reviewCandidates). A chain is a list this service chooses from, so
		// serving a review call by one would hand it the project's whole pool —
		// which is why such a call is NOT served by the table in this release
		// and is served by the path it is served by today. It is CS13's task
		// that takes the review job (with the shared project jobs and the
		// diagnose agent) to the table, and it is the task that has to say what
		// a chain means for a class whose list is read-only.
		return nil, false, nil
	}
	if shared == nil {
		return nil, false, nil
	}
	table, published := PublishedTable(shared)
	if !published {
		return nil, false, nil
	}
	model, named := callModel(cl.body)
	if !named {
		// The model is read from the BODY on every path this decides, the
		// bridged one included: it is what a source is asked for — and what the
		// answer's HeaderModel carries, which is the model the gateway prices
		// the call by (C1) — so a body naming none has nothing to serve and
		// nothing to price, whichever record the call's sources come from.
		return nil, true, &chainRefusal{
			status: StatusRequestRefused,
			typ:    ErrorRequestRefused,
			what: requestRefused + "this project publishes a routing table, and the chain a call is served by is " +
				"resolved against the model a call names in its BODY: this call's body names none, and a model is " +
				"never read from a header",
		}
	}
	grant := grantOf(binding)
	if grant != nil && len(grant.Sources) == 0 {
		// A grant that covers no source of the new kinds: the launcher that
		// built it is a release behind the table. There is nothing to read for
		// such a run — the old access record `creds/repoauth/<slug>` is neither
		// written nor read any more (X4) — so it is refused with the fix rather
		// than served by whatever a leftover node happened to hold.
		return nil, true, &chainRefusal{
			status: StatusUnavailable,
			typ:    ErrorStateUnavailable,
			what: "this run's grant covers no source of the project's routing table: it was launched by a release " +
				"that predates the table, and this project holds no record of what that repository's runs go out " +
				"on — relaunch the run with a current launcher, whose grant covers the table's sources",
		}
	}
	entry, err := routing.Resolve(table, model)
	if err != nil {
		if errors.Is(err, routing.ErrNoEntry) {
			// R22: a model no entry matches is a model this project has not said
			// how to reach, and the fail-closed direction is the point of the
			// table. Falling back to "whatever credential is around" is exactly
			// the behaviour the table replaces.
			return nil, true, &chainRefusal{
				status: StatusRequestRefused,
				typ:    ErrorRequestRefused,
				what: requestRefused + "this project's routing table holds no entry for the model this call names, " +
					"and a model with no entry is a model the project has not said how to reach: name the model the " +
					"table routes, or publish an entry for it",
			}
		}
		return nil, true, err
	}
	return s.planSources(ctx, entry.Chain, model, id, canonical, shared, b, binding, grant)
}

// planReads is what building one call's chain reads at most once: the scope's
// offering, and the repository's own admission node. Both are reads of a
// published document, and a chain that holds no pool of either kind and no
// `anthropic` source makes neither of them — which is the shape of every chain
// of a single repository-owned key.
type planReads struct {
	// offered is the pool this call may be served from (C1's OfferingReader).
	offered     []creds.Credential
	offeredRead bool
	// admitted is the repository's own node intersected with the project's
	// (admittedAccounts, R20).
	admitted map[string]bool
}

// offering is the pool this call may be served from, as the SCOPE answers it:
// the bundle's own credentials for an installation, the workspace's shared node
// over them for a member. It is read at most once per call and only where a
// pool source has members to narrow, because it is a policy read on the path of
// a call.
func (s *Server) offering(ctx context.Context, reads *planReads, b *Bundle) ([]creds.Credential, error) {
	if !reads.offeredRead {
		offered, err := scopeOfCall(ctx, s).Offering().Offering(ctx, b)
		if err != nil {
			return nil, err
		}
		reads.offered, reads.offeredRead = offered, true
	}
	return reads.offered, nil
}

// planSources builds a call's chain from a list of sources: the table's entry,
// or the release-1 bridge's own answer about an old record — and the grant the
// sources are read against, which the bridge path passes nil for (chainFor).
func (s *Server) planSources(ctx context.Context, sources []routing.Source, model string, id Identity, canonical string, shared *projectpolicy.Policy, b *Bundle, binding *slipBinding, grant *creds.SlipChain) (*chainPlan, bool, error) {
	plan := &chainPlan{model: model}
	held := bundleTiers(b)
	reads := &planReads{}
	for i, src := range sources {
		if !grantCovers(grant, src) {
			// A source the run's grant does not cover is never served — not
			// skipped-and-then-served, never served at all. There is no
			// credential to name here, so nothing is written to the tried list:
			// the grant is the launch's own reading of the table, and a source
			// outside it was never this call's to consider.
			continue
		}
		out, skipped, err := s.planSource(ctx, src, model, i == 0, id, canonical, shared, b, binding, held, reads)
		if err != nil {
			return nil, true, err
		}
		plan.skipped = append(plan.skipped, skipped...)
		if len(out.members) == 0 {
			continue
		}
		plan.sources = append(plan.sources, out)
	}
	return plan, true, nil
}

// planSource is one source of a chain, resolved: the credential material this
// service may serve it with, or a credential-level skip (or nothing at all).
//
// reads is what this source is allowed to read on the way (planReads), and both
// of its reads — the scope's offering and the repository's own admission — are
// made only where a source has members to judge against them: a POOLED source,
// whose members the offering narrows and whose tier-A members the admission
// keeps, and an `anthropic` source that answered the project's key, which the
// offering narrows for the same reason. A chain of a repository's own key alone
// makes neither read.
func (s *Server) planSource(ctx context.Context, src routing.Source, model string, first bool, id Identity, canonical string, shared *projectpolicy.Policy, b *Bundle, binding *slipBinding, held map[string]creds.Tier, reads *planReads) (chainSource, []Tried, error) {
	name := routing.SourceName{Kind: src.Kind, Name: sourceNameOf(src)}
	out := chainSource{name: name, first: first, spelling: ""}
	if model != "" {
		// D3175: the map is the only authority for a spelling, and a source the
		// map does not spell this model for is skipped by the walk rather than
		// sent the id the agent asked with — a call to a model nobody measured
		// on that source. It is skipped here, before the credential is even
		// looked up, so no chain holds a source that could not be sent the call.
		served, spelling, ok := sourceModel(src, model)
		if !ok {
			return out, nil, nil
		}
		out.model, out.spelling = served, spelling
	}

	switch src.Kind {
	case routing.KindLauncherPool:
		// A launcher's pool names no pool in the table: which pool serves is
		// decided per run, from the run's verified principal and the pool its
		// launch named (D3176, D3180). With no designation the source is
		// skipped and the call moves on with the step flagged a fallback.
		if binding == nil || binding.slip == nil {
			return out, nil, nil
		}
		ref, found, err := designatedPool(ctx, binding.slip.Launcher, namedPoolOf(binding))
		if err != nil {
			return out, nil, err
		}
		if !found {
			return out, nil, nil
		}
		out.pool, out.pooled = ref, true
		out.name.Name = ref.Pool
		pool, ok := namedPool(ref.Pool, shared)
		if !ok {
			// PL9: a pool the published block does not hold is one the lookup
			// read out of the service's own store — a person's own — and its
			// members are read out of the same record here, because the reference
			// names a pool and carries no list.
			rec, own, err := personalPoolFor(ctx, s, binding.slip.Launcher, ref.Pool, ref.Project)
			if err != nil {
				return out, nil, err
			}
			if !own {
				return out, nil, nil
			}
			members, err := personalPoolOffering(rec, binding.slip.Launcher)
			if err != nil {
				return out, nil, err
			}
			out.personal = true
			out.members = members
			break
		}
		out.members = s.chainPoolOffering(pool, shared, held, b)

	case routing.KindPool:
		pool, ok := namedPool(src.Pool, shared)
		if !ok {
			return out, nil, nil
		}
		out.pool, out.pooled = routing.PoolRef{
			Project:   id.Project,
			Pool:      pool.Name,
			Rule:      poolRule(pool),
			Principal: principalOf(binding),
		}, true
		out.members = s.chainPoolOffering(pool, shared, held, b)

	case routing.KindAnthropic:
		c, project, ok := anthropicSource(b, id.Slug)
		if !ok {
			return out, nil, nil
		}
		if !sourceAdmits(src, canonical) {
			return out, []Tried{{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted}}, nil
		}
		if project {
			// The project's key is the one credential this kind reads that the
			// OFFERING can leave out, and the read below is why it is a
			// pooled-kind read as well: for an installation the offering is
			// b.Credentials() and the key is in it, so this is a no-op BY
			// CONSTRUCTION, and for a workspace member it is the member's
			// shared node, which is that member's ceiling (R5, D1298). The
			// cascade made the same intersection before T3a and the chain must
			// not widen it: a member whose own administrator shared no key
			// would otherwise be served the workspace's.
			//
			// A repository's OWN entry is not narrowed, and the two arms differ
			// for the reason the pool kinds' comment gives: the offering holds
			// no entry of C1's family at all, so there is nothing to intersect
			// with.
			offered, err := s.offering(ctx, reads, b)
			if err != nil {
				return out, nil, err
			}
			if !named(offered, c.Name) {
				return out, []Tried{{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted}}, nil
			}
		}
		out.members = []creds.Credential{c}

	case routing.KindProvider:
		c, ok := ownNamedEntry(b, id.Slug, src.Provider, creds.TierC)
		if !ok {
			return out, nil, nil
		}
		c.Provider = src.Provider
		if !sourceAdmits(src, canonical) {
			return out, []Tried{{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted}}, nil
		}
		out.members = []creds.Credential{c}

	case routing.KindVertex:
		// Vertex is the project's own, reached through the installation's
		// service account and its GCP project (CS4): there is no credential of
		// the bundle to read it out of, so the source itself is what the walk
		// carries, and the loop hands it to serveVertex rather than resolving an
		// entry for it (cascade.go forward). The member below is therefore the
		// walk's own bookkeeping — the order, the marks, the "already sent" set
		// — under the built-in credential's name (config.CredentialVertex),
		// which is the name serveVertex writes those facts under, and it is
		// named in a skip as a key's is: a repository this source is not
		// admitted to is one of the four reasons the run's halt message states
		// (D3182).
		//
		// A model the map does not spell for Vertex never reaches here (the top
		// of this function, D3175), which is the same rule serveVertex applies
		// again to the call it is handed.
		if !sourceAdmits(src, canonical) {
			return out, []Tried{{Name: config.CredentialVertex, Tier: wireTier(creds.TierB), Reason: ReasonNotAdmitted}}, nil
		}
		out.vertex = &src
		out.members = []creds.Credential{{Name: config.CredentialVertex, Tier: creds.TierB}}

	default:
		// A sixth kind is RT2's decoder to refuse and RT3's checks to catch, so
		// a chain that carries one is a table no side stored: it serves nothing
		// rather than widening the chain.
		return out, nil, nil
	}

	if out.pooled {
		if len(out.members) == 0 {
			return out, nil, nil
		}
		if out.personal {
			// A person's own pool (PL9) is judged by neither narrowing below,
			// and each is the project's answer about the project's credentials:
			// the offering is the bundle's list, which a container of the
			// person's own was never in, and the admission is the repository's,
			// which a token of the person's own is no candidate for (R7, D2974).
			// What judges these members is the walk's own mark and the picker's
			// rule, exactly as it judges the single personal candidate the slip
			// hands over (cascade.go).
			return out, nil, nil
		}
		// C1's Offering is the pool this call may be served from at all, and a
		// pool source is narrowed by it FIRST: what a workspace shares with a
		// member is the member's ceiling, so a pool whose members are not all in
		// it serves that member only the ones that are. It is a narrowing and
		// never a widening — the intersection can only take members away — and
		// for an installation it is a no-op BY CONSTRUCTION, because the
		// offering is b.Credentials() and a pool's members are read out of that
		// same list (poolOfferingOf).
		//
		// It is applied here and to the two pool kinds alone, because the three
		// single-credential kinds are read out of the bundle by the REPOSITORY'S
		// own name (ownNamedEntry) and the offering deliberately does not hold a
		// repository's own entry or the provider key: the cascade's own path
		// joins those to its list after its pool intersection for the same
		// reason (ownNamedEntries).
		offered, err := s.offering(ctx, reads, b)
		if err != nil {
			return out, nil, err
		}
		var skipped []Tried
		out.members, skipped = offeredBy(out.members, offered)
		if len(out.members) == 0 {
			return out, skipped, nil
		}
		// R20: a pool's admission is its members' own. A member the repository
		// is not admitted to is skipped for it, so two repositories admitted to
		// two different accounts can share one pool and neither moves.
		//
		// The admission is the repository's own node intersected with the
		// project's (admittedAccounts), which is the same read the cascade's own
		// path makes — and it is made only here, at the first pool that has a
		// member to check.
		if reads.admitted == nil {
			a, err := s.admittedAccounts(ctx, id, canonical)
			if err != nil {
				return out, nil, err
			}
			reads.admitted = a
		}
		kept := make([]creds.Credential, 0, len(out.members))
		for _, c := range out.members {
			if c.Tier == creds.TierA && !reads.admitted[c.Name] {
				skipped = append(skipped, Tried{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted})
				continue
			}
			kept = append(kept, c)
		}
		out.members = kept
		return out, skipped, nil
	}
	return out, nil, nil
}

// offeredBy is a pool's members restricted to the names the SCOPE offers this
// call, in the pool's own order, reporting each member that is left out as the
// credential this call may not be served by.
//
// The offering is the scope's answer and the pool is the project's, so the two
// can disagree in exactly one direction that matters: a workspace's offering is
// a member's own shared node, and a pool may list a credential that node does
// not share. Serving the pool unchanged would let a project's table hand a
// member a credential its own administrator never shared, which is the
// narrowing the cascade's own path makes in the other order (heldBy, MC6) and
// for the same reason.
//
// A dropped member is named rather than dropped in silence: it is one of the
// contract's four reasons (ReasonNotAdmitted), and the run's halt message is
// built from the list it was served from and what left it.
func offeredBy(members, offer []creds.Credential) ([]creds.Credential, []Tried) {
	kept := make([]creds.Credential, 0, len(members))
	var skipped []Tried
	for _, c := range members {
		if !named(offer, c.Name) {
			skipped = append(skipped, Tried{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted})
			continue
		}
		kept = append(kept, c)
	}
	return kept, skipped
}

// grantOf is the chain half of a call's slip, and nil for a run that carries no
// slip at all — an orchestrator's launch, or a call of a scope that never
// granted one. An empty and a nil grant are different answers (CS14): the first
// is a launcher whose grant covers nothing of the new kinds, the second is a run
// nothing granted.
func grantOf(binding *slipBinding) *creds.SlipChain {
	if binding == nil || binding.slip == nil {
		return nil
	}
	return &binding.slip.SlipChain
}

// namedPoolOf is the pool the run's launch asked for, "" when it named none.
func namedPoolOf(binding *slipBinding) string {
	if g := grantOf(binding); g != nil {
		return g.NamedPool
	}
	return ""
}

// principalOf is the run's verified launcher, as the slip recorded it (R7). A
// pool's own principal is the lookup's answer and not this one (PL4), so this
// is read only where the table's own source has to carry something and never as
// an entitlement.
func principalOf(binding *slipBinding) routing.Principal {
	if binding == nil || binding.slip == nil {
		return routing.Principal{}
	}
	return binding.slip.Launcher
}

// grantCovers reports whether the run's grant covers this source (C2's rule):
// a source is covered by its KIND and, where the kind names one, its POOL.
//
// A run with NO slip is the case the plan's own rule names — "a run with no slip
// is served the project's sources its repository is admitted to and no
// launcher's pool" — so a nil grant covers every kind but the launcher's pool,
// whose whole content is a per-run designation a run with no grant does not
// have. That is also what makes an orchestrator's launch, which carries no slip
// at all, work at all.
func grantCovers(grant *creds.SlipChain, src routing.Source) bool {
	if grant == nil {
		return src.Kind != routing.KindLauncherPool
	}
	for _, g := range grant.Sources {
		if g.Kind != string(src.Kind) {
			continue
		}
		if src.Kind == routing.KindPool {
			if g.Pool != src.Pool {
				continue
			}
		}
		return true
	}
	return false
}

// sourceNameOf is the name a source carries in the answer and in the run's
// record: the one its kind names, or "" where the kind names nobody (C1's
// SourceName, which is never a value).
func sourceNameOf(src routing.Source) string {
	switch src.Kind {
	case routing.KindPool:
		return src.Pool
	case routing.KindProvider:
		return src.Provider
	}
	return ""
}

// sourceAdmits reports whether a source of one of the three single-credential
// kinds may serve this repository (D3182, R20).
//
// An EMPTY list admits nobody, which is the fail-closed direction and the same
// rule a Claude account's own allow_data_to already has: a source with no
// repository admitted is inert rather than an error, so a project can publish
// the shape of a table before it decides its admissions. A pool carries no list:
// its admission is its members' own.
//
// An entry of the list is matched against TWO spellings of the repository, and
// both are the installation's own, so neither is a guess:
//
//   - the repository's NAME (`owner/name`), which is how the installation writes
//     a repository where a person writes one — a `fugaro.yaml`'s `repos:` key,
//     config.ClaudeAccount.AllowDataTo, and the `admit` list MG1's migration
//     writes each source's repositories in (routing.Repo.Name). This is the
//     spelling almost every admit list carries, because the migration is almost
//     every writer of one;
//   - the CANONICAL name (`provider/owner/name`, projectpolicy.Canonical), which
//     is what the published policy's own `allow_repos` carry and what the rest of
//     this service resolves a call's repository by. An operator who writes a
//     table by hand writes this one (it is the spelling `fugaro project repos
//     add` prints), and a project holding one owner/name under two providers can
//     only be told apart in it.
//
// The repository is compared in neither spelling's own right but as the two
// readings of one name (projectpolicy.Canonical and its inverse, RepoName), and
// the matcher is projectpolicy's own so a wildcard behaves in a name exactly as
// it behaves in an allow_repos entry. A table's admission is therefore per
// repository still (D3182), and it is not per storage slug: the slug is derived
// from the identity a run token carries and is not a name a person writes.
func sourceAdmits(src routing.Source, canonical string) bool {
	if canonical == "" {
		return false
	}
	name := projectpolicy.RepoName(canonical)
	for _, repo := range src.Admit {
		if projectpolicy.MatchRepo(repo, canonical) || projectpolicy.MatchRepo(repo, name) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// C1's answer side
// ---------------------------------------------------------------------------

// chainAnswer is C1's answer side: the three members this contract adds, written
// ONLY to a caller that sent the stage header (R24, F57) — a gateway built
// before this contract passes an answer header it does not know straight to the
// agent and decodes a refusal body strictly, so a member it has never heard of
// is either the agent reading the name of a credential source or the gateway
// failing on its own service's answer.
//
// It is one function so that the rule is stated once for every member: a later
// member added under this rule asks SentStage here and nowhere else.
//
// The three are written TOGETHER or not at all: the reader takes an answer that
// carries all three as the source, the flag and the model, one that carries none
// as the pre-contract shape, and one that carries PART of them as an error it
// halts the run on (the gateway's chainAnswerHeaders, and serviceAnswer under
// it). A half-written answer is therefore worse than no answer at all, which is
// why the members are written in one breath here and a served source with no
// model — which this release cannot name, so it cannot price the call either —
// writes nothing rather than two members the caller cannot complete.
func chainAnswer(hdr http.Header, cl *call, served *chainServed) {
	if served == nil || !cl.stage || served.model == "" {
		return
	}
	v, err := json.Marshal(served.source)
	if err != nil {
		return
	}
	hdr.Set(HeaderSource, string(v))
	if served.fallback {
		hdr.Set(HeaderFallback, FallbackYes)
	} else {
		hdr.Set(HeaderFallback, FallbackNo)
	}
	hdr.Set(HeaderModel, served.model)
}
