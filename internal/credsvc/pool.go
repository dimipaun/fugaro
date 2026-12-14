package credsvc

// The credentials service's pools (docs/model-crafts/spec.md §2, reconciliation
// F7, F10, F21, F22, D154, D1622, D1626, D1627, D1634; plan task MC6): which of
// the bundle's model credentials a call may be offered once the project's crafts
// go out on a pool.
//
// **This file narrows the caller's candidate list; it does not order it.** The
// order it builds is the one the owner wrote — config.CraftNames' order for the
// crafts, the pool's listed order for its members — and what that order MEANS is
// creds.Select's own rule: tier A before tier B, and within a tier the offered
// order only breaks a tie (F7, and the sort in leastRecentlyExhausted). So a
// pool listed "key first, subscription second" is served by the subscription,
// which is the one thing a pool's listed order may not decide.
//
// **What the crafts can and cannot say to this service.** The wire carries no
// stage and no craft — a call arrives for a run and a job class, not for a
// stage (C1.10) — so the list is the UNION of the five crafts' accesses rather
// than the one craft this call is of: `implement` and `review_first` are served
// by the same loop, and a service that guessed which craft a call is of would
// answer a review stage from the coder's credential. Two consequences follow,
// and both are deliberate:
//
//   - a craft this path cannot serve as a cascade candidate (an inert pool, a
//     model provider's key, which this service serves by the provider route the
//     run's own gateway names and never from a craft's list) is skipped rather
//     than refusing the whole call, because the union is what
//     every call of every craft is offered and one craft's refusal would take
//     the other four down with it. A narrowing that leaves NOTHING is the
//     other case and it is refused, naming every access that contributed
//     nothing (poolRefusal below);
//   - the list is narrower than the bundle for every caller, including a shared
//     job's: the crafts are the project's own declaration of which credentials
//     its calls go out on, and a caller offered more than that would be offered
//     a credential no craft names (F20, D1635's direction).
//
// **A node that writes no craft is not narrowed at all.** Every installation
// today publishes no crafts block, and its calls are served from the whole
// bundle exactly as before this task: the citing of a craft must not change
// what an installation that uses none is offered. The narrowing therefore
// starts at the crafts block and not at the pools — a pool no craft's access
// names serves nothing, however many members it lists.
//
// **And once the installation is migrated, the spread switch is retired**
// (D3177; plan task PL3). A pool of two or more subscription tokens is inert
// while `subscription_spread` is off (D1622, D1626) — and the migration retires
// that rule: a pool of several subscription tokens serves all of them, under
// every rule, and the switch no longer decides whether a second token may be
// used. What tells this service that an installation HAS been migrated is the
// one new top-level policy key the migration publishes with the table, its
// admissions and the pools in their new shape (`model_routing`, C1's key), and
// *migrated* below is that read. So the switch keeps deciding exactly as it
// does today until the node carries that key, which is what keeps merging this
// task alone from moving anything: no installation is migrated until `fugaro
// update` publishes the key (RT4, MG1), and until then every pool behaves as it
// did.

import (
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// craftNodeKeyPrefix is where the published node writes a craft's keys: the
// repository's own fugaro.yaml writes agent.crafts, the node writes crafts, and
// the prefix is where a problem about an access is reported (craft.Layer).
// It is the same constant the runner resolves the node with.
const craftNodeKeyPrefix = "crafts"

// poolRefusal is why this service's own rules leave a call nothing it can serve
// it by. It is a type of its own rather than one more error string for the
// handler's single sentence: the refusal's own sentence is what the run needs
// to read — the pool and its members, the repository's own entries, the switch
// or the path that would let it serve — and the caller's error branch has no
// other case it could be confused with.
//
// Two walks refuse with it, and each is a call whose candidate list a
// document decided rather than the bundle: the project's crafts
// (poolOffering), which leave a call nothing when every access of theirs serves
// nothing; and the personal half (personal_workspace.go's reader, WC5), which
// refuses a call under a slip that names a person's token the member's switch is
// off for — or whose switch could not be read — rather than moving it to the
// shared entries (R11). Neither answers an empty list, which the selector would
// turn into a sentence about the bundle and send an operator looking in the
// wrong document.
//
// The sentences the document walks build name credentials, pools and accounts
// by NAME and never by value, the way every other refusal on this path does: it
// is built from the published node, which is the document an operator wrote,
// from the record the repository's own update wrote, and from the names of the
// bundle's entries, which is all this service ever says about them (F27,
// C1.13). The personal half's two name no credential at all — a class and the
// command that fixes it (personal_workspace.go). So what this sentence prints
// is always a name one of those documents holds: a value this contract already
// admitted, never an arbitrary string.
type poolRefusal struct {
	message string
	// class is the wire error this refusal is answered as (server.go's cascade
	// step). Empty is ErrorStateUnavailable, the class of a refusal about the
	// CALL or about a document — the crafts' own gaps, the personal half's
	// switch — whose cause a run's halt cannot be told apart from a state that
	// could not be read.
	//
	// ErrorNoCandidateCredentials is set by the walks that narrowed a candidate
	// LIST to nothing: there the state WAS read, and what it says is that this
	// call has no candidate at all. That is
	// the answer the class exists for (wire.go's own words), and the tried list
	// beside it is what names the credentials that were considered — the
	// owner's installation of 2026-11-14 read a state_unavailable instead and
	// was sent to the database while the answer was in the bundle and the
	// policy.
	class string
	// tried is what such a walk considered and why each was left out, filled by
	// the caller that holds both halves of the list (candidates, cascade.go). A
	// body the writer would refuse whole is answered as state_unavailable,
	// which is the mis-diagnosis the class above exists to end.
	tried []Tried
}

func (e *poolRefusal) Error() string { return e.message }

// poolOffering is the credentials the published node's crafts go out on: the
// candidate list of every caller that is not a review one, in the order the
// owner wrote it, with the bundle's tier for each name.
//
// narrowed is false when the node writes no crafts block at all, and the caller
// then offers the whole bundle. A true narrowed with an empty list and a nil
// error cannot happen: that case is the refusal.
//
// strategy is how this list is shared out among the runs that arrive, which is
// the one thing about a pool the list itself does not carry: round-robin when
// every craft that contributed goes out on a pool asking for the rotation, and
// the cascade's own rule otherwise (roundrobin.go, MC7). It is answered from
// this walk rather than from a second one, so the list and the rule it is
// served under cannot be about two different sets of crafts.
func poolOffering(p *projectpolicy.Policy, b *Bundle) (offering []creds.Credential, strategy creds.Strategy, narrowed bool, err error) {
	if p == nil || p.Crafts == nil {
		return nil, creds.StrategyFailover, false, nil
	}
	eff, _ := craft.Resolve([]craft.Layer{{
		Name:        craft.SourceProject,
		KeyPrefix:   craftNodeKeyPrefix,
		Crafts:      *p.Crafts,
		Credentials: p.CraftCredentials,
		Pools:       p.CraftPools,
	}}, subscriptionSpread(p))

	held := bundleTiers(b)
	var out []creds.Credential
	var gaps []string
	var rotating, pinned int
	seen := map[string]bool{}
	for _, name := range config.CraftNames {
		e, ok := eff[name]
		if !ok {
			continue
		}
		own, gap := craftOffering(name, e, p, held)
		if gap != "" {
			gaps = append(gaps, gap)
		} else if pool, ok := namedPool(e.Access, p); ok && poolStrategy(pool) == creds.StrategyRoundRobin {
			// A craft that put a candidate in through a pool asking for the
			// rotation, counted beside the ones that put one in any other way:
			// offeringStrategy reads the two together (roundrobin.go). A craft
			// with a gap contributed nothing and is in neither count — what it
			// would have asked for is not what this call is served by.
			rotating++
		} else {
			pinned++
		}
		for _, c := range own {
			// A credential two crafts both name is one candidate: the list is a
			// set of what may serve, and checkCandidates refuses a name offered
			// twice rather than deduplicating it (a caller that listed one twice
			// would be a caller that meant something by it).
			if seen[c.Name] {
				continue
			}
			seen[c.Name] = true
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		// Every craft put nothing in, so this call has no candidate at all. The
		// refusal carries what each access was and what became of it, which is
		// the whole of what an operator needs to fix it — and it is refused
		// here rather than answered as "no credential is offered", which would
		// send the operator looking in the bundle for a fault that is in the
		// crafts.
		return nil, creds.StrategyFailover, true, &poolRefusal{message: poolRefusalHead + strings.Join(gaps, "; ")}
	}
	return out, offeringStrategy(rotating, pinned), true, nil
}

// poolRefusalHead is what every crafts refusal begins with.
const poolRefusalHead = "the project's crafts leave this call nothing the credentials service can serve it by: "

// poolSkipSubscription is what a pool's Claude OAuth member is recorded as
// while the project's subscription_spread switch is off (D1626). It is the
// runner's own sentence for the same skip, word for word
// (internal/runner's poolSkipSubscription), because the two paths answer one
// pool: a run whose credential this service serves reads the same reason in the
// run's log and in a refusal, and an operator who meets one of them meets the
// same words.
const poolSkipSubscription = "the project's subscription_spread switch is off, so this subscription is not spread"

// craftOffering is ONE craft's contribution to the list: the credentials its
// access names, in the pool's listed order, and — when it contributes nothing —
// the clause that says why. The two are exclusive.
//
// A craft's access names a pool, a credential, or nothing any layer holds; the
// first of the three decides, and the third is a node the publish path refuses
// and a hand-edit can still write, so it is answered rather than assumed away.
func craftOffering(name string, e craft.Effective, p *projectpolicy.Policy, held map[string]creds.Tier) ([]creds.Credential, string) {
	if e.Inert {
		// D1622: a pool of two or more Claude OAuth subscriptions serves nothing
		// while the owner's subscription-spread switch is off, and this is the
		// path's half of the rule the runner's checkStagePool states on its own.
		// A migrated installation is not in this state at all: the resolver
		// answered Inert off the switch the migration retires (D3177,
		// subscriptionSpread), so this clause is unreachable for it.
		pool, _ := namedPool(e.Access, p)
		return nil, fmt.Sprintf("the %s craft's access names the pool %q, which serves nothing yet: it lists %s, and Fugaro spreads a run across subscriptions only once the project's subscription_spread switch is on (it is off)",
			name, e.Access, oauthMemberText(pool, p.CraftCredentials))
	}
	if pool, ok := namedPool(e.Access, p); ok {
		out, _ := poolOfferingOf(pool, p, held)
		if len(out) == 0 {
			return nil, fmt.Sprintf("the %s craft's access names the pool %q, and this service can serve none of its members: %s",
				name, pool.Name, memberClauses(pool, p, held))
		}
		return out, ""
	}
	typ := nodeCredentialType(e.Access, p)
	if typ == "" {
		return nil, fmt.Sprintf("the %s craft's access names %q, which no layer this service reads holds", name, e.Access)
	}
	if config.ProviderKeyCredentialType(typ) {
		return nil, fmt.Sprintf("the %s craft's access names %q (%s)", name, e.Access, providerMemberClause)
	}
	if config.CredentialServingPath(typ) != config.CredentialPathCredsvc {
		return nil, fmt.Sprintf("the %s craft's access names the credential %q (%s), which the runner path serves", name, e.Access, runnerPathWhy(typ))
	}
	tier, ok := held[e.Access]
	if !ok {
		return nil, fmt.Sprintf("the %s craft's access names the credential %q (%s), which this service's bundle does not hold", name, e.Access, typ)
	}
	if tier != creds.TierA && tier != creds.TierB {
		// A name the bundle holds as something this path does not select as a
		// model credential — the provider key is the one that exists (AK6b).
		// Offering it to a coding caller would refuse the caller's whole call
		// (checkCandidates refuses tier C), which is the one outcome a
		// configuration mistake must not reach.
		return nil, fmt.Sprintf("the %s craft's access names %q, which this service holds as a credential it does not select for a craft's calls", name, e.Access)
	}
	return []creds.Credential{{Name: e.Access, Tier: tier}}, ""
}

// poolOfferingOf is one pool's members that this service can serve, in the
// pool's listed order: the members whose credential this path serves (tier A or
// B, D1634) and whose value this service's bundle holds.
//
// A member this list does not take is left out for one of three reasons, and
// memberClauses is where each is spelled for the refusal: the built-in vertex is
// the run's own gateway's (F24); a model provider's key is served by the
// provider ROUTE the run names and never from a craft's list
// (providerMemberClause); and a name the bundle does not hold as a tier-A or
// tier-B model credential is not one this path may offer a call — the OAuth
// accounts and the Anthropic key are the bundle's (bundle.go).
//
// **A Claude OAuth member is served only once the subscription switch is on**
// (D1622, D1626, D1636) — and always once the installation is migrated (D3177):
// the switch is read through subscriptionSpread, so on a migrated node every
// member is served and there is no skip at all. Until then the resolver calls a
// pool of two or more such members inert, and this is the other half of the
// same ruling on this path: inside a pool that also holds another kind each
// subscription member is stepped over while the switch is off, which is the
// skip the runner's poolMember makes from its side (poolSkipSubscription) — the
// two paths answer one pool, so a mixed pool must not be spread by this one
// alone.
//
// absent is the members the bundle does not hold, in the pool's listed order:
// the one drop the chain path warns about (R3, D4152). It is a second return
// rather than a recomputation so that the arm the warning is for and the arm
// that drops the member cannot drift — a tier-C member and a skipped
// subscription are dropped by their own arms above and are NOT absent.
func poolOfferingOf(pool config.Pool, p *projectpolicy.Policy, held map[string]creds.Tier) (served []creds.Credential, absent []config.PoolMember) {
	spread := subscriptionSpread(p)
	for _, m := range config.PoolMembers(pool, p.CraftCredentials) {
		if m.Path != config.CredentialPathCredsvc {
			continue
		}
		if m.Type == config.CredentialTypeClaudeOAuth && !spread {
			continue
		}
		tier, ok := held[m.Name]
		if !ok {
			absent = append(absent, m)
			continue
		}
		if tier != creds.TierA && tier != creds.TierB {
			continue
		}
		served = append(served, creds.Credential{Name: m.Name, Tier: tier})
	}
	return served, absent
}

// chainPoolOffering is the chain path's read of one pool: the members this
// service can serve, and — once per member per bundle parse — a warning about
// each member the bundle does not hold (R3, D4152).
//
// The chain path is where such a drop is otherwise silent (F5): the crafts path
// names the member in its refusal (craftOffering → memberClauses), while a run
// served by the published table sees only the halt the wire contract already
// carries. The warning changes nothing about what is served — the member is
// still dropped, an emptied pool is still skipped and the refusal is still
// state_unavailable (D4152) — and it names the member and its type, never a
// value.
//
// b is the parse the pool was read against: the loader re-parses every
// BundleCacheTTL, and a new *Bundle is a new parse, which is where the memo
// resets (warnPoolMemberAbsent).
func (s *Server) chainPoolOffering(pool config.Pool, p *projectpolicy.Policy, held map[string]creds.Tier, b *Bundle) []creds.Credential {
	served, absent := poolOfferingOf(pool, p, held)
	for _, m := range absent {
		s.warnPoolMemberAbsent(b, m)
	}
	return served
}

// warnPoolMemberAbsent logs that the chain path dropped a pool member the
// bundle does not hold, at most once per member per bundle parse (R3, D4152).
//
// The memo is on the Server because the walk is concurrent and poolOfferingOf
// is a pure function: two calls that meet the same absent member write one
// line, not one each, and a re-parse starts a fresh memo because the member may
// have been added since.
//
// The line carries the member's name and its type and never a value. Only a
// claude-oauth member adds the command that sets one: an anthropic or
// openrouter member takes the same path (CredentialServingPath) under another
// entry name, and `fugaro creds set` is not its fix.
func (s *Server) warnPoolMemberAbsent(b *Bundle, m config.PoolMember) {
	s.poolWarnMu.Lock()
	if s.poolWarnBundle != b {
		s.poolWarnBundle, s.poolWarned = b, make(map[string]bool, 1)
	}
	warned := s.poolWarned[m.Name]
	s.poolWarned[m.Name] = true
	s.poolWarnMu.Unlock()
	if warned {
		return
	}
	attrs := []any{"member", m.Name, "type", m.Type}
	if m.Type == config.CredentialTypeClaudeOAuth {
		attrs = append(attrs, "fix", "fugaro creds set "+config.ClaudeAccountSecret(m.Name))
	}
	s.log.Warn("credsvc: the credentials bundle does not hold a pool member", attrs...)
}

// memberClauses is what became of each of a pool's members, one clause each, in
// the pool's listed order: the order the owner reads his own pool in.
func memberClauses(pool config.Pool, p *projectpolicy.Policy, held map[string]creds.Tier) string {
	parts := make([]string, 0, len(pool.Members))
	for _, m := range config.PoolMembers(pool, p.CraftCredentials) {
		switch {
		case m.Path == config.CredentialPathRunner:
			parts = append(parts, fmt.Sprintf("%s (%s)", m.Name, runnerPathWhy(m.Type)))
		case m.Path == "":
			parts = append(parts, fmt.Sprintf("%s (no path this release serves a credential of type %q on)", m.Name, m.Type))
		default:
			if m.Type == config.CredentialTypeClaudeOAuth && !subscriptionSpread(p) {
				parts = append(parts, fmt.Sprintf("%s (%s)", m.Name, poolSkipSubscription))
				continue
			}
			if _, ok := held[m.Name]; !ok {
				parts = append(parts, fmt.Sprintf("%s (%s, which this service's bundle does not hold)", m.Name, m.Type))
				continue
			}
			parts = append(parts, fmt.Sprintf("%s (this service holds it as a credential it does not select for a craft's calls)", m.Name))
		}
	}
	if len(parts) == 0 {
		return "the pool holds no member"
	}
	return strings.Join(parts, ", ")
}

// runnerPathWhy is why a member or an access of that credential type is not
// this path's, in one clause: the same reason the runner's own pool walk states
// from its side (F7, D1624).
//
// The type is read rather than assumed, because which half WALKS a pool is not
// which half SERVES a credential (config.PoolWalkPath against
// config.CredentialServingPath, KS11): a model provider's key is this service's
// to hold and the run's own gateway's to walk, so a member of that type reaches
// the runner arm of a pool's clause list and still has to be told it is a
// provider's key rather than the built-in Vertex (F24, D1634 reversed by D2975).
func runnerPathWhy(typ string) string {
	if config.ProviderKeyCredentialType(typ) {
		return providerMemberClause
	}
	return "the built-in Vertex credential, whose calls are the project's own GCP service and are served where the run authenticates as vertex"
}

// providerMemberClause is what a pool's model-provider member is recorded as:
// not a member this path may offer a craft's call, and not a member the job that
// spends it holds either.
//
// A provider's key is the service's since KS11 (D1634 reversed by D2975), and
// the run reaches it by the provider ROUTE rather than by this list: the run's
// gateway names one provider per route (R1) and the service serves that
// provider's entry for the repository (providerServedEntry), so which provider
// member a stage goes out on is chosen at the stage boundary in the run (F24,
// D1634). Offering one here would hand the selector a tier-C candidate, which
// checkCandidates refuses — the caller's whole call — for a member no craft's
// list decides.
const providerMemberClause = "a model provider's key, which this service serves by the provider route the run's own gateway names and never from a craft's list: the provider a stage goes out on is chosen in the run, at the stage boundary"

// oauthMemberText is how many of a pool's members are Claude OAuth
// subscriptions, which is what makes it inert (D1622). It counts the pool's own
// layer's types, the rule craft.Resolve's inert applies.
func oauthMemberText(pool config.Pool, creds []config.Credential) string {
	n := 0
	for _, m := range config.PoolMembers(pool, creds) {
		if m.Type == config.CredentialTypeClaudeOAuth {
			n++
		}
	}
	return fmt.Sprintf("%d Claude OAuth subscription credentials", n)
}

// namedPool is the pool of that name the published node holds, which is the
// only document this service reads credentials and pools from: a repository
// cannot create one (F12, D1628) and this service has no other layer.
func namedPool(name string, p *projectpolicy.Policy) (config.Pool, bool) {
	for _, pool := range p.CraftPools {
		if pool.Name == name {
			return pool, true
		}
	}
	return config.Pool{}, false
}

// nodeCredentialType is the type of the credential of that name the node holds,
// then the built-ins: config.PoolMembers answers this for a pool's members, and
// a craft that names a credential directly needs the same answer.
func nodeCredentialType(name string, p *projectpolicy.Policy) string {
	for _, c := range p.CraftCredentials {
		if c.Name == name {
			return c.Type
		}
	}
	for _, c := range config.BuiltinCredentials() {
		if c.Name == name {
			return c.Type
		}
	}
	return ""
}

// bundleTiers is the bundle's credentials by name: the tiers this service's own
// accessor answers (b.Credentials, which excludes the App key, the git tokens
// and the signing keys), so a name is offered with the tier the candidate list
// must carry and a name the bundle does not hold is absent.
//
// The provider key is added beside Credentials rather than through it, and this
// map is the only place the two meet: a craft may name that credential (AK6b),
// and the answer to it must be what this service HOLDS it as — a tier-C
// credential this path does not select for a craft's calls — rather than that
// the bundle holds nothing under the name. Reading it here is not offering it:
// every candidate this file builds refuses a tier outside A and B, which is the
// exclusion Credentials makes for the sharper reason that a tier-C candidate
// would refuse the caller's whole call (checkCandidates).
func bundleTiers(b *Bundle) map[string]creds.Tier {
	all := b.Credentials()
	out := make(map[string]creds.Tier, len(all)+1)
	for _, c := range all {
		out[c.Name] = c.Tier
	}
	if e, ok := b.ProviderKey(); ok {
		// A name a model credential already answers keeps that credential: an
		// account may legally be named "provider-key"
		// (claude-oauth-token-provider-key), and the name a craft's access
		// spells is then the account's — the value the cascade would select,
		// Lookup answering model credentials — rather than the provider
		// entry's, which is never selected by a caller of this list.
		if _, taken := out[e.Name]; !taken {
			out[e.Name] = e.Tier
		}
	}
	return out
}

// migrated reports whether the published node is one a migrated installation
// published: it carries `model_routing`, the top-level key the migration adds —
// the table, its admissions and the pools in their new shape, published
// together (contract-table.md), which is the marker C2's contract fixes for the
// service (D3177, contract-pools.md "What tells the service an installation is
// migrated").
//
// It was the key's presence in Policy.UnknownKeys while this binary did not
// know the key; RT4 made it a member, which is the same question asked of the
// decoder instead of of the leftover list. Nothing else about the marker
// changes: its PRESENCE is the whole of what this release reads
// (contract-pools.md PL3), and no table, admission or pool inside it decides
// anything on this path.
//
// A key with an empty block decodes to no member (the policy's own rule), which
// keeps a pool inert rather than spreading one nobody has migrated — the
// direction that fails closed.
func migrated(p *projectpolicy.Policy) bool {
	return p != nil && p.ModelRouting != nil
}

// subscriptionSpread is whether this project's pools may spread subscription
// members at all, and it is the one place D3177 is read: a migrated
// installation's pools spread whatever the node says — a pool of several
// subscription tokens serves all of them (D3177) — and an installation that is
// not migrated reads the switch exactly as it always did (D1622, D1636), off
// unless the node says true.
//
// The member is still decoded either way: a policy a release behind published
// still loads, and a node a release behind READS keeps its meaning (PL1, R21).
// What changed is only who it decides for.
func subscriptionSpread(p *projectpolicy.Policy) bool {
	if migrated(p) {
		return true
	}
	return p != nil && p.SubscriptionSpread != nil && *p.SubscriptionSpread
}

// named is whether the offering holds a credential of that name, which is what
// tells a bundle credential the pool names from one it does not.
func named(offer []creds.Credential, name string) bool {
	for _, c := range offer {
		if c.Name == name {
			return true
		}
	}
	return false
}

// heldBy is the crafts' list restricted to the names the call's POOL holds, in
// the crafts' own order.
//
// The pool is the scope's answer and the crafts are the project's, so the two
// can disagree in exactly one direction that matters: a workspace's pool is a
// member's own shared node, and a craft may name a credential that node does not
// admit. Serving the crafts' list unchanged would let a project's crafts widen a
// member's pool, so the intersection is what a call is served from — while the
// strategy stays the crafts' own (candidates), because which rule a pool of one
// entry is walked under is still the crafts' to say.
func heldBy(crafts, pool []creds.Credential) []creds.Credential {
	if len(crafts) == 0 {
		return nil
	}
	out := make([]creds.Credential, 0, len(crafts))
	for _, c := range crafts {
		if named(pool, c.Name) {
			out = append(out, c)
		}
	}
	return out
}

// craftsAndPoolSkips is every credential the crafts and the call's pool
// disagree about, as the run's halt message reads it: the names the crafts go
// out on that this call's pool does not hold, then the pool's members the
// crafts do not name. A credential the two agree on was offered and is no skip,
// and no name is listed twice.
//
// Both directions are one fact from the run's side — the list it was served
// from and the project's crafts were not the same list — and a name dropped in
// silence is a halt an operator cannot read. It names credentials by NAME and
// never by value, as every refusal and every tried entry does (F27, C1.13).
func craftsAndPoolSkips(crafts, pool []creds.Credential) []Tried {
	out := make([]Tried, 0, len(crafts)+len(pool))
	for _, c := range crafts {
		if !named(pool, c.Name) {
			out = append(out, Tried{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted})
		}
	}
	for _, c := range pool {
		if !named(crafts, c.Name) {
			out = append(out, Tried{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted})
		}
	}
	return out
}

// credentialNames is a list of credentials as a refusal names them: their names
// in the list's own order, never a value. An empty list says so, because the
// sentence it is read in — "this call's pool holds ..." — is written for a pool
// that could hold nothing at all.
func credentialNames(list []creds.Credential) string {
	if len(list) == 0 {
		return "no credential"
	}
	names := make([]string, 0, len(list))
	for _, c := range list {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}
