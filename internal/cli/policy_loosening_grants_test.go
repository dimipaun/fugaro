package cli

//fugaro:labels unplaced

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

// policy_loosening_grants_test.go is the gate's half of N4: which members are
// the grants a publish hands a run (D2617), and the widenings beside them that
// wait for a terminal (D1542, D1552, reconciliation.md F24).
//
// The members are read one by one, because the gate's decision is this
// comparison and nothing else: `loosening()` is what makes the step one no plan
// gate judges (gateStep's ConvergeUnjudged), what refuses a coding agent's
// session, and what a run with no terminal leaves for the owner — unless the
// grants are the whole of it, which is the case a grant is published anyway.

// TestGrantMembersAreLoosening: every member of the cascade is a grant of the gate's own list, so a publish that adds one or
// rewrites it is a step a coding agent's session is refused and a managed
// project's --yes cannot make (D2617). A member this publish REMOVES is not one
// — it takes a grant away.
func TestGrantMembersAreLoosening(t *testing.T) {
	// One budget block on both sides of every case, so the ceilings this
	// comparison also reads are equal and what is left is the grants.
	budget := projectpolicy.Budget{Mode: policy.ModeEnforce, PerRunUSD: 5, MaxRunTokens: 100}
	cascade := func(c projectpolicy.Credentials) *projectpolicy.Policy {
		return &projectpolicy.Policy{Budget: budget, Credentials: &c}
	}
	yes, four, eight := true, 4, 8
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		want     []string
	}{
		{
			name: "a backoff member",
			old:  cascade(projectpolicy.Credentials{Backoff: &projectpolicy.Backoff{Initial: "1s", Cap: "30s"}}),
			new:  cascade(projectpolicy.Credentials{Backoff: &projectpolicy.Backoff{Initial: "2s", Cap: "30s"}}),
			want: []string{"credentials backoff.initial"},
		},
		{
			name: "D142's controls",
			old: cascade(projectpolicy.Credentials{
				StopAfterExhaustionPerWindow: &yes, ConcurrencyPerToken: &four,
			}),
			new: cascade(projectpolicy.Credentials{
				StopAfterExhaustionPerWindow: &yes, ConcurrencyPerToken: &eight,
			}),
			want: []string{"credentials concurrency_per_token"},
		},

		{
			name: "a member the publish removes is no grant",
			old:  cascade(projectpolicy.Credentials{Fallback: projectpolicy.FallbackAuto, WaitThreshold: "45s"}),
			new:  cascade(projectpolicy.Credentials{Fallback: projectpolicy.FallbackAuto}),
			// A retired member no classifier reads fails closed (D4845).
			want: []string{"credentials"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &policyMigration{node: tc.old, pub: &policyPublish{pol: tc.new}}
			var got []string
			for _, c := range m.loosening() {
				got = append(got, c.Member)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("loosening() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestFollowupWideningIsNotWaived: a widened follow-up trust is a loosening
// and not a grant, so neither waiver covers it — not grantOnly's, which is
// every door's, and not accountChoiceOnly's, which is the door the owner typed
// at their own terminal. A run with no terminal therefore leaves it for the
// owner (init_policy_migrate.go).
//
// The last case is the control the other three are read against: a craft grant
// alone is still waived, so a guard that stopped waiving anything fails here.
func TestFollowupWideningIsNotWaived(t *testing.T) {
	budget := projectpolicy.Budget{Mode: policy.ModeEnforce, PerRunUSD: 5}
	none := &projectpolicy.Policy{Budget: budget}
	trust := func(f config.Followup) *projectpolicy.Policy {
		return &projectpolicy.Policy{Budget: budget, Followup: &f}
	}
	for _, tc := range []struct {
		name                         string
		old, new                     *projectpolicy.Policy
		grantOnly, accountChoiceOnly bool
	}{
		{
			name: "the member created",
			old:  none,
			new:  trust(config.Followup{Trusted: []string{followupLocalTrusted}}),
		},
		{
			name: "an entry added",
			old:  trust(config.Followup{Trusted: []string{followupLocalTrusted}}),
			new:  trust(config.Followup{Trusted: []string{followupLocalTrusted, "100000002"}}),
		},
		{
			name: "public turned on",
			old:  trust(config.Followup{Trusted: []string{followupLocalTrusted}}),
			new:  trust(config.Followup{Trusted: []string{followupLocalTrusted}, AllowPublic: true}),
		},
		{
			name:      "a craft grant alone is still waived",
			old:       none,
			new:       &projectpolicy.Policy{Budget: budget, Credentials: &projectpolicy.Credentials{Backoff: &projectpolicy.Backoff{Initial: "2s", Cap: "30s"}}},
			grantOnly: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &policyMigration{node: tc.old, pub: &policyPublish{pol: tc.new}}
			loosening := m.loosening()
			if len(loosening) == 0 {
				t.Fatalf("nothing loosens, so no waiver is ever asked and the case proves nothing")
			}
			if got := m.grantOnly(loosening); got != tc.grantOnly {
				t.Errorf("grantOnly() = %v, want %v: %+v", got, tc.grantOnly, loosening)
			}
			if got := m.accountChoiceOnly(loosening); got != tc.accountChoiceOnly {
				t.Errorf("accountChoiceOnly() = %v, want %v: %+v", got, tc.accountChoiceOnly, loosening)
			}
		})
	}
}

// TestCeilingRaisedWithAGrantIsNotWaived: the waiver a grant gets is the grant
// and nothing else (D1542, D1552, F24). A publish that raises the project's
// ceiling in the same breath waits for a terminal, grant included, and --yes
// does not stand in.
//
// The grant alone is TestUpdatePolicyGrantStaysWaived's case, and the two
// together pin the condition: widen the waiver to cover a ceiling and this test
// fails, because the node moves.
func TestCeilingRaisedWithAGrantIsNotWaived(t *testing.T) {
	f := looserPublishFixture(t)
	setConfig(t, f, func(s string) string {
		return s + "pools:\n  - { name: acme-pool, members: [vertex], owner: owner@example.com }\n"
	})
	noTerminal(t)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a widening with no terminal stopped the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal") {
		t.Errorf("the widening was not left for the owner:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the 5 it carried", got)
	}
	if got := publishedPolicy(t, f).CraftPools; len(got) != 0 {
		t.Errorf("craft_pools = %+v, want the grant unpublished beside the ceiling", got)
	}

	// At a terminal the same publish writes both, with nothing typed.
	typed(t)
	termOut, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("the publish at a terminal was refused: %v\n%s", err, termOut)
	}
	if strings.Contains(termOut, "CONFIRM") {
		t.Errorf("the publish at a terminal asked for a typed name:\n%s", termOut)
	}
	if got := nodeCeiling(t, f); got != 7 {
		t.Errorf("the node's ceiling is %v at a terminal, want the file's 7", got)
	}
	if got := publishedPolicy(t, f).CraftPools; len(got) != 1 || got[0].Name != "acme-pool" {
		t.Errorf("craft_pools = %+v, want the grant the same publish carries", got)
	}
}

// TestUpdatePolicyGrantStaysWaived: a grant is published with no terminal, as
// the owner's own update publishes it; only a widening beside it waits.
func TestUpdatePolicyGrantStaysWaived(t *testing.T) {
	noTerminal(t)
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	rewriteProjectConfig(t, f, "pools:\n  - { name: acme-pool, members: [vertex], owner: owner@example.com }\n")
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true)
	if err != nil {
		t.Fatalf("a grant with no terminal was refused: %v\n%s", err, out)
	}
	if got := publishedPolicy(t, f).CraftPools; len(got) != 1 || got[0].Name != "acme-pool" {
		t.Errorf("craft_pools = %+v, want the grant published", got)
	}
	if strings.Contains(out, "a widening needs a terminal") {
		t.Errorf("a grant alone was left for the owner's update:\n%s", out)
	}
}

// TestLooseningWhyNamesARemovalAsAChange: a publish that only takes an account
// away is not said to loosen, and one that also gives access still is (#7348).
func TestLooseningWhyNamesARemovalAsAChange(t *testing.T) {
	node := func(accounts, members []string, users ...string) *projectpolicy.Policy {
		p := &projectpolicy.Policy{Accounts: map[string]projectpolicy.Account{}}
		var chain []routing.Source
		for _, a := range accounts {
			p.Accounts[a] = projectpolicy.Account{AllowDataTo: []string{"acme/app"}}
			chain = append(chain, routing.Source{Kind: routing.KindPool, Pool: a})
		}
		p.CraftPools = []config.Pool{{Name: "paid", Members: members, AllowedUsers: users}}
		p.ModelRouting = &projectpolicy.ModelRouting{Entries: routing.Table{{Match: "claude-*", Chain: chain}}, Pools: p.CraftPools}
		return p
	}
	both, one := []string{"team-a", "team-b"}, []string{"team-b"}
	narrowed := node(both, both)
	narrowed.ModelRouting.Entries = append(narrowed.ModelRouting.Entries, routing.Entry{Match: "claude-opus-*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "team-a"}}})
	staged := func(p *projectpolicy.Policy, def, review string) *projectpolicy.Policy {
		p.DefaultClaudeAccount = def
		if review != "" {
			p.ClaudeAccountStages = map[string]string{"review": review}
		}
		return p
	}
	keyed := func(p *projectpolicy.Policy, names ...string) *projectpolicy.Policy {
		for _, n := range names {
			p.Accounts[n] = projectpolicy.Account{AllowDataTo: []string{"acme/app"}}
		}
		return p
	}
	wide := func(p *projectpolicy.Policy) *projectpolicy.Policy {
		p.Accounts["team-b"] = projectpolicy.Account{AllowDataTo: []string{"acme/app", "acme/other"}}
		return p
	}
	withThird := func(p *projectpolicy.Policy, reach []string) *projectpolicy.Policy {
		p.Accounts["team-c"] = projectpolicy.Account{AllowDataTo: reach}
		return staged(p, "team-b", "team-c")
	}
	third := func(reach ...string) *projectpolicy.Policy { return withThird(node(both, both), reach) }
	thirdLeft := func(reach ...string) *projectpolicy.Policy { return withThird(node(one, one), reach) }
	twin := node(both, both)
	twin.ModelRouting.Entries = append(twin.ModelRouting.Entries, twin.ModelRouting.Entries[0])
	reordered := node(both, both)
	slices.Reverse(reordered.ModelRouting.Entries[0].Chain)
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		loosens  bool
	}{
		{"an account removed beside another default", staged(node(both, both), "team-b", ""), staged(node(one, one), "team-b", ""), false},
		{"an account removed beside a third a stage names, no wider", third("acme/app"), thirdLeft("acme/app"), false},
		{"an account removed beside a third a stage names, wider", third("acme/app", "acme/other"), thirdLeft("acme/app", "acme/other"), true},
		{"an account removed beside a third with no entry", staged(node(both, both), "team-b", "team-c"), staged(node(one, one), "team-b", "team-c"), true},
		{"an account removed beside another default a stage names too", staged(node(both, both), "team-b", "team-b"), staged(node(one, one), "team-b", "team-b"), false},
		{"an account removed with a limit its project's default lacks", staged(wide(node(both, both)), "team-b", ""), staged(wide(node(one, one)), "team-b", ""), true},
		{"an account removed beside a default with no entry", staged(node(both, both), "team-c", ""), staged(node(one, one), "team-c", ""), true},
		{"an account removed beside another stage account", staged(node(both, both), "", "team-b"), staged(node(one, one), "", "team-b"), true},
		{"an account removed beside the unnamed default", staged(node(both, both), "default", ""), staged(node(one, one), "default", ""), false},
		{"a project key removed beside another default", staged(keyed(node(both, both), config.AnthropicKeyAccount, config.ProviderKeyAccount, "team-b"), "team-b", ""), staged(keyed(node(one, one), "team-a"), "team-b", ""), false},
		{"the default account removed beside another default", staged(keyed(node(both, both), "team-a", config.DefaultClaudeAccount), "team-b", ""), staged(keyed(node(one, one), "team-a"), "team-b", ""), false},
		{"an account removed beside a stage on the default", staged(node(both, both), "team-b", config.DefaultClaudeAccount), staged(node(one, one), "team-b", config.DefaultClaudeAccount), false},
		{"an account removed beside a stage on the default and another", staged(node(both, both), config.DefaultClaudeAccount, "team-b"), staged(node(one, one), config.DefaultClaudeAccount, "team-b"), true},
		{"an account removed that a stage still names", staged(node(both, both), "", "team-a"), staged(node(one, one), "", "team-a"), false},
		{"one of two entries with one match removed", twin, node(both, both), true},
		{"a chain reordered", node(both, both), reordered, true},
		{"a pool's members reordered", node(both, both), node(both, []string{"team-b", "team-a"}), true},
		{"an account removed", node(both, both), node(one, one), false},
		{"an account added", node(one, one), node(both, both), true},
		{"an account swapped", node([]string{"team-a"}, one), node(one, one), true},
		{"a narrower routing entry removed", narrowed, node(both, both), true},
		{"a pool's user list dropped with a member", node(both, both, "a@example.com"), node(both, one), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &policyMigration{node: tc.old, pub: &policyPublish{pol: tc.new}}
			loosening := m.loosening()
			if len(loosening) == 0 {
				t.Fatal("the publish no longer waits for a terminal")
			}
			got := m.looseningWhy(loosening)
			if strings.Contains(got, "loosens") != tc.loosens {
				t.Errorf("looseningWhy() = %q, want loosens %v", got, tc.loosens)
			}
			if !tc.loosens && got != "policy changes: pool paid, accounts, model_routing" {
				t.Errorf("looseningWhy() = %q", got)
			}
		})
	}
}

// TestLooseningWhyOfANewOrder: a new order loosens only where it can put a paid
// key, or somebody else's subscription, ahead of what stood before it. The gate
// waits on the same members either way (#7431, #7592).
func TestLooseningWhyOfANewOrder(t *testing.T) {
	launcher := routing.Source{Kind: routing.KindLauncherPool}
	paid := routing.Source{Kind: routing.KindAnthropic}
	vertex := routing.Source{Kind: routing.KindVertex}
	pool := func(name string) routing.Source { return routing.Source{Kind: routing.KindPool, Pool: name} }
	down := routing.Source{Kind: routing.KindPool, Pool: "subs", Model: "claude-haiku-4-5"}
	node := func(members []string, chain ...routing.Source) *projectpolicy.Policy {
		pools := []config.Pool{{Name: "subs", LegacyOpen: true, Members: []string{"a"}}, {Name: "spare", LegacyOpen: true, Members: []string{"b"}}, {Name: "keyed", LegacyOpen: true, Members: []string{"b", "key"}}, {Name: "walked", Members: members},
			{Name: "sams", Owner: "sam@example.com", Members: []string{"a"}}, {Name: "alexs", Owner: "alex@example.com", Members: []string{"b"}}}
		return &projectpolicy.Policy{
			CraftCredentials: []config.Credential{{Name: "a", Type: config.CredentialTypeClaudeOAuth}, {Name: "b", Type: config.CredentialTypeClaudeOAuth}, {Name: "key", Type: config.CredentialTypeAnthropic}},
			CraftPools:       pools,
			ModelRouting:     &projectpolicy.ModelRouting{Entries: routing.Table{{Match: "claude-*", Chain: chain}}, Pools: pools},
		}
	}
	chain := func(s ...routing.Source) *projectpolicy.Policy { return node(nil, s...) }
	members := func(m ...string) *projectpolicy.Policy { return node(m, launcher) }
	// principal writes who a pool belongs to, which only model_routing carries.
	principal := func(p *projectpolicy.Policy, name, kind string) *projectpolicy.Policy {
		p.ModelRouting.Pools = slices.Clone(p.ModelRouting.Pools)
		i := slices.IndexFunc(p.ModelRouting.Pools, func(q config.Pool) bool { return q.Name == name })
		p.ModelRouting.Pools[i].Principal = &config.PoolPrincipal{Kind: kind, ID: "1234567890"}
		return p
	}
	// keyIn writes the members of spare in model_routing alone: the two lists disagree.
	keyIn := func(p *projectpolicy.Policy, m ...string) *projectpolicy.Policy {
		p.ModelRouting.Pools = slices.Clone(p.ModelRouting.Pools)
		p.ModelRouting.Pools[1].Members = m
		return p
	}
	craftKey := func(p *projectpolicy.Policy) *projectpolicy.Policy {
		p = keyIn(p, "b")
		p.CraftPools[1].Members = []string{"b", "key"}
		return p
	}
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		loosens  bool
	}{
		{"the paid key to last", chain(paid, launcher, pool("subs")), chain(launcher, pool("subs"), paid), false},
		{"the paid key to first", chain(launcher, pool("subs"), paid), chain(paid, launcher, pool("subs")), true},
		{"the paid key one step up", chain(launcher, pool("subs"), paid), chain(launcher, paid, pool("subs")), true},
		{"two shared pools swapped", chain(pool("subs"), pool("spare"), paid), chain(pool("spare"), pool("subs"), paid), false},
		{"a shared pool with a key moved up", chain(pool("subs"), pool("keyed")), chain(pool("keyed"), pool("subs")), true},
		{"a pool nobody declares moved up", chain(pool("subs"), pool("gone")), chain(pool("gone"), pool("subs")), true},
		{"two paid keys swapped", chain(paid, vertex), chain(vertex, paid), true},
		{"a shared pool ahead of the launcher's", chain(launcher, pool("subs")), chain(pool("subs"), launcher), true},
		{"the launcher's pool ahead of a shared one", chain(pool("subs"), launcher), chain(launcher, pool("subs")), false},
		{"the launcher's pool ahead of a person's", chain(pool("sams"), launcher), chain(launcher, pool("sams")), false},
		{"the launcher's pool to first where theirs may hold a key", principal(chain(pool("subs"), launcher), "keyed", config.PrincipalProject), principal(chain(launcher, pool("subs")), "keyed", config.PrincipalProject), true},
		{"a shared pool ahead of the launcher's where theirs may hold a key", principal(chain(launcher, pool("subs")), "keyed", config.PrincipalProject), principal(chain(pool("subs"), launcher), "keyed", config.PrincipalProject), true},
		{"a person's pool ahead of the project's", chain(pool("subs"), pool("sams")), chain(pool("sams"), pool("subs")), true},
		{"a person's pool open to all ahead of the project's", principal(chain(pool("subs"), pool("spare")), "spare", config.PrincipalPerson), principal(chain(pool("spare"), pool("subs")), "spare", config.PrincipalPerson), true},
		{"a person's pool ahead of a project's with a key", chain(pool("keyed"), pool("sams")), chain(pool("sams"), pool("keyed")), true},
		{"a person's pool ahead of the launcher's", chain(launcher, pool("sams")), chain(pool("sams"), launcher), true},
		{"a person's pool ahead of another's", chain(pool("sams"), pool("alexs")), chain(pool("alexs"), pool("sams")), true},
		{"a person's pool ahead of the paid key", chain(paid, pool("sams")), chain(pool("sams"), paid), false},
		{"the project's pool ahead of a person's", chain(pool("sams"), pool("subs")), chain(pool("subs"), pool("sams")), false},
		{"a pool craft_pools alone lists a key in moved up", craftKey(chain(pool("subs"), pool("spare"))), craftKey(chain(pool("spare"), pool("subs"))), true},
		{"a pool model_routing alone lists a key in moved up", keyIn(chain(pool("subs"), pool("spare")), "b", "key"), keyIn(chain(pool("spare"), pool("subs")), "b", "key"), false},
		{"a downgrade moved down", chain(down, pool("spare")), chain(pool("spare"), down), true},
		{"a source added beside a new order", chain(paid, launcher), chain(launcher, pool("subs"), paid), true},
		{"subscriptions of a pool reordered", members("a", "b"), members("b", "a"), false},
		{"a pool's key to last", members("key", "a"), members("a", "key"), false},
		{"a pool's key to first", members("a", "key"), members("key", "a"), true},
		{"a pool's member of no known type to first", members("a", "vertex"), members("vertex", "a"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &policyMigration{node: tc.old, pub: &policyPublish{pol: tc.new}}
			loosening := m.loosening()
			want := "model_routing"
			if tc.old.CraftPools[3].Members != nil {
				want = "craft_pools walked"
			}
			if got := policyCeilingNames(loosening); got != want {
				t.Fatalf("the gate waits on %q, want %q", got, want)
			}
			if got := m.looseningWhy(loosening); strings.Contains(got, "loosens") != tc.loosens {
				t.Errorf("looseningWhy() = %q, want loosens %v", got, tc.loosens)
			}
		})
	}
}

// TestRemovingAnAccountIsGatedWhateverItsWording: which default stands beside a
// removed account decides the words only. The same members wait for a terminal
// and neither waiver covers them (#7431).
func TestRemovingAnAccountIsGatedWhateverItsWording(t *testing.T) {
	for _, def := range []string{"", config.DefaultClaudeAccount, "team-b"} {
		node := func(accounts ...string) *projectpolicy.Policy {
			p := &projectpolicy.Policy{DefaultClaudeAccount: def, Accounts: map[string]projectpolicy.Account{}}
			for _, a := range accounts {
				p.Accounts[a] = projectpolicy.Account{AllowDataTo: []string{"acme/app"}}
			}
			return p
		}
		m := &policyMigration{node: node("team-a", "team-b"), pub: &policyPublish{pol: node("team-b")}}
		loosening := m.loosening()
		if got := policyCeilingNames(loosening); got != "accounts" {
			t.Errorf("default %q: the gate waits on %q, want accounts", def, got)
		}
		if m.grantOnly(loosening) || m.accountChoiceOnly(loosening) {
			t.Errorf("default %q: the removal is waived", def)
		}
	}
}
