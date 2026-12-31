package cli

//fugaro:labels accounts

// accounts_rm_test.go is `fugaro accounts rm`'s world, built on the same rig
// `accounts add` runs in: the accounts these tests remove are ones the add half
// of the pair made, so what they read is the state that command leaves rather
// than a fixture written to look like it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// TestAccountsRmRemovesTheDeclaration is spec §4 step 2's
// first half, and it is the pair of edits this command's local-config side is:
// the name leaves the profile's list, and the declaration leaves the
// claude_accounts block. Both through internal/yamledit, so the file that is
// left is the file a person would have written by hand.
var realEmptyPoolHold = emptyPoolHold

// openEmptyPoolHold is for the rm rig: its add writes a pool of one, so nearly
// every removal empties a pool.
func openEmptyPoolHold(t *testing.T) {
	t.Helper()
	old := emptyPoolHold
	emptyPoolHold = func(context.Context, *localcfg.Config) string { return "" }
	t.Cleanup(func() { emptyPoolHold = old })
}

// askTheRealPoolHold undoes it for a test of the hold itself.
func askTheRealPoolHold(t *testing.T) {
	t.Helper()
	old := emptyPoolHold
	emptyPoolHold = realEmptyPoolHold
	t.Cleanup(func() { emptyPoolHold = old })
}

func TestAccountsRmRemovesTheDeclaration(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")

	out := r.rm(t, "team-a")

	lc := r.addLocal(t)
	if _, ok := lc.ClaudeAccounts["team-a"]; ok {
		t.Errorf("claude_accounts.team-a is still declared: %v", slices.Sorted(maps.Keys(lc.ClaudeAccounts)))
	}
	if got := accountsAddRow(t, out, "account"); !strings.Contains(got, "claude_accounts.team-a removed") {
		t.Errorf("the block's account line reads %q, want the declaration it removed named", got)
	}
	// The file it wrote is the config its own reader loads, which is the state
	// the refusal above is about not breaking.
	if _, err := localcfg.Load(r.cfg); err != nil {
		t.Fatalf("the config this command wrote does not load: %v", err)
	}
}

// accountsRmDeclaredLocal is an account declared with its allow list and no
// profile listing it: the state `accounts add` leaves when the profile entry is
// taken away first (accountsRmLocalShared's own removal order), and the only
// world `accounts rm` reaches its declaration in.
const accountsRmDeclaredLocal = addRigLocal + `claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
`

// TestAccountsRmRefusesUnmanaged: D2217's fence on this command (T7b). A
// removal takes an account's declaration, its allow list and the secret behind
// it out of the project, so a project that is not managed is refused before
// the walk and before anything is written — at the access gate every
// project-level write of this tree opens, which is the fence, and in the one
// sentence it writes. What refuses is the project and not the session: this
// runs at the owner's own terminal, and
// TestAccountsRmRefusesAnAgentSession beside it is the session's own fence.
func TestAccountsRmRefusesUnmanaged(t *testing.T) {
	r := newManagedAddRig(t, accountsRmDeclaredLocal, addMarksNone)
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account of a project that is not managed was removed:\n%s", out)
	}
	checkFenceRefusal(t, err, "accounts rm")
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("a refused removal changed the file:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("a refused removal deleted %v", got)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("an unmanaged project filed %+v, want no record at all (D1025)", recs)
	}
}

// The same refusal on the installation whose config names no budget database,
// where the access gate cannot judge anything: the fence is asked by this
// command itself (runAccountsRm), so the removal is refused in the fence's own
// sentence, with the file and the secret exactly as they were. Left to the
// gates, this state writes the removal, meets the fence at the delete below,
// puts the file back and wraps a delete that failed around the fence's
// sentence — a deletion nobody asked about, and a config written and rolled
// back on the way.
func TestAccountsRmRefusesUnmanagedWithoutABudgetURL(t *testing.T) {
	r := newManagedAddRig(t, accountsRmDeclaredLocal, addMarksNone)
	withoutABudgetURL(t, r.cfg)
	before := readFileString(t, r.cfg)

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("the account of a project that is not managed was removed:\n%s", out)
	}
	checkFenceRefusal(t, err, "accounts rm")
	// And it is the fence's own sentence rather than one about a delete:
	// without the fence here this state writes the removal, meets the fence at
	// the delete, puts the file back and reports the delete — a sentence about
	// the wrong thing.
	if said := err.Error(); !strings.HasPrefix(said, initProject+" is not managed") {
		t.Errorf("the refusal is not the fence's own sentence:\n%s", said)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("a refused removal changed the file:\n%s", after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("a refused removal deleted %v", got)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("an unmanaged project filed %+v, want no record at all (D1025)", recs)
	}
}

// TestAccountsRmRemovesTheDefinitionAndItsAllowListEntry is G9's second red
// step (D1172, spec §3.3): the removal takes the account's definition and the
// `claude_accounts.NAME.allow_data_to` entry written inside it, so no allow
// list outlives the account it was written for — which is D1172's cost of the
// alternative stated as a test. The entry is a fact of the block and not a
// second edit, so what makes the claim true is the pair: the file holds no
// `claude_accounts` block at all afterwards, and the sentence printed before it
// goes names the list it took away.
//
// TestAccountsRmRemovesTheDeclaration beside it is A4's own
// removal; this is the allow-list half, and the sentence is where it is read.
func TestAccountsRmRemovesTheDefinitionAndItsAllowListEntry(t *testing.T) {
	typed(t) // the publish loosens, so it needs a terminal (D4845)
	r := newAddRigWith(t, accountsRmDeclaredLocal)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if lc := r.addLocal(t); len(lc.ClaudeAccounts) != 0 {
		t.Errorf("claude_accounts is %v after the removal, want the block gone with its entry", lc.ClaudeAccounts)
	}
	if file := readFileString(t, r.cfg); strings.Contains(file, "claude_accounts") {
		t.Errorf("the file keeps a claude_accounts block no account is defined in:\n%s", file)
	}
	if !strings.Contains(out, "remove claude_accounts.team-a") {
		t.Errorf("the sentence does not name the entry it takes away:\n%s", out)
	}
	if got := accountsAddRow(t, out, "account"); !strings.Contains(got, "claude_accounts.team-a removed") || strings.Contains(got, "allow_data_to") {
		t.Errorf("the block's account line reads %q, want the entry removed and no list named", got)
	}
	// The credential behind the entry is addressed in the same run: an
	// allow-list entry outliving its account is the state D1172's alternative
	// would leave, and a secret outliving it is the same hole with a price on
	// it. This fixture declares the account by hand, so the store answers that
	// the secret is already gone — which is the goal state, and the block says
	// which secret it was about either way.
	if got := accountsAddRow(t, out, "secret"); !strings.Contains(got, id) {
		t.Errorf("the block's secret line reads %q, want the secret %s named", got, id)
	}
	if _, err := localcfg.Load(r.cfg); err != nil {
		t.Fatalf("the config this command wrote does not load: %v", err)
	}
}

// accountsRmTypedCraftLocal is the same entry named by a craft alone.
const accountsRmTypedCraftLocal = addRigLocal + `
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
credentials:
  - name: team-a
    type: claude-oauth
crafts:
  coder:
    model: deepseek-v4-1
    access: team-a
`

// accountsRmTypedPoolOfOneLocal is the same entry as the whole of a pool's
// membership: the pool has no member left when the entry goes, so it goes with
// it (accountsRmPoolMember).
const accountsRmTypedPoolOfOneLocal = accountsRmTypedCraftLocal + `
pools:
  - name: paid
    members:
      - team-a
`

// TestAccountsRmTakesTheTypedEntryWithTheAccount is the other end of `accounts
// add --type`: the entry in the credentials block the account was declared with
// goes in the same removal as the declaration, so the pair add-then-rm leaves
// the file as it found it. An entry left behind is not inert — no profile, no
// secret and no job back it, while a pool of this very file is still admitted
// to name it — which is the state `accounts add --type`'s own refusal exists to
// keep out of a file (accounts_add.go).
func TestAccountsRmTakesTheTypedEntryWithTheAccount(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a", "--type", "claude-oauth")
	lc := r.addLocal(t)
	assertPoolMemberAdmitted(t, lc, "team-a", true)

	out := r.rm(t, "team-a")

	if got := r.addLocal(t).Credentials; len(got) != 0 {
		t.Errorf("credentials.team-a is still declared after the removal: %v", got)
	}
	if strings.Contains(readFileString(t, r.cfg), "credentials:") {
		t.Errorf("the file keeps a credentials block no entry is left in:\n%s", readFileString(t, r.cfg))
	}
	if !strings.Contains(out, "remove credentials.team-a (the typed entry the account was declared with)") {
		t.Errorf("the sentence does not name the typed entry it removed:\n%s", out)
	}
	if got := accountsAddRow(t, out, "account"); !strings.Contains(got, "credentials.team-a") {
		t.Errorf("the block's account line reads %q, want the typed entry it removed named", got)
	}
	assertPoolMemberAdmitted(t, r.addLocal(t), "team-a", false)
	// The file it left is the config its own reader loads, which is what the
	// pool above is judged by: the loader refuses a member no block defines.
	if _, err := localcfg.Load(r.cfg); err != nil {
		t.Fatalf("the config this command wrote does not load: %v", err)
	}
}

// TestAccountsRmDropsTheMemberFromAPoolThatKeepsOthers: every pool that keeps
// another member loses the account and nothing else (D5113), in the file and on
// the node, and only a pool the account empties is recorded as removed.
func TestAccountsRmDropsTheMemberFromAPoolThatKeepsOthers(t *testing.T) {
	typed(t) // the publish loosens, so it needs a terminal (D4845)
	r := newAddRigWith(t, poolCheckLocal+`  - name: spare
    owner: test@example.com
    members: # the order is walked
      - team-c
      - team-a
      - team-b
crafts:
  coder:
    access: paid
`)
	r.add(t, "team-a")
	id := accountsRmSeedBundle(t, r, config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b"))
	secret := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	_, next, _, err := accountsRmResolve(r.cfg, r.addLocal(t), "team-a", []byte(readFileString(t, r.cfg)))
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse(next)
	if err != nil {
		t.Fatal(err)
	}
	if lc.NodeRemovals == nil || len(lc.NodeRemovals.Pools) != 0 {
		t.Errorf("node_removals = %+v, want the credential recorded and no pool that stays", lc.NodeRemovals)
	}

	out := r.rm(t, "team-a")

	want := map[string][]string{"paid": {"team-b"}, "spare": {"team-c", "team-b"}}
	lc = r.addLocal(t)
	node := &localcfg.Config{Pools: r.policy(t).CraftPools}
	for name, members := range want {
		for where, held := range map[string]*localcfg.Config{"file": lc, "node": node} {
			if p, _ := accountsPoolOf(held, name); !slices.Equal(p.Members, members) {
				t.Errorf("%s: pools.%s.members = %v, want %v", where, name, p.Members, members)
			}
		}
		if s := fmt.Sprintf("remove team-a from pools.%s.members (keeps %s)", name, strings.Join(members, ", ")); !strings.Contains(out, s) {
			t.Errorf("the sentence does not say %q:\n%s", s, out)
		}
	}
	if got := lc.Crafts.Of(config.CraftCoder).Access; got != "paid" {
		t.Errorf("crafts.coder.access = %q, want the pool that stays", got)
	}
	if _, ok := lc.ClaudeAccounts["team-a"]; ok {
		t.Error("claude_accounts.team-a is still declared")
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{secret}) {
		t.Errorf("the secret deletes were %v, want %s", got, secret)
	}
	if got := accountsRmBundleNames(t, r, id); slices.Contains(got, config.ClaudeAccountSecret("team-a")) {
		t.Errorf("the bundle still holds the account: %v", got)
	}
}

// TestAccountsRmOfTheLastAccountLeavesThePool: the pool stays with no members
// key, in no record, and the run says where its runs go (D5131).
func TestAccountsRmOfTheLastAccountLeavesThePool(t *testing.T) {
	openEmptyPoolHold(t)
	typed(t) // the publish loosens, so it needs a terminal (D4845)
	r := newAddRigWith(t, accountsRmTypedPoolOfOneLocal+"    owner: test@example.com\n")

	out := r.rm(t, "team-a")

	lc := r.addLocal(t)
	if p, ok := accountsPoolOf(lc, "paid"); !ok || len(p.Members) != 0 {
		t.Errorf("pools.paid = %+v (declared %v), want it left with no member", p, ok)
	}
	if lc.NodeRemovals != nil && slices.Contains(lc.NodeRemovals.Pools, "paid") {
		t.Errorf("pools.paid was recorded as removed: %+v", lc.NodeRemovals)
	}
	if !strings.Contains(out, "remove team-a from pools.paid.members (the pool stays, empty)") {
		t.Errorf("the sentence does not say the pool stays:\n%s", out)
	}
	p, ok := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "paid")
	if !ok || len(p.Members) != 0 {
		t.Errorf("the published pool is %+v (held %v), want it empty", p, ok)
	}
}

// TestAccountsRmKeepsAnAccessToThePoolOfItsName: the access means the pool,
// which stays.
func TestAccountsRmKeepsAnAccessToThePoolOfItsName(t *testing.T) {
	r := newAddRigWith(t, accountsRmTypedCraftLocal+"pools:\n  - name: team-a\n    owner: test@example.com\n    members:\n      - team-a\n")

	_, _, after, err := accountsRmResolve(r.cfg, r.addLocal(t), "team-a", []byte(readFileString(t, r.cfg)))

	if err != nil {
		t.Fatal(err)
	}
	if got := after.Crafts.Of(config.CraftCoder).Access; got != "team-a" {
		t.Errorf("crafts.coder.access = %q, want the pool it names", got)
	}
}

// TestAccountsRmOfARoutedPoolsLastAccount: a route to the pool is no refusal
// (D5126); the warning names where its runs go now.
func TestAccountsRmOfARoutedPoolsLastAccount(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckRouted)
	r.add(t, "team-a")

	out := r.rm(t, "team-a")

	if p, ok := accountsPoolOf(r.addLocal(t), "paid"); !ok || len(p.Members) != 0 {
		t.Errorf("pools.paid = %+v (declared %v), want it left with no member", p, ok)
	}
	if want := "warning: pool paid is empty: no source is left for claude-*"; !strings.Contains(out, want) {
		t.Errorf("the run does not say %q:\n%s", want, out)
	}
	if got := r.sm.Deleted(); len(got) != 1 {
		t.Errorf("the secret deletes were %v, want the account's own", got)
	}
}

// accountsRmRefusedWhole runs a removal that must refuse, and checks the bundle,
// the file and the secret are what they were.
func accountsRmRefusedWhole(t *testing.T, r *addRig, id, want string) {
	t.Helper()
	container := gcp.ProjectSecretID("aurora", config.CredentialValueSecret(r.addLocal(t).Credentials, "team-a"))
	value := bytes.Clone(r.sm.Latest(container))
	if len(value) == 0 {
		t.Fatalf("%s holds no value, so a refused delete would prove nothing", container)
	}
	file, bundle := readFileString(t, r.cfg), bytes.Clone(r.sm.Latest(id))

	out, errOut, err := executeStdin(t, "", "accounts", "rm", "team-a")

	if err == nil {
		t.Errorf("the removal was not refused:\n%s%s", out, errOut)
	} else if !strings.Contains(err.Error(), want) || strings.Count(err.Error(), "nothing was written") != 1 {
		t.Errorf("the refusal does not say %q, once nothing was written: %v", want, err)
	}
	if got := readFileString(t, r.cfg); got != file {
		t.Errorf("the config changed:\n%s", got)
	}
	if !bytes.Equal(r.sm.Latest(id), bundle) {
		t.Errorf("the bundle changed: it holds %v", accountsRmBundleNames(t, r, id))
	}
	if got := r.sm.Deleted(); len(got) != 0 || !bytes.Equal(r.sm.Latest(container), value) {
		t.Errorf("the secret did not survive: deleted %v", got)
	}
}

// accountsRmLateRig is team-a added to local, with a bundle that holds it.
func accountsRmLateRig(t *testing.T, local string) (*addRig, string) {
	t.Helper()
	r := newAddRigWith(t, local)
	r.sm.AllowAccess()
	r.add(t, "team-a")
	return r, accountsRmSeedBundle(t, r, config.ClaudeAccountSecret("team-a"), config.ClaudeAccountSecret("team-b"))
}

// TestAccountsRmDeletesNothingOnALateRefusal: what would refuse after the delete
// is asked before it (D5131).
func TestAccountsRmDeletesNothingOnALateRefusal(t *testing.T) {
	t.Run("a conflict in the project document", func(t *testing.T) {
		typed(t)
		r, id := accountsRmLateRig(t, poolCheckLocal)
		accountsRmConflict(t)
		accountsRmRefusedWhole(t, r, id, "another publisher changed")
	})
	t.Run("a published service address that is not this installation's", func(t *testing.T) {
		typed(t)
		r, id := accountsRmLateRig(t, poolCheckLocal)
		old := accountsRmDocDryRun
		t.Cleanup(func() { accountsRmDocDryRun = old })
		accountsRmDocDryRun = func(context.Context, *localcfg.Config, projectPublishOptions) (projectPublishResult, error) {
			return projectPublishResult{Refused: errors.New("nothing was published: the shared config names another service")}, nil
		}
		accountsRmRefusedWhole(t, r, id, "the shared config names another service")
	})
	t.Run("an install that would be refused", func(t *testing.T) {
		typed(t)
		r, id := accountsRmLateRig(t, poolCheckLocal)
		accountsRmBreakInstall(t, r)
		accountsRmRefusedWhole(t, r, id, accountsRmInstallRefusal)
	})
	t.Run("a broken repo settings file", func(t *testing.T) {
		typed(t)
		r, id := accountsRmLateRig(t, poolCheckLocal)
		recordLayer(t, "nonsense: 1\n", "0")
		accountsRmRefusedWhole(t, r, id, "fix aurora.repos.yaml: nonsense")
	})
	t.Run("a publish that needs a terminal", func(t *testing.T) {
		typed(t)
		r, id := accountsRmLateRig(t, poolCheckLocal)
		// A drop already saved and a widening still waiting: the node's pool
		// lists team-a, and this command's own change cannot go out alone.
		poolCheckDrop(t, r, "paid", "team-b")
		next, err := yamledit.SetScalar([]byte(readFileString(t, r.cfg)), []string{"budget", "per_run_usd"}, "50")
		if err != nil {
			t.Fatal(err)
		}
		if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
			t.Fatal(err)
		}
		accountsRmNoTerminal(t)
		accountsRmRefusedWhole(t, r, id, "publishing this needs a terminal")
	})
}

// TestAccountsRmRefusesAPublishedCraftThatNamesIt: a publish keeps an access
// this file does not state, so it would name a credential that is gone.
func TestAccountsRmRefusesAPublishedCraftThatNamesIt(t *testing.T) {
	typed(t)
	r, id := accountsRmLateRig(t, poolCheckLocal)
	accountsRmPublishPolicyNode(t, r, poolCheckNode(t, r, func(node map[string]any) {
		node["crafts"] = map[string]any{"coder": map[string]any{"access": "team-a"}}
	}))
	accountsRmRefusedWhole(t, r, id, "run `fugaro accounts craft rm coder` first")
}

// TestAccountsRmRefusesACraftNamingAPoolThePendingRemovalTakesAway: a pool the
// node still holds and this config records as removed is going away, so a
// craft's published access to its name is the account, and the removal would
// leave it naming a credential that is gone (#6931).
func TestAccountsRmRefusesACraftNamingAPoolThePendingRemovalTakesAway(t *testing.T) {
	typed(t)
	r, id := accountsRmLateRig(t, poolCheckLocal)
	accountsRmPublishPolicyNode(t, r, poolCheckNode(t, r, func(node map[string]any) {
		node["craft_pools"] = []any{map[string]any{"name": "team-a", "owner": "test@example.com", "members": []any{"team-a"}}}
		node["crafts"] = map[string]any{"coder": map[string]any{"access": "team-a"}}
	}))
	// A `pool rm team-a` saved but not published: the file records the removal
	// while the node still holds the pool.
	next, err := yamledit.AddListItem([]byte(readFileString(t, r.cfg)), []string{"node_removals", "pools"}, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}

	accountsRmRefusedWhole(t, r, id, "the published craft coder uses team-a")
}

// TestAccountsRmRefusesACutThatKeepsACraftNamingIt: with no terminal a publish
// cut to the removal alone keeps the node's own craft access, so a craft edit
// waiting beside a widening would leave the access naming the account whose
// secret is gone (#6931).
func TestAccountsRmRefusesACutThatKeepsACraftNamingIt(t *testing.T) {
	r, id := accountsRmLateRig(t, poolCheckLocal+"crafts:\n  coder:\n    access: team-a\n")
	// A craft edit (team-a -> team-b) waiting beside a widening (rest gains
	// team-b): the cut drops both and keeps the node's own access.
	next, err := yamledit.SetScalar([]byte(readFileString(t, r.cfg)), []string{"crafts", "coder", "access"}, "team-b")
	if err != nil {
		t.Fatal(err)
	}
	if next, err = yamledit.UpsertSeqItemListByKey(next, []string{"pools"}, "name", "rest", "members", []string{"team-c", "team-b"}); err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}
	accountsRmNoTerminal(t)

	accountsRmRefusedWhole(t, r, id, "publishing this needs a terminal")
}

// TestAccountsRmClearsTheCraftThatNamedTheCredential: the access a craft names
// the entry with goes with it — an access left behind resolves to no credential
// at all — while the craft's own block stays, because its model is the owner's.
// The sentence names the key it cleared and the record it wrote
// (node_removals), and the file that is left is one this config's own loader
// reads. `fugaro accounts craft set` is what points the craft somewhere else.
func TestAccountsRmClearsTheCraftThatNamedTheCredential(t *testing.T) {
	typed(t) // the publish loosens, so it needs a terminal (D4845)
	r := newAddRigWith(t, accountsRmTypedCraftLocal)

	out := r.rm(t, "team-a")

	lc := r.addLocal(t)
	if got := lc.Credentials; len(got) != 0 {
		t.Errorf("credentials.team-a is still declared after the removal: %v", got)
	}
	if got := lc.Crafts.Of(config.CraftCoder).Access; got != "" {
		t.Errorf("crafts.coder.access = %q, want the key cleared with the entry it named", got)
	}
	if got := lc.Crafts.Of(config.CraftCoder).Model; got != "deepseek-v4-1" {
		t.Errorf("crafts.coder.model = %q, want the model half left alone", got)
	}
	if !strings.Contains(out, "clear crafts.coder.access, which named that entry") {
		t.Errorf("the sentence does not name the craft key it cleared:\n%s", out)
	}
	if _, err := localcfg.Load(r.cfg); err != nil {
		t.Fatalf("the config this command wrote does not load: %v", err)
	}
}

// assertPoolMemberAdmitted is whether a pool naming this credential is the
// config's own rule's business: ValidatePools is what a load of this file
// applies to its pools block, so a member it does not complain about is one a
// `pool add` write of this file would be admitted to declare.
func assertPoolMemberAdmitted(t *testing.T, lc *localcfg.Config, name string, want bool) {
	t.Helper()
	problems := config.ValidatePools([]config.Pool{{Name: "probe", Members: []string{name}}}, lc.Credentials)
	if got := len(problems) == 0; got != want {
		t.Errorf("ValidatePools admits a pool naming %s: %v, want %v (problems: %v)", name, got, want, problems)
	}
}

// TestAccountsRmDeletesTheSecretAndConverges is spec §4 steps 2 and 3 for the
// account that is fully removed: the secret's container takes the delete and
// its value is gone, the published node no longer names the account, and the
// installation composes no job for it.
func TestAccountsRmDeletesTheSecretAndConverges(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))
	if r.sm.Latest(id) == nil {
		t.Fatalf("the fixture's secret %s holds no value, so the delete has nothing to take away", id)
	}

	out := r.rm(t, "team-a")

	if got, want := r.sm.Deleted(), []string{id}; !slices.Equal(got, want) {
		t.Errorf("the secret deletes were %v, want %v", got, want)
	}
	if v := r.sm.Latest(id); v != nil {
		t.Errorf("the secret %s still holds a value after the delete: %q", id, v)
	}
	if got := accountsAddRow(t, out, "secret"); !strings.Contains(got, id) {
		t.Errorf("the block's secret line reads %q, and the ID it deleted is %s", got, id)
	}
	// The line's columns and not only its words: the secret's ID is longer than
	// the value column is wide, so a line that puts the ID there prints it run
	// together with the sentence beside it ("claude-oauth-token-team-adeleted:
	// …"), which a `strings.Contains` cannot see. add's report has the same shape
	// — the short account name in the column, the secret in the rest.
	if value, rest := accountsRmColumns(accountsAddRow(t, out, "secret")); value != "team-a" ||
		!strings.HasPrefix(rest, config.ClaudeAccountSecret("team-a")+" deleted: ") {
		t.Errorf("the block's secret line is %q / %q, want the account in the value column and the secret's ID opening the rest", value, rest)
	}
	// The node no longer names the account. Its block is not empty: the axis's
	// two non-account values are published for every enrolled repository (D3804).
	p := r.policy(t)
	if _, ok := p.Accounts["team-a"]; ok {
		t.Errorf("the published node still names team-a among its accounts = %v, want the account gone", slices.Sorted(maps.Keys(p.Accounts)))
	}
	if got := r.projectJobs(t); len(got) != 0 {
		t.Errorf("the job set holds %v: the installation declares no project job", slices.Sorted(maps.Keys(got)))
	}
	// The node's own line, read back rather than claimed: the account is gone
	// from what every run of the project is admitted by.
	if got := accountsAddRow(t, out, "publish"); !strings.Contains(got, "is gone from "+projectpolicy.PathShared()) {
		t.Errorf("the block's publish line reads %q, want the read-back that the node dropped it", got)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Nothing else to run:") {
		t.Errorf("the command's last line is %q, and there is nothing left for the owner to run", last)
	}
}

// TestAccountsRmLeavesAnotherAccountsSecretAlone is the negative half of the
// delete, and the one that matters: one account's removal may not touch
// another's secret, its declaration, its entry or its job. The two secrets are
// two IDs and the fixture's own record of which one took the delete is what
// this asserts.
func TestAccountsRmLeavesAnotherAccountsSecretAlone(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	r.add(t, "team-b")
	aID := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))
	bID := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-b"))
	bValue := r.sm.Latest(bID)
	if bValue == nil {
		t.Fatalf("the fixture's secret %s holds no value", bID)
	}

	r.rm(t, "team-a")

	if got, want := r.sm.Deleted(), []string{aID}; !slices.Equal(got, want) {
		t.Errorf("the secret deletes were %v, want only %v", got, want)
	}
	if got := r.sm.Latest(bID); !bytes.Equal(got, bValue) {
		t.Errorf("team-b's secret was written or deleted: it now holds %q", got)
	}
	lc := r.addLocal(t)
	if _, ok := lc.ClaudeAccounts["team-b"]; !ok {
		t.Errorf("claude_accounts.team-b went with team-a: %v", slices.Sorted(maps.Keys(lc.ClaudeAccounts)))
	}
	if jobs := r.projectJobs(t); len(jobs) != 0 {
		t.Errorf("the job set holds %v: the installation declares no project job", slices.Sorted(maps.Keys(jobs)))
	}
	p := r.policy(t)
	if _, ok := p.Accounts["team-b"]; !ok {
		t.Errorf("the published node dropped accounts.team-b: %v", slices.Sorted(maps.Keys(p.Accounts)))
	}
	if _, ok := p.Accounts["team-a"]; ok {
		t.Errorf("the published node still carries accounts.team-a")
	}
}

// TestAccountsRmKeepsTheOtherRepositoriesComments is the fixture whose comments
// and key order tell an edit that went through internal/yamledit from one that
// round-tripped the decoded config: removing an account may not touch the
// comment above another key, nor the hand-written block beside it.
//
// The file on disk is not the observable. A successful removal converges, and
// the stages of that converge rewrite the local config the way `fugaro update`
// does — materializing defaults and dropping comments, as they do after
// `accounts add` too — so what this test reads is the edit itself: the diff the
// command prints from the bytes before the write, which is one line per key
// removed and no other, and the bytes accountsRmResolve built, which still hold
// every comment of the file it read.
func TestAccountsRmKeepsTheOtherRepositoriesComments(t *testing.T) {
	r := newAddRigWith(t, accountsAddLocal)
	r.add(t, "team-a")

	out := r.rm(t, "team-a")
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "+ ") {
			t.Errorf("the removal's diff adds a line, so the edit did not go through internal/yamledit: %q\n%s", line, out)
		}
	}
	if !strings.Contains(out, "- ") {
		t.Errorf("the removal's diff removes nothing:\n%s", out)
	}

	// The fixture is written beside the add rig's own file, so the two are read
	// against each other: everything but the account this test removes — the
	// project, the profile, the repositories — is accountsAddLocal's, and a
	// change there that this copy did not follow fails here rather than passing
	// against a file no rig writes.
	base, err := localcfg.Parse([]byte(accountsAddLocal))
	if err != nil {
		t.Fatalf("the add rig's own fixture does not parse: %v", err)
	}
	here, err := localcfg.Parse([]byte(accountsRmLocalCommented))
	if err != nil {
		t.Fatalf("accountsRmLocalCommented does not parse: %v", err)
	}
	delete(here.ClaudeAccounts, "team-a")
	if !reflect.DeepEqual(base, here) {
		t.Errorf("accountsRmLocalCommented is no longer accountsAddLocal with claude_accounts.team-a added:\nthe rig's fixture: %+v\nthis one:          %+v", base, here)
	}

	// The bytes of the edit, read off the resolver on the hand-written file: the
	// two keys this command removes are the only lines that move.
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(accountsRmLocalCommented), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, next, _, err := accountsRmResolve(path, lc, "team-a", old)
	if err != nil {
		t.Fatalf("the resolver refused a config it is written for: %v", err)
	}
	for _, want := range []string{
		"# aurora's own config, kept in the owner's own order.",
		"# the bucket every run of this project lands in",
		"# the account the 2026 migration left behind",
		"  legacy:\n    allow_data_to:\n      - acme/app\n",
	} {
		if !strings.Contains(string(next), want) {
			t.Errorf("the edit dropped %q, which it does not touch:\n%s", want, next)
		}
	}
	if strings.Contains(string(next), "team-a") || strings.Contains(string(next), "repo-b") {
		t.Errorf("the account's own lines are still in the file:\n%s", next)
	}
}

// accountsRmLocalCommented is accountsAddLocal with the account this test
// removes written by hand beside the one the 2026 migration left behind, with a
// second repository of its own, which is the other line the edit moves.
const accountsRmLocalCommented = `# aurora's own config, kept in the owner's own order.
version: 1
name: aurora
# the bucket every run of this project lands in
runs_bucket: fugaro-runs-proj-1234
region: us-east5
gcp_project: proj-1234

claude_accounts:
  # the account the 2026 migration left behind
  legacy:
    allow_data_to:
      - acme/app
  team-a:
    allow_data_to:
      - acme/app
      - acme/repo-b

job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi

repos:
  acme/app: { provider: github, github_app_id: "12345", workflows: [web] }
`

// TestAccountsRmSaysTheTokenIsNotRevokedAtTheProvider is D866, and it is about
// the sentence rather than the run: the secret's ID is named before the secret
// goes, and the block says plainly that deleting it does not revoke the token
// at the provider. Nothing waits for an answer to that sentence any more
// (D1540), so what makes the order true is where it is printed: above the
// report of the removal, in the run that is about to make it — and this is the
// run, no terminal and no --yes, that used to stop at the question.
func TestAccountsRmSaysTheTokenIsNotRevokedAtTheProvider(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertNoPrompt(t, out)
	if !strings.Contains(out, id) {
		t.Errorf("the sentence does not name the secret's ID %s, which is the credential it deletes:\n%s", id, out)
	}
	if !strings.Contains(out, "does not revoke") || !strings.Contains(out, "Anthropic") {
		t.Errorf("the sentence does not say that deleting the secret leaves the token valid at the provider:\n%s", out)
	}
	if named, gone := strings.Index(out, "does not revoke"), strings.Index(out, "is gone from this installation"); named < 0 || gone < 0 || named > gone {
		t.Errorf("the sentence naming the credential does not come before the run reports the removal (named at %d, reported at %d):\n%s", named, gone, out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v", got, id)
	}
}

// TestAccountsRmAsksNothing is the removal with nobody to ask (D1540): the
// declaration, the profile entry and the secret are named in one sentence and
// then removed, with neither --yes nor a terminal — the invocation below is
// the one that used to be refused for want of an answer.
func TestAccountsRmAsksNothing(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertNoPrompt(t, out)
	if !strings.Contains(out, "remove claude_accounts.team-a") || !strings.Contains(out, "delete the secret "+id) {
		t.Errorf("the sentence does not name both halves of the removal:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v", got, id)
	}
	if lc := r.addLocal(t); func() bool { _, ok := lc.ClaudeAccounts["team-a"]; return ok }() {
		t.Errorf("claude_accounts.team-a is still declared after the removal")
	}
}

// TestAccountsRmRefusesACodingAgentsSession: this command deletes a credential
// and rewrites the credentials bundle, so a coding agent's session is refused
// before anything is read, in this command's own words, with no diff shown and
// nothing written or deleted.
func TestAccountsRmRefusesACodingAgentsSession(t *testing.T) {
	r := newManagedAddRig(t, rotationLocal(t), addMarksManaged)
	before := readFileString(t, r.cfg)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatalf("a coding agent's session removed the account:\n%s", out)
	}
	for _, want := range []string{"agent session", "nothing read or written", "fugaro accounts rm team-a"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "fugaro creds") {
		t.Errorf("the refusal is the creds commands' and not this command's own: %v", err)
	}
	if out != "" {
		t.Errorf("the refused session printed before the refusal:\n%s", out)
	}
	if after := readFileString(t, r.cfg); after != before {
		t.Errorf("the refused session wrote %s:\n%s", r.cfg, after)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refused session deleted %v", got)
	}
	if recs := r.audits(t); len(recs) != 0 {
		t.Errorf("the refused session reached the managed gate: %+v", recs)
	}
}

// TestAccountsRmRefusesAnAgentSession loops agentenv.Markers, so a marker the
// tree adds is one this command is held to.
func TestAccountsRmRefusesAnAgentSession(t *testing.T) {
	r := newManagedAddRig(t, accountsRmDeclaredLocal, addMarksManaged)
	before := readFileString(t, r.cfg)

	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			t.Setenv(marker, "1")

			out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
			if err == nil {
				t.Fatalf("a coding agent's session removed the account:\n%s", out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
			}
			if !strings.Contains(err.Error(), marker) || !strings.Contains(err.Error(), "fugaro accounts rm team-a") {
				t.Errorf("the refusal does not name %s and the command to run: %v", marker, err)
			}
			if after := readFileString(t, r.cfg); after != before {
				t.Errorf("the session wrote %s:\n%s", r.cfg, after)
			}
			if got := r.sm.Deleted(); len(got) != 0 {
				t.Errorf("the session deleted %v", got)
			}
		})
	}
}

// TestAccountsRmPutsTheConfigBackWhenTheDeleteFails is #1691's lesson, and the
// one state this command may not leave behind: a delete that fails after the
// write. The config is put back exactly as it was — behind the same
// compare-and-swap the write path makes — and the command stops before the
// converge, so nothing is published or deployed either.
//
// The refused delete is a server of this test's: the fake answers a delete
// truthfully (404 for a secret that is not there), so an installation whose
// Secret Manager refuses the call is the one way to reach this branch
// hermetically.
func TestAccountsRmPutsTheConfigBackWhenTheDeleteFails(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))
	accountsRmRefuseSecrets(t, r.cfg)
	before, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}

	out, _, rmErr := executeStdin(t, "", "accounts", "rm", "team-a")
	if rmErr == nil {
		t.Fatalf("the delete was refused and the command succeeded:\n%s", out)
	}
	if !strings.Contains(rmErr.Error(), "deleting the secret "+id) {
		t.Errorf("the error does not name the delete that failed: %v", rmErr)
	}
	if !strings.Contains(out, "put "+r.cfg+" back the way it was") {
		t.Errorf("the command does not say it put the config back:\n%s", out)
	}

	after, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("the config was left as the failed run wrote it, and not put back:\n%s", after)
	}
	lc := r.addLocal(t)
	if _, ok := lc.ClaudeAccounts["team-a"]; !ok {
		t.Errorf("claude_accounts.team-a was not restored: %v", slices.Sorted(maps.Keys(lc.ClaudeAccounts)))
	}
	// Nothing converged: the node still carries the account, which is the
	// state the restore is meant to leave.
	if p := r.policy(t); len(p.Accounts) == 0 {
		t.Errorf("the publish ran after the failed delete: the node no longer carries the account")
	}
}

// TestAccountsRmRestoreRefusesAFileThatMoved is the compare-and-swap itself,
// without a command around it: the file is put back only while it still holds
// what the command wrote. A file that moved belongs to a later edit, and the
// one thing a failed delete may not do is overwrite it with older bytes.
func TestAccountsRmRestoreRefusesAFileThatMoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	wrote := []byte("claude_accounts: {}\n")
	back := []byte("claude_accounts:\n  team-a:\n    allow_data_to:\n      - owner/repo-a\n")
	moved := []byte("claude_accounts: {}\nname: aurora\n")
	cmd := NewRootCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	if err := os.WriteFile(path, moved, 0o600); err != nil {
		t.Fatal(err)
	}
	err := accountsRmRestore(cmd, path, wrote, back, "team-a")
	if err == nil {
		t.Fatalf("the restore overwrote a file that had moved since the write")
	}
	if !strings.Contains(err.Error(), "changed while this ran") {
		t.Errorf("the refusal does not say why it did not put the file back: %v", err)
	}
	if got, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(got, moved) {
		t.Errorf("the file is %q (err %v), and a moved file is left alone", got, rerr)
	}

	if err := os.WriteFile(path, wrote, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := accountsRmRestore(cmd, path, wrote, back, "team-a"); err != nil {
		t.Fatalf("a file that still holds what the command wrote was not put back: %v", err)
	}
	if got, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(got, back) {
		t.Errorf("the file is %q (err %v), want the bytes before the write", got, rerr)
	}
}

// TestAccountsRmRemovesAnAccountWhoseSecretIsAlreadyGone is the delete that
// 404s: the state this step exists for is reached, so the command reports the
// secret as already gone and goes on with the converge rather than failing an
// owner whose credential a hand-delete or an earlier run already took away.
func TestAccountsRmRemovesAnAccountWhoseSecretIsAlreadyGone(t *testing.T) {
	typed(t) // the publish loosens, so it needs a terminal (D4845)
	r := newAddRigWith(t, accountsAddLocal)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("legacy"))
	if got := r.sm.Latest(id); got != nil {
		t.Fatalf("the fixture's secret %s holds a value, so this is not the 404 case", id)
	}

	out := r.rm(t, "legacy")

	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("a secret that was not there was deleted: %v", got)
	}
	if got := accountsAddRow(t, out, "secret"); !strings.Contains(got, "already gone: "+id) {
		t.Errorf("the block's secret line reads %q, want the ID named as already gone", got)
	}
	lc := r.addLocal(t)
	if _, ok := lc.ClaudeAccounts["legacy"]; ok {
		t.Errorf("claude_accounts.legacy is still declared: %v", slices.Sorted(maps.Keys(lc.ClaudeAccounts)))
	}
}

func TestAccountsRmNamesItselfOnTheOwnersPath(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")

	out, errOut, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err != nil {
		t.Fatalf("accounts rm: %v\nstderr:\n%s", err, errOut)
	}
	// The review screen's header and the run's own log are what name the door,
	// and a removal run labelled `fugaro accounts add` hands the person the
	// inverse of the command they ran. Both are this path's: a session's
	// removal never converges (the gate refuses it), so this is where the
	// door's own name is pinned. The log is the second surface because it is
	// filed under the name the run opened it with (CL7a, D1352): a converge
	// that borrowed add's name would file add's log and leave this one empty.
	_, log := onlyLog(t, "accounts-rm")
	if !strings.Contains(errOut+log, "fugaro accounts rm: project ") {
		t.Errorf("the run does not name itself where it prints its review screen:\nstderr:\n%s\nlog:\n%s", errOut, log)
	}
	if strings.Contains(errOut, "accounts add") || strings.Contains(out, "accounts add") {
		t.Errorf("the removal run names the inverse command:\nstderr:\n%s\nstdout:\n%s", errOut, out)
	}
}

// accountsRmPublishPolicyNode puts node at config/policy/shared the way another
// machine's publish would: the node, and the generation this machine's config
// was written from recorded beside it (localcfg.PolicyGeneration, D854). A
// fixture that writes the node alone leaves the config's record at the ETag of
// the node the rig's own converge published, and the next converge reads that as
// a policy that "moved past the generation this machine's config was written
// from" and offers a re-seed of the file instead of finishing the run under
// test.
func accountsRmPublishPolicyNode(t *testing.T, r *addRig, node map[string]any) {
	t.Helper()
	r.db.Set(projectpolicy.PathShared(), node)
	db, err := newBudgetClient(t.Context(), r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	etag, found, _, err := readPolicyNode(t.Context(), db, lc)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatalf("no policy node at %s", projectpolicy.PathShared())
	}
	text := readFileString(t, r.cfg)
	line := "policy_generation: " + etag
	if i := strings.Index(text, "policy_generation: "); i >= 0 {
		end := i + strings.IndexByte(text[i:], '\n')
		text = text[:i] + line + text[end:]
	} else {
		text += line + "\n"
	}
	if err := localcfg.WriteConfigFile(r.cfg, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

// accountsRmColumns splits one of the block's lines into its value column and
// everything after it (the block writes label 10, value 18, rest). It is what a
// `strings.Contains` cannot see: a value wider than its column runs into the
// sentence beside it, and the assertion that catches it is about where the two
// begin.
func accountsRmColumns(line string) (value, rest string) {
	if len(line) <= 10 {
		return "", ""
	}
	if len(line) <= 28 {
		return strings.TrimSpace(line[10:]), ""
	}
	return strings.TrimSpace(line[10:28]), line[28:]
}

// accountsRmLocalShared is the world two profiles sharing one account are in:
// each writes its own allow_repos, and the account covers both.
const accountsRmLocalShared = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/owner/repo-a
    claude_accounts:
      - team-a
  ops:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/owner/repo-a
    claude_accounts:
      - team-a
repos:
  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }
`

// rm runs the command the way the owner does — `--yes` for the confirmation, no
// terminal — and answers what it printed.
func (r *addRig) rm(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", append([]string{"accounts", "rm", name}, args...)...)
	if err != nil {
		t.Fatalf("accounts rm %s: %v\nstdout:\n%s\nstderr:\n%s", name, err, out, errOut)
	}
	return out
}

// accountsRmRefuseSecrets points the config's Secret Manager endpoint at a
// server that refuses every call, which is how a delete fails hermetically: the
// fake in internal/gcpfake answers a delete truthfully, so the installation
// that says no is one of this test's. A read answers 404, so the bundle step
// finds no container and the delete is the call that fails.
func accountsRmRefuseSecrets(t *testing.T, cfg string) {
	t.Helper()
	accountsRmAnswerSecrets(t, cfg, http.StatusNotFound)
}

// accountsRmAnswerSecrets is that server with the status a read answers.
func accountsRmAnswerSecrets(t *testing.T, cfg string, read int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodGet {
			w.WriteHeader(read)
			fmt.Fprintf(w, `{"error":{"code":%d,"message":"answered"}}`, read)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"code":500,"message":"injected failure"}}`)
	}))
	t.Cleanup(srv.Close)
	lc, err := localcfg.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	url := lc.Endpoints.SecretManager
	data, err := localcfg.ReadConfigFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), url); n != 1 {
		t.Fatalf("the config names the Secret Manager endpoint %q %d times, and this fixture replaces exactly one", url, n)
	}
	swapped := strings.Replace(string(data), url, srv.URL, 1)
	if err := localcfg.WriteConfigFile(cfg, []byte(swapped)); err != nil {
		t.Fatal(err)
	}
}

// TestAccountsRmDoesNotWriteAJobForAHeldDefaultProfile: the hold applies to this
// door too (the owner's ruling of 2026-11-16 on S5), so a removal is not refused
// by a config that cannot compose the default profile's job — and the door
// writes no job for that profile: the jobs the record holds are kept whole.
//
// The account's own job is one of them, and it is the half of this command the
// hold defers: the job set of a held profile is the installation's and not this
// run's, so the job the removal takes away is the one a run composes after the
// config can compose the profile again — the same deferral the add half has for
// a job the account it declares would have got. What the command owns is done
// either way: the secret is deleted, the declaration is gone from the config,
// and the node every run is admitted by no longer names the account.
//
// Mutation (run, restore): compose with installOptions instead of installSpec
// (accounts_add_converge.go's door), and this door and the addition's own above
// both fail on the refusal installOptions raises for a config that records two
// GitHub App IDs.
func TestAccountsRmDoesNotWriteAJobForAHeldDefaultProfile(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	if deployed := r.projectJobs(t); len(deployed) != 0 {
		t.Fatalf("the first run composed jobs %v: the installation declares no project job", slices.Sorted(maps.Keys(deployed)))
	}

	secondAppRepoInConfig(t, r.cfg)
	out := r.rm(t, "team-a")

	if kept := r.projectJobs(t); len(kept) != 0 {
		t.Errorf("the door composed jobs %v for a config with two App IDs:\n%s", slices.Sorted(maps.Keys(kept)), out)
	}
	// The command's own work, which the hold does not touch.
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))
	if v := r.sm.Latest(id); v != nil {
		t.Errorf("the secret %s still holds a value after the removal: %q", id, v)
	}
	if _, ok := r.addLocal(t).ClaudeAccounts["team-a"]; ok {
		t.Errorf("the door left the team-a declaration in the local config: %v", slices.Sorted(maps.Keys(r.addLocal(t).ClaudeAccounts)))
	}
	p := r.policy(t)
	if _, ok := p.Accounts["team-a"]; ok {
		t.Errorf("the published node still names team-a among its accounts = %v, want the account gone", slices.Sorted(maps.Keys(p.Accounts)))
	}
}

// ------------------------------------------------- the key credentials (MC24)

// The three tests below are `accounts rm`'s half of the key credentials' pair:
// the declaration `accounts add --type` writes is two entries and a container —
// claude_accounts.NAME.allow_data_to, credentials.NAME and the credential's own
// derived secret — and a removal that took any one of them alone would leave
// the config or the installation in a state its own reader refuses, or a live
// provider key in a project with no command able to take it away. The fixtures
// are key types rather than the claude-oauth entries above, because the type is
// what decides which container the value is in (config.CredentialValueSecret)
// and which pool path may list the name.
//
// All three pass before this task as well: the pool guard, the craft clearing
// and the value's own removal already answer for a typed entry (MC4, MC5,
// MC22), which is what MC24's plan line calls the accounts' own guard. They are
// kept here as the key types' regression coverage, not as the driving examples.
//
// Their own adds are plain adds: a key credential's declaration puts
// craft_credentials and crafts.NAME.access on the published node, and what the
// publish that carries them is judged by is the gate — an agent session is
// refused, a managed project's --yes is refused — and not a typed confirmation,
// because the change is grant-only and a grant-only publish asks nothing (N4,
// D1542/D1552, F24).

// accountsRmKeyPoolLocal is a key credential in a pool beside a second one.
//
// The provider block is KS2's: a provider credential's entry carries the
// provider's OWN address and auth (F45, D1418), and `accounts add --type
// openrouter` writes the entry for the provider of the credential's name — the
// name a routed call derives that entry from (C1) and the name internal/infra
// mounts the provider's own secret under (R1).
const accountsRmKeyPoolLocal = addRigLocal + `providers:
  team-a:
    kind: anthropic-compat
    base_url: https://openrouter.example/api/v1
    auth: bearer
    secret: team-a-api-key
    models: ["deepseek/*"]
    allow_data_to: [owner/repo-a]
  team-b:
    kind: anthropic-compat
    base_url: https://openrouter.example/api/v1
    auth: bearer
    secret: team-b-api-key
    models: ["claude/*"]
    allow_data_to: [owner/repo-a]
credentials:
  - { name: team-a, type: openrouter }
  - { name: team-b, type: openrouter }
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
pools:
  - name: paid
    members:
      - team-a
      - team-b
`

// accountsRmKeyCraftLocal is a key credential a craft's access names and no pool
// does.
const accountsRmKeyCraftLocal = addRigLocal + `credentials:
  - { name: team-a, type: anthropic }
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
crafts:
  coder:
    model: deepseek-v4-1
    access: team-a
`

// TestAccountsRmDropsAKeyMember is the same drop for a key credential, whose
// value is in its own container.
func TestAccountsRmDropsAKeyMember(t *testing.T) {
	r := providerKeyRig(t, addRigLocal+`credentials:
  - { name: team-a, type: anthropic }
  - { name: team-b, type: anthropic }
claude_accounts:
  team-a: { allow_data_to: [owner/repo-a] }
pools:
  - name: paid
    members:
      - team-a
      - team-b
`)
	bundleFixtureFor(t, r.sm, "aurora", nil)
	r.add(t, "team-a")

	out := r.rm(t, "team-a")

	lc := r.addLocal(t)
	if p, _ := accountsPoolOf(lc, "paid"); !slices.Equal(p.Members, []string{"team-b"}) {
		t.Errorf("pools.paid.members = %v, want [team-b]", p.Members)
	}
	if _, ok := config.CredentialNamed(lc.Credentials, "team-a"); ok {
		t.Error("credentials.team-a is still declared")
	}
	if got, want := r.sm.Deleted(), []string{credentialSecretID("team-a")}; !slices.Equal(got, want) {
		t.Errorf("the secret deletes were %v, want %v", got, want)
	}
	if !strings.Contains(out, "remove team-a from pools.paid.members (keeps team-b)") {
		t.Errorf("the sentence does not name the pool and the member kept:\n%s", out)
	}
}

// TestAccountsRmRefusesAStatedCraftWithAModel: clearing the access in the file
// leaves the published one, which would name a deleted credential (D5131 as
// amended). The command the refusal names opens the way.
func TestAccountsRmRefusesAStatedCraftWithAModel(t *testing.T) {
	r := newAddRigWith(t, accountsRmKeyCraftLocal)
	r.sm.AllowAccess()
	r.add(t, "team-a")
	id := accountsRmSeedBundle(t, r, config.CredentialSecret("team-a"), config.ClaudeAccountSecret("team-b"))

	accountsRmRefusedWhole(t, r, id, "run `fugaro accounts craft rm coder` first")
}

// TestAccountsRmAsksTheHoldForAPoolAlreadyEmpty: a pool the file already holds
// empty is published with the account still in it while the hold stands, so
// deleting the secret would strand it.
func TestAccountsRmAsksTheHoldForAPoolAlreadyEmpty(t *testing.T) {
	typed(t)
	r, id := accountsRmLateRig(t, poolCheckRouted)
	next, err := yamledit.RemoveSeqItemFieldByKey([]byte(readFileString(t, r.cfg)), []string{"pools"}, "name", "paid", []string{"members"})
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}
	askTheRealPoolHold(t)

	accountsRmRefusedWhole(t, r, id, "an older release cannot read an empty pool")
}

// TestAccountsRmRefusesAFirstPolicyThatAdmitsNoRepository: the converge would
// refuse that publish after the delete.
func TestAccountsRmRefusesAFirstPolicyThatAdmitsNoRepository(t *testing.T) {
	typed(t)
	r, id := accountsRmLateRig(t, poolCheckLocal)
	r.db.Set(projectpolicy.PathShared(), nil)
	next := []byte(readFileString(t, r.cfg))
	for _, path := range [][]string{{"repos"}, {"job_shapes", "standard", "allow_repos"}, {"policy_generation"}} {
		var err error
		if next, err = yamledit.RemoveKeyWithOptions(next, path, yamledit.RemoveOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}

	accountsRmRefusedWhole(t, r, id, "the first policy would admit no repository")
}

// TestAccountsRmRemovesTheValueToo is the container, for a key credential: its
// value is the key its provider issued, under the credential's own derived
// secret name (config.CredentialSecret), so the account's own
// claude-oauth-token-NAME is another credential's container and holds nothing
// of this one's. Asking the store for that one would leave a live provider key
// in the project with no command able to remove it while this command reported
// the account gone — the one end state its own contract may not leave.
// TestAccountsRmTakesAKeyCredentialsOwnContainer is the same rule read from the
// add half's side; this is the removal's, and it asserts the pair the removal
// is: the entry, the declaration and the value all gone in one run, from the
// container the type decides.
func TestAccountsRmRemovesTheValueToo(t *testing.T) {
	r := newAddRigWith(t, strings.Replace(accountsRmKeyCraftLocal, "    model: deepseek-v4-1\n", "", 1))
	r.add(t, "team-a")
	id := credentialSecretID("team-a")
	if r.sm.Latest(id) == nil {
		t.Fatalf("the fixture's %s holds no value, so the delete has nothing to take away", id)
	}

	out := r.rm(t, "team-a")

	if got, want := r.sm.Deleted(), []string{id}; !slices.Equal(got, want) {
		t.Errorf("the secret deletes were %v, want only %v, the container a key credential's value is really in", got, want)
	}
	if v := r.sm.Latest(id); v != nil {
		t.Errorf("the secret %s still holds a value after the removal: %q", id, v)
	}
	if got := accountsAddRow(t, out, "secret"); !strings.Contains(got, config.CredentialSecret("team-a")) {
		t.Errorf("the block's secret line reads %q, want the container this run deleted named", got)
	}
	if strings.Contains(out, config.ClaudeAccountSecret("team-a")) {
		t.Errorf("the report names %s, the container a key credential's value is never stored in:\n%s", config.ClaudeAccountSecret("team-a"), out)
	}
	lc := r.addLocal(t)
	if _, ok := lc.ClaudeAccounts["team-a"]; ok {
		t.Errorf("claude_accounts.team-a is still declared: the declaration and the value its allow_data_to bounds go together")
	}
	if slices.ContainsFunc(lc.Credentials, func(c config.Credential) bool { return c.Name == "team-a" }) {
		t.Errorf("the credentials block still declares team-a: %v", lc.Credentials)
	}
}

// TestAccountsRmWarnsAboutNoRepository: no fugaro.yaml key names an account any
// more, so a repository with no checkout here is nothing to warn about (#7348).
func TestAccountsRmWarnsAboutNoRepository(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")

	out := r.rm(t, "team-a")

	for _, bad := range []string{"checkout", "fugaro.yaml", "owner/repo-a"} {
		if strings.Contains(out, bad) {
			t.Errorf("the run prints %q:\n%s", bad, out)
		}
	}
	if got, id := r.sm.Deleted(), gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a")); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v", got, id)
	}
}

// TestAccountsReportRowKeepsItsColumnsApart: a name as wide as its column, or
// wider, does not run into the text beside it.
func TestAccountsReportRowKeepsItsColumnsApart(t *testing.T) {
	for _, name := range []string{"team-a", strings.Repeat("a", 18), strings.Repeat("a", 30)} {
		var b bytes.Buffer
		accountsReportRow(&b, "account", name, "removed")
		if got := strings.Fields(b.String()); !slices.Equal(got, []string{"account", name, "removed"}) {
			t.Errorf("the row reads %q", b.String())
		}
	}
	var b bytes.Buffer
	accountsReportRow(&b, "account", "team-a", "removed")
	if want := "account   team-a            removed\n"; b.String() != want {
		t.Errorf("a short name moved the columns: %q, want %q", b.String(), want)
	}
}

func accountsRmNoTerminal(t *testing.T) {
	t.Helper()
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return false }
	t.Cleanup(func() { stdinIsTerminal = old })
}

const accountsRmInstallRefusal = "must be named fugaro-runs-"

// accountsRmConflict answers the project document's dry run as one that met a
// conflict: the rig's own document never validates, so none is merged here
// (TestAProjectDryRunSaysAConflict is the real merge).
func accountsRmConflict(t *testing.T) {
	t.Helper()
	old := accountsRmDocDryRun
	accountsRmDocDryRun = func(context.Context, *localcfg.Config, projectPublishOptions) (projectPublishResult, error) {
		return projectPublishResult{Pending: true, Conflict: &projectConflictError{keys: []string{"pools"}}}, nil
	}
	t.Cleanup(func() { accountsRmDocDryRun = old })
}

// accountsRmBreakInstall names a runs bucket no installation root takes; the
// rig's bucket_url still serves every read.
func accountsRmBreakInstall(t *testing.T, r *addRig) {
	t.Helper()
	next, err := yamledit.SetScalar([]byte(readFileString(t, r.cfg)), []string{"runs_bucket"}, "aurora-runs")
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}
}

// TestAProjectDryRunSaysAConflict: a dry run names the conflict the write would
// be refused for (F32).
func TestAProjectDryRunSaysAConflict(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	r.mustPublish()
	_, gen := r.object()
	r.put(strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 30", 1))
	local := strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 10", 1) + projPersonalKeys +
		fmt.Sprintf("project_config_generation: %q\n", strconv.FormatInt(gen, 10))
	if err := localcfg.WriteConfigFile(r.path, []byte(local)); err != nil {
		t.Fatal(err)
	}

	res, err := r.publish(projectPublishOptions{DryRun: true})

	if err != nil || !res.Pending || res.Conflict == nil {
		t.Errorf("the dry run answers %+v, %v, want a pending write and its conflict", res, err)
	}
}

// accountsRmWaitingMemberLocal is three accounts in two pools, with no route
// naming the pools, so a publish that drops the removal is no widening.
const accountsRmWaitingMemberLocal = addRigLocal + `claude_accounts:
  team-a: { allow_data_to: [owner/repo-a] }
  team-b: { allow_data_to: [owner/repo-a] }
  team-c: { allow_data_to: [owner/repo-a] }
credentials:
  - name: team-a
    type: claude-oauth
  - name: team-b
    type: claude-oauth
  - name: team-c
    type: claude-oauth
pools:
  - name: rest
    owner: test@example.com
    members:
      - team-c
  - name: paid
    owner: test@example.com
    members:
      - team-a
      - team-b
`

// TestAccountsRmHoldsAPoolThePublishWouldEmpty: a removal with no terminal
// publishes its own change alone (D5129), so a member waiting in the file is
// left out of the node and a pool the removal empties there is empty to an
// older release, which refuses the whole policy: the removal waits for the
// update (D5131, #6949).
func TestAccountsRmHoldsAPoolThePublishWouldEmpty(t *testing.T) {
	typed(t)
	r, id := accountsRmLateRig(t, accountsRmWaitingMemberLocal)
	withVersion(t, "dev")
	// The add rig opens the hold; this is a test of the hold itself.
	askTheRealPoolHold(t)
	accountsRmPublishPolicyNode(t, r, poolCheckNode(t, r, func(node map[string]any) {
		node["craft_pools"] = []any{
			map[string]any{"name": "rest", "owner": "test@example.com", "members": []any{"team-c"}},
			map[string]any{"name": "paid", "owner": "test@example.com", "members": []any{"team-a"}},
		}
	}))
	noTerminal(t)

	accountsRmRefusedWhole(t, r, id, "an older release cannot read an empty pool")

	if p, ok := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "paid"); !ok || !slices.Equal(p.Members, []string{"team-a"}) {
		t.Errorf("the published pool is %+v (held %v), want team-a alone", p, ok)
	}
}

// TestAccountsRmLeavesAPoolThePublishEmptiesToTheReleaseThatReadsIt: the wait
// is for the update, so a release that reads an empty pool takes the removal
// and the cut leaves the node's pool with no member while the file keeps the
// one that was waiting (D5129).
func TestAccountsRmLeavesAPoolThePublishEmptiesToTheReleaseThatReadsIt(t *testing.T) {
	typed(t)
	r, _ := accountsRmLateRig(t, accountsRmWaitingMemberLocal)
	withVersion(t, "0.50.0")
	// The add rig opens the hold, and this test is about a release that reads
	// an empty pool, so the real one has to say so.
	askTheRealPoolHold(t)
	accountsRmPublishPolicyNode(t, r, poolCheckNode(t, r, func(node map[string]any) {
		node["craft_pools"] = []any{
			map[string]any{"name": "rest", "owner": "test@example.com", "members": []any{"team-c"}},
			map[string]any{"name": "paid", "owner": "test@example.com", "members": []any{"team-a"}},
		}
	}))
	noTerminal(t)

	out, errOut, err := executeStdin(t, "", "accounts", "rm", "team-a")

	if err != nil {
		t.Fatalf("the removal was refused: %v\n%s%s", err, out, errOut)
	}
	if p, ok := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "paid"); !ok || len(p.Members) != 0 {
		t.Errorf("the published pool is %+v (held %v), want it left with no member", p, ok)
	}
	if p, ok := accountsPoolOf(r.addLocal(t), "paid"); !ok || !slices.Equal(p.Members, []string{"team-b"}) {
		t.Errorf("pools.paid = %+v (held %v), want the waiting team-b left", p, ok)
	}
}
