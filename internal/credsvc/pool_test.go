package credsvc

// The credentials service's pools (docs/model-crafts/spec.md §2, reconciliation
// F7, F10, F21, F22, D154, D1622, D1626, D1627, D1634; plan tasks MC6 and MC19):
// which of the bundle's model credentials a call may be offered once the
// project's crafts go out on a pool, and what a call is answered when they
// leave it nothing to be served by.
//
// MC19 is the end-to-end half of the same subject and it needs no production
// change: 0.24.0 already reads the published node, so what it adds is the pin
// that what serves a call is the DOCUMENT the publish writes (MC18) — the
// node's crafts, its craft_credentials and its craft_pools' listed members —
// and, in one place, what each fact of that document decides
// (TestPublishedPoolOrderReachesTheService, and the seam
// TestRunnerPathMemberIsNotOfferedToTheService closes). The writing side of the
// same seam is internal/cli's TestPublishWritesTheCraftsFromTheConfig, which is
// where the document's shape is held.
//
// Everything here is hermetic (Convention 9): the upstream is
// internal/gateway/anthropicfake on loopback, the policy is a decoded document,
// the state is a map, and nothing in this file is, or looks like, a credential
// (Convention 2) — every value is built at run time by fakeCred.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

const (
	// testPoolAccount is the third Claude account the pool fixture's bundle
	// holds, beside the default one and testAccount's. It exists so a test can
	// tell "the member the pool names served this call" from "a bundle
	// credential the pool does not name served it": with three subscriptions
	// the pool's own member is never the one the round robin would have reached
	// for by accident.
	testPoolAccount = "bob"
	// testRouterCredential is the fixture's OpenRouter credential: a member of
	// a type the runner path serves and this service does not (D1634). It
	// carries no value here — a provider's key is mounted in the job that
	// spends it, never in this service's bundle — so the name is all a pool
	// needs to list it, and all this file has to spell.
	testRouterCredential = "acme-router"
)

// poolBundleDoc is the installation's bundle with testPoolAccount's
// subscription on it: the default account's token, alice's, bob's and the
// project's paid key.
func poolBundleDoc(t *testing.T, extra ...string) []byte {
	t.Helper()
	doc := config.ClaudeOAuthToken + ": " + fakeCred(t, "default") + "\n" +
		config.ClaudeOAuthTokenPrefix + testAccount + ": " + fakeCred(t, testAccount) + "\n" +
		config.ClaudeOAuthTokenPrefix + testPoolAccount + ": " + fakeCred(t, testPoolAccount) + "\n"
	// extra are further named accounts, for a test whose pool reaches past the
	// two this fixture's pool lists: a rotation is read off the members it
	// visits (roundrobin_test.go).
	for _, name := range extra {
		doc += config.ClaudeOAuthTokenPrefix + name + ": " + fakeCred(t, name) + "\n"
	}
	return []byte(doc + config.AnthropicSecret + ": " + fakeCred(t, "paid") + "\n")
}

// poolNode is the fixture's project node with the test's own keys written into
// it. block is everything the node holds beside the budget, the allow-list and
// the accounts: the budget's credentials block, the craft credentials, the
// pools, the crafts and the subscription switch.
//
// The pools every block here writes are legacy_open, the migration's own
// marker for a pool that existed before pools carried an owner (D1942): what
// these tests read is which of a pool's members serves a call, and such a pool
// serves everyone, where an owner and a roster would answer a question this
// file does not ask (the grant is slip_pool_test's).
//
// The three accounts are offered to both of the fixture's repositories, as
// testPolicyDoc's are, because a pool member's own admission is the same leg
// (O4) the cascade's list is narrowed by and a member this repository is not
// admitted to is a member it is not served by.
func poolNode(block string, extra ...string) string {
	// extra are further accounts the node defines, and they are defined the way
	// the three above are: a member's admission is the intersection of the
	// child's list and this block (admittedAccounts), so an account absent here
	// is an account no pool member can be served from.
	accounts := []string{config.DefaultClaudeAccount, testAccount, testPoolAccount}
	accounts = append(accounts, extra...)
	entries := make([]string, 0, len(accounts))
	for _, name := range accounts {
		entries = append(entries, `"`+name+`": {"allow_repos": ["`+testRepo+`", "`+testOtherRepo+`"]}`)
	}
	return poolNodeAccounts(strings.Join(entries, ",\n\t\t\t"), block)
}

// poolNodeAccounts is poolNode with the accounts block written by the test, in
// the order the test wrote it. The admission's second leg is each account's own
// allow_repos (`accounts.<name>.allow_repos`, admittedAccounts), so a test whose
// subject is that leg has to be able to give one account a list of its own —
// which poolNode, whose three accounts are all offered both fixture
// repositories, cannot do.
func poolNodeAccounts(accounts, block string) string {
	return `{
		"version": ` + strconv.Itoa(projectpolicy.Version) + `,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"],
		"accounts": {
			` + accounts + `
		},
		` + block + `
	}`
}

// poolSvc is the cascade fixture whose project node is the test's own, with the
// bundle that holds the third subscription and the repository's own node
// admitting all three accounts. The repository node is replaced rather than
// added to because the fixture's is the one the pool's members are judged
// against: a member the child does not name is not admitted, whatever the
// project's node says.
func poolSvc(t *testing.T, block string) *svc {
	t.Helper()
	return poolSvcAdmitted(t, block, config.DefaultClaudeAccount, testAccount, testPoolAccount)
}

// poolSvcAdmitted is poolSvc with the repository's own node naming the accounts
// the test gives and no other. That list is the admission's first leg — the
// repository's child under the node (projectpolicy.PathRepo, and
// RepoPolicy.Credentials.Accounts) — and a test about a member the repository
// may not be served by leaves that member out of it (F10, D1627): the pool
// still lists him, the project's node still defines him, and the child is what
// says this repository may not be served by him.
func poolSvcAdmitted(t *testing.T, block string, accounts ...string) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{poolBundleDoc(t)}
		s.policy.shared = decodeTestPolicy(t, poolNode(block))
		admitOnly(t, s, testRepo, accounts...)
	})
}

// poolSvcHolding is poolSvc whose bundle holds further model credentials, for a
// test whose subject is a name the bundle holds and the node points at another
// path: Bundle.byName answers an account's name to every
// claude-oauth-token-<name> key, so a member the node calls an OpenRouter
// credential can also be a name this service could select. The three fixture
// accounts stay admitted, as poolSvc admits them.
func poolSvcHolding(t *testing.T, block string, bundle ...string) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{poolBundleDoc(t, bundle...)}
		s.policy.shared = decodeTestPolicy(t, poolNode(block))
		admitOnly(t, s, testRepo, config.DefaultClaudeAccount, testAccount, testPoolAccount)
	})
}

// poolCraftBlock is one pool and the craft whose access names it, as a test
// writes it into a node: the credentials the members are of, the pool itself
// and the coder craft that selects it. The review craft inherits the coder, so
// one craft key is enough to put the pool under both of a coding run's
// first-craft stages.
func poolCraftBlock(credentials string, members ...string) string {
	return poolCraftBlockOf("", credentials, members...)
}

// poolCraftBlockOf is poolCraftBlock with the pool's strategy written: "" is
// the key's absence, which is D1632's failover and the shape every pool written
// before the strategy existed has, and a strategy is the owner's word for how
// the members are shared out (roundrobin_test.go).
func poolCraftBlockOf(strategy, credentials string, members ...string) string {
	return `"craft_credentials": [` + credentials + `],
		"craft_pools": [` + poolDoc(testPoolName, strategy, members...) + `],
		"crafts": {"coder": {"access": "` + testPoolName + `"}}`
}

// poolDoc is ONE pool as the node writes it — the name, the owner a published
// pool must name (D1936), the strategy when one is asked for and `members` in
// the order the owner listed them — so that a fixture whose project goes out on
// two pools of different strategies writes two of these rather than a second
// copy of the shape (roundrobin_test.go's mixture).
func poolDoc(name, strategy string, members ...string) string {
	quoted := make([]string, 0, len(members))
	for _, m := range members {
		quoted = append(quoted, `"`+m+`"`)
	}
	written := ""
	if strategy != "" {
		written = `, "strategy": "` + strategy + `"`
	}
	return `{"name": "` + name + `", "owner": "` + testPoolOwner + `"` + written + `, "members": [` + strings.Join(quoted, ", ") + `]}`
}

// testPoolName is the fixture's pool, by the name its crafts' accesses spell.
const testPoolName = "acme-pool"

// testPoolOwner is the owner a published pool must name (D1936): the node is
// the document that rule bites on, so a fixture that publishes a pool names one
// the way `fugaro accounts pool add` does.
const testPoolOwner = "owner@example.com"

// TestPoolMembersAreServedByTierOrder is MC6's red step: a pool that lists the
// API key first is still served by its OAuth member, because the TIER decides
// and the listed order only breaks a tie (F7).
//
// Both halves of the rule are read off the one call. bob serves it although the
// key is listed first (tier A before tier B), and alice — a bundle credential
// the pool does not name — never serves it at all: before this task the
// candidate list was the whole bundle, and the round robin over the two
// never-exhausted subscriptions would have answered alice, which is the answer
// this test is written against.
func TestPoolMembersAreServedByTierOrder(t *testing.T) {
	s := poolSvc(t, `"credentials": {"fallback": "auto"},
		`+poolCraftBlock(
		`{"name": "`+config.AnthropicSecret+`", "type": "anthropic"},
			{"name": "`+testPoolAccount+`", "type": "claude-oauth"}`,
		config.AnthropicSecret, testPoolAccount)+`,
		"subscription_spread": true`)

	resp, body := s.call(t, callBody("pool-tier-order"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is %d, want the pool's member to serve it: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
		t.Errorf("%s = %q, want %q: the pool lists the key first and its OAuth member still serves the call, and a credential the pool does not name is never offered", HeaderCredential, got, testPoolAccount)
	}
	if got := resp.Header.Get(HeaderTier); got != TierA {
		t.Errorf("%s = %q, want %q: the tier decides and the listed order only breaks a tie (F7)", HeaderTier, got, TierA)
	}
	if n := s.up.Count(); n != 1 {
		t.Errorf("the upstream saw %d requests, want 1: the list is narrowed, not walked", n)
	}
}

// TestAProviderPoolIsNotACraftListAndACrossingIsRefused is F7's half of the
// pool rules as KS11 leaves them (D1634 reversed by D2975).
//
// A provider key is this service's to HOLD now, but it is served by the provider
// ROUTE the run's gateway names and never from a craft's candidate list: a craft
// whose access names a pool of provider members contributes nothing, and a call
// it stands for is refused rather than served by something the pool does not
// name. The built-in vertex is the one member the run's own gateway is left, and
// a pool that lists it BESIDE a service member is a crossing — refused at the
// node's read, by this service's own reader, before any member is chosen. The
// two are WALKED by the same half either way (config.PoolWalkPath), which is why
// the provider pool is read and the crossing is about vertex alone.
func TestAProviderPoolIsNotACraftListAndACrossingIsRefused(t *testing.T) {
	t.Run("a provider key and the built-in vertex are each answered for their own reason", func(t *testing.T) {
		// Both members are the run's own gateway's to walk, so the node is not a
		// crossing and this service reads it. It can serve neither of them, and
		// it may not answer both with the built-in Vertex's reason: a provider
		// key is the run's own gateway's member because the run names one
		// provider per route (R1), which is a different sentence from the
		// platform credential's (F24).
		s := poolSvc(t, `"credentials": {"fallback": "auto"},
			`+poolCraftBlock(
			`{"name": "`+testRouterCredential+`", "type": "openrouter"}`,
			testRouterCredential, config.CredentialVertex))

		resp, body := s.call(t, callBody("pool-provider-and-vertex"))
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("a pool this service can serve none of served a call: %d %s", resp.StatusCode, body)
		}
		e := refusal(t, resp.StatusCode, body)
		for _, want := range []string{
			testPoolName,
			// Each member with its OWN reason: the provider key's is the route
			// the run's gateway names, and the vertex's is the platform
			// credential — a clause list that gave the second for both would
			// send the owner looking for a provider key in the wrong place.
			testRouterCredential + " (a model provider's key",
			config.CredentialVertex + " (the built-in Vertex credential",
		} {
			if !strings.Contains(e.Message, want) {
				t.Errorf("the refusal %q does not name %q: the operator has to be told what became of each member", e.Message, want)
			}
		}
		if line := auditLines(t, s.audit); len(line) != 1 {
			t.Errorf("a refusal wrote %d audit lines, want exactly one", len(line))
		}
	})

	t.Run("a pool of provider members alone leaves the craft nothing", func(t *testing.T) {
		s := poolSvc(t, `"credentials": {"fallback": "auto"},
			`+poolCraftBlock(
			`{"name": "`+testRouterCredential+`", "type": "openrouter"}`,
			testRouterCredential))

		resp, body := s.call(t, callBody("pool-provider-only"))
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("a pool of provider members served a craft's call: %d %s", resp.StatusCode, body)
		}
		e := refusal(t, resp.StatusCode, body)
		if !strings.Contains(e.Message, testPoolName) || !strings.Contains(e.Message, testRouterCredential) {
			t.Errorf("the refusal %q names neither the pool nor the member this path does not select", e.Message)
		}
		if line := auditLines(t, s.audit); len(line) != 1 {
			t.Errorf("a refusal wrote %d audit lines, want exactly one", len(line))
		}
	})

	t.Run("a pool naming a provider key beside a subscription still crosses", func(t *testing.T) {
		block := `"credentials": {"fallback": "auto"},
			` + poolCraftBlock(
			`{"name": "`+testRouterCredential+`", "type": "openrouter"},
				{"name": "`+testAccount+`", "type": "claude-oauth"}`,
			testAccount, testRouterCredential) + `,
			"subscription_spread": true`

		p, found, err := projectpolicy.Decode([]byte(poolNode(block)))
		if err == nil || p != nil {
			t.Fatalf("the node's read = (%+v, %v), want a refusal: the flip moved the provider key's value and not the walk, and a pool's listed order can span only one half of a run", p, err)
		}
		if !found {
			t.Error("the node exists and cannot be used, so found must be true (fail closed)")
		}
		for _, want := range []string{testRouterCredential, testAccount, "name two pools, one per half"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal %q does not name %q: the operator has to be told which two members cross and what the fix is", err, want)
			}
		}
		// Named in path order, the credentials service's member first: the
		// sentence reads the same whichever way the pool listed them.
		if got := err.Error(); strings.Index(got, testAccount) > strings.Index(got, testRouterCredential) {
			t.Errorf("the refusal %q names the run's own gateway's member first, want the credentials service's member first", got)
		}
	})
}

// TestExhaustedMemberBackedOffAndProbed is C1.12 walked per member: a pool
// member whose back-off has run out is probed before it is used again, and the
// probe's success puts it back in the pool. MC6 changes which credentials a
// call is offered and nothing about what a mark means, so this pins that the
// back-off and the probe are the cascade's own over a pool member.
func TestExhaustedMemberBackedOffAndProbed(t *testing.T) {
	s := poolSvc(t, `"credentials": {"fallback": "auto", "stop_after_exhaustion_per_window": false, "concurrency_per_token": 0},
		`+poolCraftBlock(
		`{"name": "`+config.AnthropicSecret+`", "type": "anthropic"},
			{"name": "`+testPoolAccount+`", "type": "claude-oauth"}`,
		config.AnthropicSecret, testPoolAccount)+`,
		"subscription_spread": true`)
	s.backedOff(testPoolAccount, s.now.Add(-time.Hour), creds.DefaultBackoffInitial)
	s.up.Script = []anthropicfake.Reply{
		// The probe's answer, and one no client may ever see.
		{Status: http.StatusOK, Body: `{"type":"message","probe_answer":"probe-answer"}`},
		anthropicfake.MessageOK(testModel, testUsage),
	}

	resp, body := s.call(t, callBody("pool-probe"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is %d, want the probed member to serve it: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
		t.Errorf("%s = %q, want %q: the member the probe cleared is the pool's tier-A member", HeaderCredential, got, testPoolAccount)
	}
	if strings.Contains(string(body), "probe-answer") {
		t.Errorf("the run was given the probe's answer: %s", body)
	}
	if m, ok := s.state.mark(testPoolAccount); !ok || !m.Available() {
		t.Errorf("a successful probe left the member's mark at %+v, want it cleared", m)
	}
	if n := s.up.Count(); n != 2 {
		t.Errorf("the upstream saw %d requests, want the probe and the run's own call", n)
	}
}

// TestReviewCraftPoolOnlyReviewClass is F21: a review caller's list is the ONE
// credential its pairing resolved, and never an entry the cascade could fall to
// — whatever pools the project's crafts name. The node here lists a review
// pool holding the pairing's own account and another subscription, so a service
// that read the review crafts' pools into the caller's list would serve the
// second call from bob, and the review class would have gained the fallback
// F13 exists to refuse it.
func TestReviewCraftPoolOnlyReviewClass(t *testing.T) {
	s := newReviewSvcSpelled(t, testReviewSA, testReviewSA, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{poolBundleDoc(t)}
		s.policy.shared = decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
			"craft_credentials": [
				{"name": "`+testAccount+`", "type": "claude-oauth"},
				{"name": "`+testPoolAccount+`", "type": "claude-oauth"}
			],
			"craft_pools": [{"name": "`+testPoolName+`", "owner": "`+testPoolOwner+`", "members": ["`+testAccount+`", "`+testPoolAccount+`"]}],
			"crafts": {"senior-review": {"access": "`+testPoolName+`"}, "security-review": {"access": "`+testPoolName+`"}},
			"subscription_spread": true`))
		admitOnly(t, s, testRepo, config.DefaultClaudeAccount, testAccount, testPoolAccount)
	})

	resp, body := s.callTokens(t, callBody("review-class-pool"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the review call is %d, want the credential its pairing resolved: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Errorf("%s = %q, want %q: the review class is served by the pairing and never by a craft's pool", HeaderCredential, got, testAccount)
	}

	// The pairing's credential held, with the pool's other member free: the
	// review call waits for it and is never handed the pool member instead.
	s.hold(testAccount, s.now, s.now.Add(time.Hour))
	resp, body = s.callTokens(t, callBody("review-class-held"), s.reviewRunToken(), s.reviewJobToken(), s.job)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("the review call was served with its pairing's credential held: %d %s", resp.StatusCode, body)
	}
	if resp.StatusCode != StatusExhaustedUntil {
		t.Fatalf("the answer is %d, want the typed wait (%d): a review caller paired with one credential has nothing to fall to: %s",
			resp.StatusCode, StatusExhaustedUntil, body)
	}
	if n := s.up.Count(); n != 1 {
		t.Errorf("the upstream saw %d requests, want only the first call's: a held review credential is waited for and never stepped over", n)
	}
	for _, tr := range refusal(t, resp.StatusCode, body).Tried {
		if tr.Reason != ReasonNotAdmitted {
			t.Errorf("the credential %q is reported as %q: the cascade never fell to another credential, so none was %s or %s",
				tr.Name, tr.Reason, ReasonExhausted, ReasonBroken)
		}
	}
}

// TestSubscriptionPoolInertInCredsvc is F22's pin on this path: a pool of two
// Claude OAuth subscriptions serves nothing while the project's
// subscription_spread switch is off (D1622), so a call it is the only access
// for is refused — with the switch named as the way out — and the same node
// with the switch on serves the pool's members.
//
// The pool lists its members in the reverse of their name order, and the
// member it names first is the one asserted to serve: with the switch on, the
// two subscriptions are the same tier and neither has ever been exhausted, so
// the tie is broken by the order the pool lists them in and by nothing else
// (F7, and the sort internal/creds orders a tied set with).
func TestSubscriptionPoolInertInCredsvc(t *testing.T) {
	block := func(spread string) string {
		return `"credentials": {"fallback": "auto"},
			"craft_credentials": [
				{"name": "` + testAccount + `", "type": "claude-oauth"},
				{"name": "` + testPoolAccount + `", "type": "claude-oauth"}
			],
			"craft_pools": [{"name": "` + testPoolName + `", "owner": "` + testPoolOwner + `", "members": ["` + testPoolAccount + `", "` + testAccount + `"]}],
			"crafts": {"coder": {"access": "` + testPoolName + `"}}` + spread
	}

	s := poolSvc(t, block(""))
	resp, body := s.call(t, callBody("pool-inert"))
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("a pool of two subscriptions served a call with subscription_spread off: %d %s", resp.StatusCode, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if !strings.Contains(e.Message, testPoolName) || !strings.Contains(e.Message, "subscription_spread") {
		t.Errorf("the refusal %q names neither the pool nor the switch that would let it serve", e.Message)
	}
	if lines := auditLines(t, s.audit); len(lines) != 1 {
		t.Errorf("a refusal wrote %d audit lines, want exactly one", len(lines))
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d requests, want none: an inert pool spends nothing", n)
	}

	on := poolSvc(t, block(`,
		"subscription_spread": true`))
	resp, body = on.call(t, callBody("pool-spread"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the same pool with the switch on is %d, want a served call: %s", resp.StatusCode, body)
	}
	if got, want := resp.Header.Get(HeaderCredential), testPoolAccount; got != want {
		t.Errorf("%s = %q, want %q: the switch on makes the pool's first member serve, and a tie is broken by the order the pool lists them in", HeaderCredential, got, want)
	}
}

// migratedBlock is the marker C2's contract fixes for a migrated installation:
// the one new top-level policy key `fugaro update` publishes with the table,
// its admissions and the pools in their new shape (contract-table.md, RT4). Its
// PRESENCE is the whole of what this release reads — no table, no admission and
// no pool inside it decides anything here — which is why a test can write the
// smallest node that is a migrated one and still be writing the real shape: one
// entry whose chain names the fixture's pool, and the pools beside it.
const migratedBlock = `"model_routing": {"entries": [{"match": "*", "chain": [{"kind": "pool", "pool": "` + testPoolName + `"}]}], "pools": []}`

// poolOfTwoSubscriptions is the node's block of a project whose one craft goes
// out on a pool of two Claude OAuth subscriptions, in the reverse of their name
// order, with the spread switch written by the caller ("" is its absence).
func poolOfTwoSubscriptions(spread string) string {
	return `"credentials": {"fallback": "auto"},
		"craft_credentials": [
			{"name": "` + testAccount + `", "type": "claude-oauth"},
			{"name": "` + testPoolAccount + `", "type": "claude-oauth"}
		],
		"craft_pools": [{"name": "` + testPoolName + `", "owner": "` + testPoolOwner + `", "members": ["` + testPoolAccount + `", "` + testAccount + `"]}],
		"crafts": {"coder": {"access": "` + testPoolName + `"}}` + spread
}

// TestAPoolServesWithoutTheSpreadSwitch is D3177's pin on this path (plan task
// PL3), and its red step: once the published node carries `model_routing` — the
// marker that says the installation has been migrated — a pool of several
// Claude OAuth subscriptions serves ALL of them with the spread switch off,
// which is the one thing such a pool does not do today.
//
// Both members are read, in the pool's own order, from two runs of the project:
// the first listed member serves the first, the second serves the next, so what
// the switch's retirement buys is a pool of tokens and not one token answered
// twice. The rules that decide which of them a run goes to are internal/creds'
// own (a pool that names no rule fails over, and the counter breaks the tie the
// two never-exhausted members make) — what this test reads is that both of them
// are OFFERED at all.
func TestAPoolServesWithoutTheSpreadSwitch(t *testing.T) {
	s := poolSvc(t, poolOfTwoSubscriptions("")+`,
		`+migratedBlock)

	served := rrCalls(t, s, 2)
	if served[0] != testPoolAccount || served[1] != testAccount {
		t.Errorf("two runs of a migrated project were served by %v, want [%s %s]: the pool's members are all served, in the order the pool lists them", served, testPoolAccount, testAccount)
	}
	if n := s.up.Count(); n != 2 {
		t.Errorf("the upstream saw %d requests, want 2: one per call", n)
	}

	t.Run("a mixed pool keeps no skip either", func(t *testing.T) {
		// D3177 retires the switch for a mixed pool the same way: the
		// subscription member is no longer stepped over beside the key, so the
		// tier rule serves it — which is the answer the same node gets with the
		// switch on and the marker absent (TestMixedPoolSkipsItsSubscription…).
		s := poolSvc(t, `"credentials": {"fallback": "auto"},
			`+poolCraftBlock(
			`{"name": "`+testPoolAccount+`", "type": "claude-oauth"},
				{"name": "`+config.AnthropicSecret+`", "type": "anthropic"}`,
			testPoolAccount, config.AnthropicSecret)+`,
			`+migratedBlock)

		resp, body := s.call(t, callBody("pool-migrated-mixed"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the call is %d, want the pool's subscription member to serve it: %s", resp.StatusCode, body)
		}
		if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
			t.Errorf("%s = %q, want %q: a migrated project's pool spreads its subscription, and tier A serves before the key beside it", HeaderCredential, got, testPoolAccount)
		}
	})
}

// TestAnUnmigratedInstallationKeepsItsInertPool is the other half of the same
// rule, and the one that keeps this task from moving anything on its own: the
// very same node WITHOUT `model_routing` is a project `fugaro update` has not
// migrated, so its pool of several subscription tokens is inert exactly as it
// is today — refused, naming the pool and the switch — and the switch is still
// the way out of it, because the member keeps being decoded and keeps deciding
// for a node no migration has touched (PL1, R21).
//
// A project can therefore be in three states and this test reads them side by
// side: migrated (the test above, which serves), unmigrated with the switch off
// (refused with the fix named), and unmigrated with the switch on (served, as
// it always was).
func TestAnUnmigratedInstallationKeepsItsInertPool(t *testing.T) {
	block := poolOfTwoSubscriptions("")

	s := poolSvc(t, block)
	resp, body := s.call(t, callBody("pool-unmigrated"))
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("a pool of two subscriptions served a call of an unmigrated project: %d %s", resp.StatusCode, body)
	}
	e := refusal(t, resp.StatusCode, body)
	for _, want := range []string{testPoolName, "subscription_spread"} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("the refusal %q does not name %q: an unmigrated project is told which pool is inert and which switch would let it serve", e.Message, want)
		}
	}
	if lines := auditLines(t, s.audit); len(lines) != 1 {
		t.Errorf("a refusal wrote %d audit lines, want exactly one", len(lines))
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d requests, want none: an inert pool spends nothing", n)
	}

	on := poolSvc(t, poolOfTwoSubscriptions(`,
		"subscription_spread": true`))
	if served := rrCalls(t, on, 1); served[0] != testPoolAccount {
		t.Errorf("the same node with the switch on was served by %v, want %s: an unmigrated project's switch keeps deciding exactly as it did", served, testPoolAccount)
	}
}

// TestMixedPoolServesNoKeyMemberOnTheCascade is D1626's shape on this path with
// T3a's answer to it: a pool holding ONE subscription beside the project's paid
// key steps its subscription member over while the switch is off, and the key
// beside it does NOT serve the call.
//
// The pool lists the subscription FIRST, and while the switch is off
// poolOfferingOf drops it — the skip the runner's poolMember makes from its
// side, because the two paths answer one pool — so what is left of the pool is
// its key member alone. Tier B reaches a call through the routing chain and by
// no other way (R4, D3170), and a cascade call is refused rather than put on the
// paid key by a pool's listed order: the refusal is the selector's own and it
// names the chain. The upstream sees nothing, which is the whole of what the
// fixture can witness — the skipped member is not tried, and the key is not
// sent either.
func TestMixedPoolServesNoKeyMemberOnTheCascade(t *testing.T) {
	s := poolSvc(t, `"credentials": {"fallback": "auto"},
		`+poolCraftBlock(
		`{"name": "`+testPoolAccount+`", "type": "claude-oauth"},
			{"name": "`+config.AnthropicSecret+`", "type": "anthropic"}`,
		testPoolAccount, config.AnthropicSecret))

	resp, body := s.call(t, callBody("pool-mixed-switch-off"))
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("a cascade call was served the pool's key member: %d %s", resp.StatusCode, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if !strings.Contains(e.Message, "routing chain") {
		t.Errorf("the refusal %q does not name the routing chain: a paid key reaches a call through the chain alone (R4, T3a)", e.Message)
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the upstream saw %d requests, want none: the skipped member is not tried, and the key is not a way for this path to serve", n)
	}

	t.Run("a pool whose only member is a subscription is refused, and the skip says why", func(t *testing.T) {
		s := poolSvc(t, `"credentials": {"fallback": "auto"},
			`+poolCraftBlock(
			`{"name": "`+testPoolAccount+`", "type": "claude-oauth"}`,
			testPoolAccount))

		resp, body := s.call(t, callBody("pool-one-subscription"))
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("a pool of one skipped subscription served the call: %d %s", resp.StatusCode, body)
		}
		e := refusal(t, resp.StatusCode, body)
		for _, want := range []string{testPoolName, testPoolAccount, poolSkipSubscription} {
			if !strings.Contains(e.Message, want) {
				t.Errorf("the refusal %q does not name %q: the operator is told which member was skipped and that the switch would let it serve", e.Message, want)
			}
		}
		if lines := auditLines(t, s.audit); len(lines) != 1 {
			t.Errorf("a refusal wrote %d audit lines, want exactly one", len(lines))
		}
		if n := s.up.Count(); n != 0 {
			t.Errorf("the upstream saw %d requests, want none: every member was skipped", n)
		}
	})
}

// TestProviderKeyIsAnsweredAsHeldAndNeverSelected is AK6b's entry against this
// file: the bundle's provider key is a credential of tier C, so a craft that
// names it is answered with what this service HOLDS it as — one it does not
// select for a craft's calls — and never with "the bundle does not hold it",
// which would send an operator to `fugaro creds set` for a credential the
// bundle is carrying (the tier is read by bundleTiers beside Credentials, which
// never offers it).
//
// Both shapes of the name are walked, because both answer it: a craft's access,
// and a pool that lists it as a member. Neither is served by it — a tier-C
// candidate would refuse the caller's whole call (checkCandidates, Check 50) —
// and the value is never rendered, which is the last arm.
func TestProviderKeyIsAnsweredAsHeldAndNeverSelected(t *testing.T) {
	providerBundle := func(t *testing.T) [][]byte {
		t.Helper()
		return [][]byte{append(poolBundleDoc(t), providerKeyDoc(t, testProviderBase, providerAuthBearer)...)}
	}
	admissions := func(s *svc) {
		admitOnly(t, s, testRepo, config.DefaultClaudeAccount, testAccount, testPoolAccount)
	}

	t.Run("a craft's access", func(t *testing.T) {
		s := newSvcWith(t, func(s *svc, _ *Config) {
			s.src.docs = providerBundle(t)
			s.policy.shared = decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
				"craft_credentials": [{"name": "`+config.ProviderKeySecret+`", "type": "anthropic"}],
				"crafts": {"coder": {"access": "`+config.ProviderKeySecret+`"}}`))
			admissions(s)
		})

		resp, body := s.call(t, callBody("provider-key-access"))
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("a craft naming the provider key served the call with it: %d %s", resp.StatusCode, body)
		}
		e := refusal(t, resp.StatusCode, body)
		if !strings.Contains(e.Message, config.ProviderKeySecret) || !strings.Contains(e.Message, providerNotSelected) {
			t.Errorf("the refusal %q does not name %q and %q: the bundle holds the name, and this path does not select it", e.Message, config.ProviderKeySecret, providerNotSelected)
		}
		if strings.Contains(e.Message, "does not hold") {
			t.Errorf("the refusal %q says the bundle does not hold a credential the fixture's bundle carries", e.Message)
		}
		if strings.Contains(string(body), fakeCred(t, "provider-key")) {
			t.Errorf("the refusal rendered the credential's value: %s", body)
		}
		if n := s.up.Count(); n != 0 {
			t.Errorf("the upstream saw %d requests, want none: the provider key is never a candidate for a coding caller", n)
		}
	})

	t.Run("a pool's member", func(t *testing.T) {
		s := newSvcWith(t, func(s *svc, _ *Config) {
			s.src.docs = providerBundle(t)
			s.policy.shared = decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
				`+poolCraftBlock(
				`{"name": "`+config.ProviderKeySecret+`", "type": "anthropic"},
					{"name": "`+testPoolAccount+`", "type": "claude-oauth"}`,
				config.ProviderKeySecret, testPoolAccount)+`,
				"subscription_spread": true`))
			admissions(s)
		})

		resp, body := s.call(t, callBody("provider-key-member"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the call is %d, want the pool's other member to serve it: %s", resp.StatusCode, body)
		}
		if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
			t.Errorf("%s = %q, want %q: the probe member is listed first and is never offered (its tier is not one this path selects)", HeaderCredential, got, testPoolAccount)
		}
		if got := resp.Header.Get(HeaderTier); got != TierA {
			t.Errorf("%s = %q, want %q", HeaderTier, got, TierA)
		}

		only := newSvcWith(t, func(s *svc, _ *Config) {
			s.src.docs = providerBundle(t)
			s.policy.shared = decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
				`+poolCraftBlock(
				`{"name": "`+config.ProviderKeySecret+`", "type": "anthropic"}`,
				config.ProviderKeySecret)))
			admissions(s)
		})

		resp, body = only.call(t, callBody("provider-key-only-member"))
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("a pool served the call from the provider key: %d %s", resp.StatusCode, body)
		}
		e := refusal(t, resp.StatusCode, body)
		if !strings.Contains(e.Message, providerNotSelected) {
			t.Errorf("the refusal %q does not say why the member cannot serve: this service holds it and does not select it (%q)", e.Message, providerNotSelected)
		}
		if n := only.up.Count(); n != 0 {
			t.Errorf("the upstream saw %d requests, want none", n)
		}
	})
}

// TestPublishedPoolOrderReachesTheService is MC19's own pin, and the sentence
// it holds in one place: what serves a call is the pool the owner published.
// The document below is the one the publish writes (MC18's `crafts`,
// `craft_credentials` and `craft_pools`), and the two facts read off it are the
// whole of how a pool reaches this service — its members are the candidate list,
// in the order the owner listed them, and that order breaks a tie inside a tier
// and decides nothing else (F7, D154), because the tier is creds.Selector's and
// it serves tier A before tier B.
//
// The three assertions are one walk of that document. The offering carries the
// node's members in the node's own order with the bundle's tier for each name,
// which is the order creds.Select breaks a tie inside a tier with — so a reader
// that reordered them, by name say, would be re-ordering a pool its owner
// ordered deliberately. The call is served by the pool's first tier-A member
// although the paid key is listed before both of them, so the listed order does
// not outrank the tier. And with both subscriptions held the call waits for one
// of them: the key listed before them serves nothing, because tier B reaches a
// call through the routing chain alone (R4, T3a) — the same rule from the other
// end, and the node's order never decides a call on its own.
func TestPublishedPoolOrderReachesTheService(t *testing.T) {
	s := poolSvc(t, `"credentials": {"fallback": "auto"},
		`+poolCraftBlock(
		`{"name": "`+config.AnthropicSecret+`", "type": "anthropic"},
			{"name": "`+testPoolAccount+`", "type": "claude-oauth"},
			{"name": "`+testAccount+`", "type": "claude-oauth"}`,
		config.AnthropicSecret, testPoolAccount, testAccount)+`,
		"subscription_spread": true`)
	// Two replies: this test reads the same pool twice, once with both
	// subscriptions free and once with both held.
	s.up.Script = []anthropicfake.Reply{
		anthropicfake.MessageOK(testModel, testUsage),
		anthropicfake.MessageOK(testModel, testUsage),
	}

	b, err := ParseBundle(poolBundleDoc(t))
	if err != nil {
		t.Fatalf("the fixture's bundle is not one ParseBundle accepts: %v", err)
	}
	offer, strategy, narrowed, err := poolOffering(s.policy.shared, b)
	if err != nil {
		t.Fatalf("the published pool leaves this call nothing: %v", err)
	}
	if !narrowed {
		t.Fatal("the node's crafts did not narrow the call's candidates")
	}
	if strategy != creds.StrategyFailover {
		t.Errorf("the pool is served under %q, want the cascade's own rule: the node publishes no strategy (D1632)", strategy)
	}
	want := []creds.Credential{
		{Name: config.AnthropicSecret, Tier: creds.TierB},
		{Name: testPoolAccount, Tier: creds.TierA},
		{Name: testAccount, Tier: creds.TierA},
	}
	if len(offer) != len(want) {
		t.Fatalf("the offering holds %d candidates (%v), want the pool's three members", len(offer), offer)
	}
	for i, w := range want {
		if offer[i] != w {
			t.Errorf("candidate %d is %+v, want %+v: the order the node lists its members in is the order this service holds", i, offer[i], w)
		}
	}

	// The node lists the key first, and the pool's own first OAuth member serves:
	// the tier decides the call and the listed order only breaks a tie inside it
	// (F7). alice is listed after bob and is the name a reader that sorted its
	// candidates would have reached instead.
	resp, body := s.call(t, callBody("published-pool-order"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is %d, want the pool's tier-A member to serve it: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
		t.Errorf("%s = %q, want %q: the pool lists the paid key before both subscriptions and this one before the other", HeaderCredential, got, testPoolAccount)
	}
	if got := resp.Header.Get(HeaderTier); got != TierA {
		t.Errorf("%s = %q, want %q: the tier decides and the listed order breaks a tie inside it (F7)", HeaderTier, got, TierA)
	}
	if n := s.up.Count(); n != 1 {
		t.Errorf("the upstream saw %d requests, want 1: the list is narrowed to the pool, not walked", n)
	}

	// Both subscriptions held for longer than the wait threshold: every tier-A
	// member of the pool is unavailable, and the key listed before them is no
	// way round it. Tier B reaches a call through the routing chain alone (R4,
	// T3a), so the call is answered with the wait for the members it may be
	// served by — which is the one thing a pool's listed order may never do on
	// its own: it decides nothing when no member it may use is free.
	s.hold(testPoolAccount, s.now, s.now.Add(time.Hour))
	s.hold(testAccount, s.now, s.now.Add(time.Hour))
	resp, body = s.call(t, callBody("published-pool-paid"))
	if resp.StatusCode != StatusExhaustedUntil {
		t.Fatalf("the call is %d, want %d: with both subscriptions held the call waits for one of them: %s",
			resp.StatusCode, StatusExhaustedUntil, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != "" {
		t.Errorf("%s = %q, want it empty: the refused call was served no credential", HeaderCredential, got)
	}
	if n := s.up.Count(); n != 1 {
		t.Errorf("the upstream saw %d requests, want the first call's alone: the refused call is not forwarded", n)
	}
}

// TestRunnerPathMemberIsNotOfferedToTheService is MC19's seam, and the reason a
// crossing pool is harmless on this path: a node may list a member of the path
// this service does not serve — the built-in vertex, the one member the run's
// own gateway is left since KS11 (D1634 reversed by D2975). The reader refuses
// such a pool when it is written or read: the refusal that splits a crossing
// pool is the write door's (config.ValidatePoolPaths) and a published node's
// read's (ValidatePublishedPools, MC20), and converging a node an earlier
// release published is MC21's migration (the activation plan's row 43). So the
// crossing this test offers is rebuilt below from a node the reader accepts.
// This service is where the crossing is answered for a call, and it answers it
// by not offering the member at all: the pool's own service-path member serves,
// and the runner path's is not in the candidate list.
// internal/projectpolicy's TestTheNodeRefusesACrossPathPool is the reader's
// half, and TestAProviderPoolIsNotACraftListAndACrossingIsRefused is what this
// service ANSWERS such a pool (MC6).
//
// The fixture's bundle holds a model credential NAMED after the member, so that
// the member's path is the only thing that can keep it out of the offering: a
// bundle that held no such name would drop it on the bundle check instead, and
// the guard this test names would be pinned by nothing (a review round found
// exactly that of the first cut — deleting the guard left the package green).
// The name is one an account may take, which is what makes the two documents
// meet: the node points the name at the runner's path and the bundle could
// serve a call by it.
func TestRunnerPathMemberIsNotOfferedToTheService(t *testing.T) {
	if config.CredentialServingPath(config.CredentialTypeOpenRouter) != config.CredentialPathCredsvc {
		t.Fatalf("a provider key is served by %q, and this test's fixture is written against it being the service's since KS11 (D1634 reversed by D2975)",
			config.CredentialServingPath(config.CredentialTypeOpenRouter))
	}
	if config.CredentialServingPath(config.CredentialTypeVertex) != config.CredentialPathRunner {
		t.Fatalf("the built-in vertex is served by %q, and this test is written against it being the runner path's",
			config.CredentialServingPath(config.CredentialTypeVertex))
	}
	// The reader refuses a pool naming both halves (MC21), so the crossing the
	// old reader accepted is rebuilt from a node it accepts: both members are
	// written as subscriptions, and the router's type is changed after the
	// decode, which leaves the offering the same document the earlier release
	// published would have produced.
	s := newSvcWith(t, func(s *svc, _ *Config) {
		s.src.docs = [][]byte{poolBundleDoc(t, testRouterCredential)}
		p := decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
		`+poolCraftBlock(
			`{"name": "`+testRouterCredential+`", "type": "claude-oauth"},
			{"name": "`+testPoolAccount+`", "type": "claude-oauth"}`,
			testRouterCredential, testPoolAccount)+`,
		"subscription_spread": true`))
		for i := range p.CraftCredentials {
			if p.CraftCredentials[i].Name == testRouterCredential {
				p.CraftCredentials[i].Type = config.CredentialTypeVertex
			}
		}
		s.policy.shared = p
		admitOnly(t, s, testRepo, config.DefaultClaudeAccount, testAccount, testPoolAccount)
	})

	// The bundle the offering is read off is the one the service holds, the
	// member's name included: a document without it would drop the member on the
	// bundle check and this test would be pinning that instead of the path.
	b, err := ParseBundle(poolBundleDoc(t, testRouterCredential))
	if err != nil {
		t.Fatalf("the fixture's bundle is not one ParseBundle accepts: %v", err)
	}
	offer, _, _, err := poolOffering(s.policy.shared, b)
	if err != nil {
		t.Fatalf("the pool's own member serves, so the call is not refused: %v", err)
	}
	if len(offer) != 1 || offer[0].Name != testPoolAccount {
		t.Fatalf("the offering is %v, want the pool's subscription member alone: this path never offers the runner's member", offer)
	}

	resp, body := s.call(t, callBody("published-runner-member"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is %d, want the pool's own member to serve it: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testPoolAccount {
		t.Errorf("%s = %q, want %q", HeaderCredential, got, testPoolAccount)
	}
	if n := s.up.Count(); n != 1 {
		t.Errorf("the upstream saw %d requests, want 1: the member of the other path is not tried", n)
	}
}

// providerNotSelected is the tail both of this file's clauses for a credential
// the bundle HOLDS and a craft's call may not go out on share: the craft's own
// clause ("which this service holds as a credential …") and a pool member's
// ("this service holds it as a credential …"). One rule, so one sentence, and a
// test that reads the answer off the two shapes needs the part they agree on.
const providerNotSelected = "does not select for a craft's calls"

// poolAbsentWarn is the text of the chain path's warning about a pool member the
// bundle does not hold (R3, D4152), the one part of the line the tests below
// count to tell one warning from none. It is spelled once because all of them
// read it.
const poolAbsentWarn = "does not hold a pool member"

// TestPoolOfferingWarnsAbsentMemberOnce is S1's red step: a chain whose first
// source is a pool of one member the bundle does not hold serves the call from
// its next source, and the member it dropped is now named in the service's own
// log — where before this task the drop was silent (F5), which is why the
// issue's halt carried an empty `tried`.
//
// The warning is read twice: two calls against ONE bundle parse write one line
// (R3's memo on the Server), and a re-parse — the loader reads the container
// again every BundleCacheTTL — warns again, because the member may have been
// added since.
func TestPoolOfferingWarnsAbsentMemberOnce(t *testing.T) {
	pool := config.Pool{Name: slipTestPoolName, Owner: testLauncherAccount, Members: []string{chainUnheld}}
	table := routing.Table{{Match: testModel, Chain: []routing.Source{
		{Kind: routing.KindPool, Pool: pool.Name}, chainKey(),
	}}}
	s := chainFixture(t, table, pool)
	binding := chainBinding(coverage(table[0].Chain...), "")

	for i := 0; i < 2; i++ {
		got := s.walk(t, callBody("warn-once"), binding).picked(t)
		if got.Name == chainUnheld {
			t.Fatalf("the call was served by %q, a member the bundle does not hold: it must be dropped", got.Name)
		}
	}
	if n := strings.Count(s.logs.String(), poolAbsentWarn); n != 1 {
		t.Errorf("two calls against one bundle parse logged the absent member %d times, want once (R3): %s",
			n, s.logs.String())
	}

	// The loader's cache has expired, so the next call re-parses the bundle and
	// the memo starts again: the member is warned about once for the NEW parse.
	s.now = s.now.Add(BundleCacheTTL + time.Second)
	s.walk(t, callBody("warn-once"), binding)
	if n := strings.Count(s.logs.String(), poolAbsentWarn); n != 2 {
		t.Errorf("a re-parsed bundle logged the absent member %d times in total, want a second warning (R3): %s",
			n, s.logs.String())
	}
}

// TestPoolOfferingWarnLineByType pins the warning's own shape (R3): the line
// names the member and its type, and only a claude-oauth member's line adds
// `fugaro creds set claude-oauth-token-<account>` — the command that sets one.
// An anthropic or openrouter member takes the same serving path under another
// entry name, and `creds set` is not its fix.
func TestPoolOfferingWarnLineByType(t *testing.T) {
	s := newSvc(t)
	p := decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
		"craft_credentials": [
			{"name": "`+testPoolAccount+`", "type": "`+config.CredentialTypeClaudeOAuth+`"},
			{"name": "`+testRouterCredential+`", "type": "`+config.CredentialTypeAnthropic+`"}
		],
		"subscription_spread": true`))
	b, err := s.server.cfg.Bundles.Load(context.Background())
	if err != nil {
		t.Fatalf("loading the fixture's bundle: %v", err)
	}
	pool := config.Pool{Name: testPoolName, Owner: testPoolOwner, Members: []string{testPoolAccount, testRouterCredential}}

	if got := s.server.chainPoolOffering(pool, p, bundleTiers(b), b); len(got) != 0 {
		t.Fatalf("the pool served %v, want nothing: neither member is in the bundle", got)
	}
	logs := s.logs.String()
	if n := strings.Count(logs, poolAbsentWarn); n != 2 {
		t.Fatalf("the pool's two absent members wrote %d warnings, want one each: %s", n, logs)
	}
	for _, want := range []string{
		"member=" + testPoolAccount,
		"type=" + config.CredentialTypeClaudeOAuth,
		"fugaro creds set " + config.ClaudeAccountSecret(testPoolAccount),
		"member=" + testRouterCredential,
		"type=" + config.CredentialTypeAnthropic,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the warning %q does not name %q: the line names the member and its type, and an OAuth member's fix (R3)", logs, want)
		}
	}
	if n := strings.Count(logs, "fix="); n != 1 {
		t.Errorf("the warnings carry %d fix commands, want one: only a claude-oauth member's line adds `fugaro creds set` (R3): %s", n, logs)
	}
}

// TestPoolOfferingOtherDropsSilent pins R3's other half: only the member the
// bundle does not hold is warned about. A member the service holds as a tier it
// does not select (the provider key), a claude-oauth member while the pool does
// not spread, and a member whose serving path is not the service's are each
// dropped in silence.
func TestPoolOfferingOtherDropsSilent(t *testing.T) {
	s := newSvcWith(t, func(s *svc, _ *Config) {
		// The bundle holds the provider key, so its member is dropped as tier C
		// rather than as one the bundle does not hold (bundleTiers).
		s.src.docs = [][]byte{append(testBundleDoc(t), providerKeyDoc(t, testProviderBase, providerAuthBearer)...)}
	})
	// subscription_spread is left OFF: the claude-oauth member is dropped by the
	// spread arm before the bundle is even consulted, which is R3's own example.
	p := decodeTestPolicy(t, poolNode(`"credentials": {"fallback": "auto"},
		"craft_credentials": [
			{"name": "`+testPoolAccount+`", "type": "`+config.CredentialTypeClaudeOAuth+`"},
			{"name": "`+testRouterCredential+`", "type": "`+config.CredentialTypeOpenRouter+`"},
			{"name": "`+config.ProviderKeySecret+`", "type": "`+config.CredentialTypeAnthropic+`"}
		]`))
	b, err := s.server.cfg.Bundles.Load(context.Background())
	if err != nil {
		t.Fatalf("loading the fixture's bundle: %v", err)
	}
	pool := config.Pool{Name: testPoolName, Owner: testPoolOwner,
		Members: []string{testPoolAccount, testRouterCredential, config.ProviderKeySecret}}

	if got := s.server.chainPoolOffering(pool, p, bundleTiers(b), b); len(got) != 0 {
		t.Fatalf("the pool served %v, want nothing: every member was dropped", got)
	}
	if logs := s.logs.String(); strings.Contains(logs, poolAbsentWarn) {
		t.Errorf("a pool whose members were all dropped for another reason warned: %s", logs)
	}
}

// TestPoolOfferingEmptyPoolRefusalUnchanged is D4152's pin: the warning changes
// nothing a run reads. A chain whose only source is a pool of members the
// bundle does not hold is skipped, and the call is refused with today's answer —
// state_unavailable, the same body and an empty tried — while the operator's log
// now names the member that emptied it.
func TestPoolOfferingEmptyPoolRefusalUnchanged(t *testing.T) {
	pool := config.Pool{Name: slipTestPoolName, Owner: testLauncherAccount, Members: []string{chainUnheld}}
	table := routing.Table{{Match: testModel, Chain: []routing.Source{{Kind: routing.KindPool, Pool: pool.Name}}}}
	s := chainFixture(t, table, pool)

	resp, body := s.call(t, callBody("empty-pool"))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("the call is %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != ErrorStateUnavailable {
		t.Errorf("the refusal is %q, want %q: an emptied pool is not a new class (D4152)", e.Error, ErrorStateUnavailable)
	}
	if len(e.Tried) != 0 {
		t.Errorf("the refusal's tried list is %+v, want empty: the drop is named in the log and not on the wire (D4152)", e.Tried)
	}
	want := `{"error":"` + ErrorStateUnavailable + `","message":"` + creds.ErrNoCredential.Error() + `"}`
	if string(body) != want {
		t.Errorf("the refusal body is %s, want today's %s (D4152)", body, want)
	}
	if !strings.Contains(s.logs.String(), poolAbsentWarn) {
		t.Errorf("the emptied pool's absent member was not named in the log: %s", s.logs.String())
	}
}
