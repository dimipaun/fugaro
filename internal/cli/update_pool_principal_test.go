package cli

//fugaro:labels init

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// rktShape is what 0.42.2's `accounts add` left: a subscription token and its
// pool of one with no owner, principal or allowed users, beside an owned pool
// the routing table names.
const rktShape = "credentials:\n" +
	"  - { name: team-a, type: claude-oauth }\n" +
	"  - { name: rkt, type: claude-oauth }\n" +
	"pools:\n" +
	"  - { name: team, members: [team-a], owner: owner@example.com }\n" +
	"  - { name: rkt, members: [rkt] }\n" +
	"model_routing:\n" +
	"  - match: claude-*\n" +
	"    chain:\n" +
	"      - {kind: launcher-pool}\n" +
	"      - {kind: pool, pool: team}\n"

// TestUpdateGivesAnOwnerlessPoolOfOneTheProjectPrincipal: the 0.42.2 shape
// converges under the policy stage with no other step, the file keeps the
// repair, and a second run writes nothing.
func TestUpdateGivesAnOwnerlessPoolOfOneTheProjectPrincipal(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, rktShape)
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the rkt shape did not converge: %v\n%s", err, out)
	}
	if !strings.Contains(out, "pool rkt is the project's now") {
		t.Errorf("the update did not say the pool is served to every run:\n%s", out)
	}
	pool, ok := publishedCraftPool(t, publishedPolicy(t, f), "rkt")
	if !ok || !pool.LegacyOpen || pool.Owner != "" {
		t.Fatalf("craft_pools rkt = %+v (held %v), want an ownerless legacy_open pool\n%s", pool, ok, out)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if p := lc.Pools[1]; p.Principal == nil || p.Principal.Kind != config.PrincipalProject || p.Principal.ID != "aurora" {
		t.Errorf("the file's pool rkt = %+v, want the project principal", p)
	}

	again := newMigrationRig(t, f, &initOptions{})
	out, err = again.apply(t, true)
	if err != nil {
		t.Fatalf("the second update refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "pool rkt is the project's now") {
		t.Errorf("the second update repaired the pool again:\n%s", out)
	}
}

// TestUpdateLeavesAnOwnedPoolAlone: a pool with an owner, a pool with more
// than one member and a pool not named after its member are not the 0.42.2
// shape, and the repair does not touch them.
func TestUpdateLeavesAnOwnedPoolAlone(t *testing.T) {
	lc := &localcfg.Config{Name: "aurora"}
	lc.Credentials = []config.Credential{
		{Name: "rkt", Type: config.CredentialTypeClaudeOAuth},
		{Name: "two", Type: config.CredentialTypeClaudeOAuth},
		{Name: "key", Type: config.CredentialTypeAnthropic},
		{Name: "users", Type: config.CredentialTypeClaudeOAuth},
		{Name: "robot", Type: config.CredentialTypeClaudeOAuth},
	}
	lc.Pools = []config.Pool{
		{Name: "rkt", Members: []string{"rkt"}, Owner: "owner@example.com"},
		{Name: "two", Members: []string{"two", "rkt"}},
		{Name: "other", Members: []string{"two"}},
		{Name: "key", Members: []string{"key"}},
		{Name: "users", Members: []string{"users"}, AllowedUsers: []string{"owner@example.com"}},
		{Name: "robot", Members: []string{"robot"}, Principal: &config.PoolPrincipal{Kind: config.PrincipalServiceAccount, ID: "runner@proj-1234.iam.gserviceaccount.com"}},
	}
	if next, given := givePoolsOfOneTheProject(lc, nil); len(given) > 0 || next != lc {
		t.Errorf("the repair touched %v", given)
	}
	lc.Pools[0].Owner = ""
	node := &projectpolicy.Policy{CraftPools: []config.Pool{{Name: "rkt", Members: []string{"rkt"}, Owner: "owner@example.com"}}}
	if _, given := givePoolsOfOneTheProject(lc, node); len(given) > 0 {
		t.Errorf("the repair took a pool the node publishes with an owner: %v", given)
	}
	next, given := givePoolsOfOneTheProject(lc, nil)
	if len(given) != 1 || given[0] != "rkt" || lc.Pools[0].Principal != nil || next.Pools[0].Principal == nil {
		t.Errorf("given %v, want rkt alone on a copy of the config", given)
	}
}

// TestUpdateWritesNoPoolPrincipalWithoutAPublish: a run that built no publish
// (a re-seed carrying only a migration) leaves the file's pool as it is, so the
// file never takes the principal before the node does.
func TestUpdateWritesNoPoolPrincipalWithoutAPublish(t *testing.T) {
	f := newProjectFixture(t, rktShape)
	before := readFileString(t, f.path)
	m := &policyMigration{path: f.path, poolsGiven: []string{"rkt"}}
	var out strings.Builder
	if err := m.writeLocalPoolPrincipals(NewRootCmd()); err != nil {
		t.Fatal(err)
	}
	m.printPoolsGiven(&out)
	if got := readFileString(t, f.path); got != before {
		t.Errorf("the file took the principal with no publish built:\n%s", got)
	}
	if out.Len() > 0 {
		t.Errorf("the line was printed with no publish built: %s", out.String())
	}
}
