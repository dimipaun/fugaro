package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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

// TestGrantMembersAreLoosening: every member of the cascade and every grade's
// access is a grant of the gate's own list, so a publish that adds one or
// rewrites it is a step a coding agent's session is refused and a managed
// project's --yes cannot make (D2617). A member this publish REMOVES is not one
// — it takes a grant away — and neither is a grade's model, which decides what
// a rung runs and not whose credential it spends.
func TestGrantMembersAreLoosening(t *testing.T) {
	// One budget block on both sides of every case, so the ceilings this
	// comparison also reads are equal and what is left is the grants.
	budget := projectpolicy.Budget{Mode: policy.ModeEnforce, PerRunUSD: 5, MaxRunTokens: 100}
	none := &projectpolicy.Policy{Budget: budget}
	cascade := func(c projectpolicy.Credentials) *projectpolicy.Policy {
		return &projectpolicy.Policy{Budget: budget, Credentials: &c}
	}
	grades := func(g config.ModelGrades) *projectpolicy.Policy {
		return &projectpolicy.Policy{Budget: budget, ModelGrades: &g}
	}
	grade := func(model, access string) *config.Craft {
		return &config.Craft{Model: model, Access: access}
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
			name: "a grade's access the node does not carry",
			old:  none,
			new:  grades(config.ModelGrades{Strong: grade("claude-opus-5-5", "acme-pool")}),
			want: []string{"model_grades strong.access"},
		},
		{
			name: "a grade's access that moves",
			old:  grades(config.ModelGrades{Strong: grade("claude-opus-5-5", "acme-main")}),
			new:  grades(config.ModelGrades{Strong: grade("claude-opus-5-5", "acme-pool")}),
			want: []string{"model_grades strong.access"},
		},
		{
			name: "a member the publish removes is no grant",
			old:  cascade(projectpolicy.Credentials{Fallback: projectpolicy.FallbackAuto, WaitThreshold: "45s"}),
			new:  cascade(projectpolicy.Credentials{Fallback: projectpolicy.FallbackAuto}),
		},
		{
			name: "a grade's model is not a grant",
			old:  grades(config.ModelGrades{Strong: grade("claude-sonnet-5", "acme-main")}),
			new:  grades(config.ModelGrades{Strong: grade("claude-opus-5-5", "acme-main")}),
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
			new:       &projectpolicy.Policy{Budget: budget, ModelGrades: &config.ModelGrades{Strong: &config.Craft{Model: "claude-opus-5-5", Access: "acme-pool"}}},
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
