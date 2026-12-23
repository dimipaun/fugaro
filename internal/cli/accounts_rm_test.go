package cli

//fugaro:labels accounts

// accounts_rm_test.go is `fugaro accounts rm`'s world, built on the same rig
// `accounts add` runs in: the accounts these tests remove are ones the add half
// of the pair made, so what they read is the state that command leaves rather
// than a fixture written to look like it.

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
	"gopkg.in/yaml.v3"
)

// TestAccountsRmRemovesTheDeclaration is spec §4 step 2's
// first half, and it is the pair of edits this command's local-config side is:
// the name leaves the profile's list, and the declaration leaves the
// claude_accounts block. Both through internal/yamledit, so the file that is
// left is the file a person would have written by hand.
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

// accountsRmTypedLocal is the account's typed entry already named by the rest
// of the config: a craft served by it and a pool whose members list it beside a
// second credential. The pool is the state a removal of the entry must refuse
// under — a member no block defines is the file this config's own loader
// rejects, and the pool keeps team-b, so the entry cannot be taken out from
// under it; the craft's access is not refused, because no command of this
// release writes a crafts key, so the entry's own crafts are cleared with it
// (craftsNaming, and the test below). A pool the entry was the whole of is not
// this fixture: that one goes with the account
// (TestAccountsRmTakesThePoolTheEntryWasTheWholeOf).
//
// The declaration is the file's, so the removal is run on its own rather than
// after an `accounts add`: that command's own publish would write this file's
// craft key onto a node that does not hold it, which is the craft grant the
// gate wants a person's typed name for in a project with no gate of its own
// (init_policy_publish.go's policyCraftWidening) — and a file that declares the
// account is the world a removal reaches its declaration in
// (accountsRmDeclaredLocal's own comment says the same thing), while the
// removal itself publishes the key's REMOVAL and asks nothing.
const accountsRmTypedLocal = addRigLocal + `
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
credentials:
  - name: team-a
    type: claude-oauth
  - name: team-b
    type: claude-oauth
crafts:
  coder:
    model: deepseek-v4-1
    access: team-a
pools:
  - name: paid
    members:
      - team-a
      - team-b
`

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
// it rather than being refused over (accountsRmPoolMember).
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

// TestAccountsRmRefusesWhileAPoolStillListsTheCredential is the same guard at
// the other end for the half that has a remedy: while a pool lists the entry,
// the removal is refused rather than leaving the pool with a member no block
// defines, and the refusal names the pool and the command that drops one.
// Nothing is written.
func TestAccountsRmRefusesWhileAPoolStillListsTheCredential(t *testing.T) {
	r := newAddRigWith(t, accountsRmTypedLocal)
	before, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}

	_, _, rmErr := executeStdin(t, "", "accounts", "rm", "team-a")

	after, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("the command wrote %s while a pool still listed the credential:\n%s", r.cfg, after)
	}
	if rmErr == nil {
		t.Fatalf("the account was removed while its typed entry was still a member of pools.paid.members")
	}
	for _, want := range []string{"credentials.team-a", "pools.paid.members", "accounts pool rm", "nothing was written"} {
		if !strings.Contains(rmErr.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, rmErr)
		}
	}
	if strings.Contains(rmErr.Error(), "crafts.coder.access") {
		t.Errorf("the refusal names a craft key the pool already lists, so the remedy it asks for does not touch it: %v", rmErr)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the command deleted %v while it was refusing", got)
	}
	if _, err := localcfg.Load(r.cfg); err != nil {
		t.Fatalf("the config that command left is one its own next load refuses: %v", err)
	}
	for _, want := range []string{"accounts pool add", "accounts pool rm"} {
		if !strings.Contains(rmErr.Error(), want) {
			t.Errorf("the refusal names no runnable remedy %q: %v", want, rmErr)
		}
	}
}

// TestAccountsRmTakesThePoolTheEntryWasTheWholeOf is the other end of that
// guard: a pool whose only member the entry was has nothing left when the entry
// goes, so the pool goes with it — the file this config's own loader refuses is
// a pool listing a member no block defines, and no command takes one member
// away from a pool, so a refusal here would send the owner to a hand edit of a
// pool this command has already emptied. The pool is recorded in
// node_removals.pools, which is what says it was taken away rather than never
// declared (F22, D2607), and the sentence names both.
func TestAccountsRmTakesThePoolTheEntryWasTheWholeOf(t *testing.T) {
	typed(t) // the publish loosens, so it needs a terminal (D4845)
	r := newAddRigWith(t, accountsRmTypedPoolOfOneLocal)

	// The record is read off the bytes the removal writes and not off the file
	// the command leaves: the follow-up publish spends it once the node no
	// longer holds the name (clearReconciledRemovals, D2607), as
	// TestCredentialRmWritesTheExplicitUnset's own comment says.
	plan, next, _, err := accountsRmResolve(r.cfg, r.addLocal(t), "team-a", []byte(readFileString(t, r.cfg)))
	if err != nil {
		t.Fatalf("the removal refused the fixture it is meant to make: %v", err)
	}
	if !slices.Equal(plan.pools, []string{"paid"}) {
		t.Errorf("plan.pools = %v, want the pool the entry was the whole of", plan.pools)
	}
	if what := accountsRmWhat(plan); !strings.Contains(what, "remove pools.paid (the entry was every member)") {
		t.Errorf("the sentence does not name the pool it removes: %s", what)
	}
	lc, err := localcfg.Parse(next)
	if err != nil {
		t.Fatalf("the bytes this removal writes do not read back: %v", err)
	}
	if _, ok := accountsPoolOf(lc, "paid"); ok {
		t.Errorf("pools.paid is still declared in the bytes this removal writes: %+v", lc.Pools)
	}
	if lc.NodeRemovals == nil || !slices.Contains(lc.NodeRemovals.Pools, "paid") {
		t.Errorf("the removal of pools.paid was not recorded in node_removals.pools: %+v", lc.NodeRemovals)
	}
	if lc.NodeRemovals == nil || !slices.Contains(lc.NodeRemovals.CraftCredentials, "team-a") {
		t.Errorf("the removal of the typed entry was not recorded: %+v", lc.NodeRemovals)
	}

	// And the command itself runs it: the pool is gone from the file it leaves,
	// which is one this config's own reader loads — a pool left listing a member
	// no block defines is exactly the file it refuses.
	out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err != nil {
		t.Fatalf("accounts rm of a pool's last member: %v\n%s", err, out)
	}
	lc, err = localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the config this command wrote does not load: %v", err)
	}
	if _, ok := accountsPoolOf(lc, "paid"); ok {
		t.Errorf("pools.paid is still in the config this command wrote: %+v", lc.Pools)
	}
	if _, ok := lc.ClaudeAccounts["team-a"]; ok {
		t.Errorf("claude_accounts.team-a is still declared")
	}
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

profiles:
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

// TestAccountsRmWarnsAboutARepositoryWithNoCheckoutHere is one half of the way
// the read can come up short: a repository this machine holds no checkout of is
// unknown rather than clean, and unknown is said rather than assumed. It is a
// warning and not a refusal on purpose — refusing on it would refuse every
// machine that does not hold every checkout of the project, and what the unread
// reference would break is a run that stops at launch, which the owner reads
// about here.
func TestAccountsRmWarnsAboutARepositoryWithNoCheckoutHere(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if !strings.Contains(out, "warning: this machine has no checkout of owner/repo-a") {
		t.Errorf("the run does not say which repository it has no checkout of:\n%s", out)
	}
	if !strings.Contains(out, "fugaro accounts ls") {
		t.Errorf("the warning does not name the read that shows the reference:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v: a repository with no checkout here is a warning and not a block", got, id)
	}
}

// TestAccountsRmWarnsAboutACheckoutThatIsGone is the second shape of "no
// checkout here": the store remembers a row whose directory is not there any
// more, which is the same answer as a repository this machine never checked out
// — the question was never asked — and therefore the warning, not the refusal a
// checkout whose document could not be read gets.
func TestAccountsRmWarnsAboutACheckoutThatIsGone(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	dir := accountsRmCheckout(t, "owner/repo-a", accountsRmRepoYAML)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if !strings.Contains(out, "warning: this machine has no checkout of owner/repo-a") {
		t.Errorf("the run does not say which repository it has no checkout of:\n%s", out)
	}
	if strings.Contains(out, "could not read the committed fugaro.yaml") {
		t.Errorf("a checkout whose directory is gone is reported as a document that could not be read:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v: a row whose directory is gone is a warning and not a block", got, id)
	}
}

// TestAccountsRmWarnsOnlyWhenTheCommitItselfIsUnread is the other half of that
// rule, and the decision this round took on it: with no committed fugaro.yaml to
// read at all, a working tree that names the account is NOT a referrer this
// command reports — the document that would have answered could not be read
// either way, so the answer is unknown, which refuses a session and warns the
// owner. The working tree is a source of the answer in neither direction, and
// reporting it as a referrer would say "the next run of it stops at launch"
// about a commit that may say nothing of the sort.
func TestAccountsRmWarnsOnlyWhenTheCommitItselfIsUnread(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmCheckoutNoFugaroYAML(t, "owner/repo-a", accountsRmRepoYAML)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if !strings.Contains(out, "warning: this machine could not read the committed fugaro.yaml of owner/repo-a") {
		t.Errorf("a checkout whose commit holds no fugaro.yaml is not reported as a document that could not be read:\n%s", out)
	}
	if strings.Contains(out, "is named by owner/repo-a") {
		t.Errorf("a name only the working tree carries was reported as a referrer the commit does not show:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v: on the owner's own path an unreadable checkout is a warning and not a block", got, id)
	}
}

// TestAccountsRmWarnsWhenThePolicyBaseBranchCannotBeRead is the owner's half of
// that value: the node the project's default would come from is one this machine
// cannot read, so the refs the committed file has to be read at are unknown. It
// is the unread warning and not a quiet clean score — an installation whose base
// branch lives only in the policy would otherwise be judged at main, a branch no
// run of the repository is cut from, while the file at the branch the policy
// names still names the account.
func TestAccountsRmWarnsWhenThePolicyBaseBranchCannotBeRead(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmBreakPolicyBaseBranch(t, r, "release")
	accountsRmCheckoutBranched(t, "owner/repo-a", accountsRmRepoYAMLWithoutToken, accountsRmRepoYAML)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if !strings.Contains(out, "warning: this machine could not read the committed fugaro.yaml of owner/repo-a") {
		t.Errorf("the run does not say that the committed fugaro.yaml could not be read at the base the policy names:\n%s", out)
	}
	if strings.Contains(out, "warning: team-a is named by owner/repo-a") {
		t.Errorf("the run names a referrer it never read a file for:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v: a base this machine could not read is a warning on the owner's own path and not a block", got, id)
	}
}

// TestAccountsRmWarnsAboutACheckoutItCannotRead is the other half: a checkout
// this machine HAS, whose own committed fugaro.yaml it could not read, is unknown
// in a different way — the question was asked and the answer could not be read —
// and it is still a warning on the owner's own path, because that file is a
// repository's and their edit may not be blocked by one this command cannot
// write. The session that makes the same read refuses it (accountsRmRules,
// managed spec §4.1: an unresolved value is a refusal and never a pass).
func TestAccountsRmWarnsAboutACheckoutItCannotRead(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmCheckout(t, "owner/repo-a", accountsRmRepoYAMLUnreadable)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if !strings.Contains(out, "warning: this machine could not read the committed fugaro.yaml of owner/repo-a") {
		t.Errorf("the run does not say whose committed file it could not read:\n%s", out)
	}
	if !strings.Contains(out, "fugaro accounts ls") {
		t.Errorf("the warning does not name the read that shows the reference:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v: on the owner's own path an unread checkout is a warning and not a block", got, id)
	}
}

// TestAccountsRmWarnsWhenTheCheckoutsRecordCannotBeRead is that state on the
// owner's own path, where the same unknown is the warning and not the block
// (spec §4 step 2, D783's shape): the repository this fixture has a checkout of
// does name the account in its commit, and with the record unreadable the
// command cannot see it — so what the owner reads is that nothing was checked,
// and the removal they confirmed goes through. It is the same split the two
// other ways of coming up short already answer, and the reason it is not a hard
// refusal here: this file is the machine's own, and a removal blocked on it
// would be blocked on state the owner's own edit is not about.
func TestAccountsRmWarnsWhenTheCheckoutsRecordCannotBeRead(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmCheckout(t, "owner/repo-a", accountsRmRepoYAML)
	accountsRmBreakCheckouts(t)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	if !strings.Contains(out, "warning: this machine's record of its own checkouts could not be read") {
		t.Errorf("the run does not say which read did not answer:\n%s", out)
	}
	if strings.Contains(out, "warning: team-a is named by owner/repo-a") {
		t.Errorf("the run names a referrer it could not have read:\n%s", out)
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v: an unreadable checkout record is a warning on the owner's own path and not a block", got, id)
	}
}

// accountsRmRepoYAML is the committed fugaro.yaml of the repository a removal
// is warned about and refused on: the file's own bytes are the whole answer for
// agent.oauth_token (it is repository-scope), so the fixture is a file a
// repository could hold rather than a fragment — it decodes strictly, which is
// what config.AgentOf reads it with.
const accountsRmRepoYAML = `version: 1
project: aurora
git: { provider: github }
agent:
  oauth_token: team-a
workflows:
  web:
    commands: { build: go build ./..., test: go test ./... }
`

// accountsRmRepoYAMLWithoutToken is that same file with the oauth_token line
// deleted — what a session that took the account out of the repository it owns
// leaves in the working tree until someone commits it, and therefore the half of
// the fixture that says the reference is read out of the commit.
const accountsRmRepoYAMLWithoutToken = `version: 1
project: aurora
git: { provider: github }
workflows:
  web:
    commands: { build: go build ./..., test: go test ./... }
`

// accountsRmRepoYAMLUnreadable is a fugaro.yaml this Fugaro cannot read at all —
// a key the strict reader refuses — which is "cannot tell" and not the same
// answer as "names no account" (config.AgentOf).
const accountsRmRepoYAMLUnreadable = `version: 1
project: aurora
git: { provider: github }
a_key_this_fugaro_does_not_know: 1
`

// accountsRmRepoYAMLBogusBranch is the working tree of a session that tried to
// put the commit out of the read's reach: the oauth_token line is gone AND the
// ref the read resolves is pointed at a branch this checkout does not hold. It
// is the state in which the working tree, while it decided the ref, both hid the
// account and made the committed read fail.
const accountsRmRepoYAMLBogusBranch = `version: 1
project: aurora
git: { provider: github, base_branch: a-ref-this-checkout-does-not-hold }
workflows:
  web:
    commands: { build: go build ./..., test: go test ./... }
`

// accountsRmRepoYAMLRelease is the committed file at the default branch of a
// repository whose runs use another one: the key that says so is in the file
// itself, so it is the committed bytes — not the local config and not the
// working tree — that resolve the branch the repository's file is judged at.
const accountsRmRepoYAMLRelease = `version: 1
project: aurora
git: { provider: github, base_branch: release }
workflows:
  web:
    commands: { build: go build ./..., test: go test ./... }
`

// accountsRmRepoYAMLReleaseWithToken is the committed file at the default branch
// of a repository whose runs measure their work against release: it names the
// branch in git.base_branch AND the account in agent.oauth_token. The name is a
// base and not a redirection — a run cut from this branch reads its account out
// of this file (project_job.go's agentAtRef) — so this document is a referrer
// whatever the branch it names holds.
const accountsRmRepoYAMLReleaseWithToken = `version: 1
project: aurora
git: { provider: github, base_branch: release }
agent:
  oauth_token: team-a
workflows:
  web:
    commands: { build: go build ./..., test: go test ./... }
`

// accountsRmCheckout makes a real checkout of repo and remembers it for the
// project, so the reference check has something to read: the file is committed
// on the base branch, as the file a run would check out is, and the working tree
// it is read against is the same file.
func accountsRmCheckout(t *testing.T, repo, fugaroYAML string) string {
	t.Helper()
	return accountsRmCheckoutDirty(t, repo, fugaroYAML, "")
}

// accountsRmCheckoutDirty is accountsRmCheckout for the checkout whose working
// tree holds something other than what it committed — the state a coding agent's
// session is in between its edit and its commit. An empty working file leaves
// the tree clean.
func accountsRmCheckoutDirty(t *testing.T, repo, committed, working string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": committed})
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "the repository's files")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	if working != "" {
		if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(working), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return accountsRmRemember(t, repo, dir)
}

// accountsRmCheckoutNoFugaroYAML is the checkout whose COMMITTED tree holds no
// fugaro.yaml at all, while the working tree does: the state in which the
// document that would answer is not in the commit, so the read of the commit
// fails however clean the tree beside it looks.
func accountsRmCheckoutNoFugaroYAML(t *testing.T, repo, working string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": working, "README.md": "the repository's own readme\n"})
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "add", "README.md")
	testutil.Git(t, dir, "commit", "-q", "-m", "the repository's own files")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	return accountsRmRemember(t, repo, dir)
}

// accountsRmCheckoutBranched is a checkout whose committed file at the default
// branch names the branch its runs use, and whose file at that branch is the one
// that holds the token line: the two reads the reference check makes, in the
// order it makes them.
func accountsRmCheckoutBranched(t *testing.T, repo, atMain, atRelease string) string {
	t.Helper()
	dir := accountsRmCheckoutDirty(t, repo, atMain, "")
	testutil.Git(t, dir, "checkout", "-q", "-b", "release")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": atRelease})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "the file at the branch the runs use")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/release", "HEAD")
	testutil.Git(t, dir, "checkout", "-q", "main")
	return dir
}

// accountsRmCheckoutOnBranch is a checkout this machine is STANDING IN, of
// repo, on branch, with origin's remote-tracking refs for the default branch
// and for branch, and the committed fugaro.yaml the caller names at each of
// them. It is the state that decides the other half of the ref a run of the
// repository is cut from: the branch a launch from this working directory uses
// when it is not the base (run_ref.go's checkoutBranchOnOrigin, which reads
// this directory's HEAD and its own remote-tracking refs).
//
// It is accountsRmCheckout's shape plus the two things a launch's ref needs: a
// remote origin, so this directory canonicalises to repo, and a branch of its
// own that origin has.
func accountsRmCheckoutOnBranch(t *testing.T, repo, branch, atBase, atBranch string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:"+repo+".git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": atBase})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "the repository's file at the base branch")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.Git(t, dir, "checkout", "-q", "-b", branch)
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": atBranch})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "the file at the branch this checkout is on")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/"+branch, "HEAD")
	t.Chdir(dir)
	return accountsRmRemember(t, repo, dir)
}

// accountsRmBreakCheckouts makes this machine's record of its own checkouts a
// document no reader of it can parse. The file is there and wrong, which is the
// case LoadCheckouts refuses to answer as "nothing recorded" and the case this
// command may not answer as "no checkout here" either: the rows it held — every
// checkout the reference check reads — are exactly what the broken document
// stopped saying.
func accountsRmBreakCheckouts(t *testing.T) {
	t.Helper()
	path, err := localcfg.CheckoutsPath(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{ this is not a checkouts document\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// accountsRmPolicyBaseBranch publishes branch as the project's base branch in
// the policy node. The rig's local config names no base_branch, at the top level
// or for the repository, so this node is the only place a launch of this
// installation reads one from (basebranch.go's projectBaseBranch, layer 3).
func accountsRmPolicyBaseBranch(t *testing.T, r *addRig, branch string) {
	t.Helper()
	node := addPolicyNode()
	node["base_branch"] = branch
	accountsRmPublishPolicyNode(t, r, node)
}

// accountsRmBreakPolicyBaseBranch publishes branch as the project's base branch
// in a node this Fugaro's reader refuses, so the node a launch's layer 3 comes
// from is one this machine cannot read at all: the base branch is then
// unresolved rather than the default, which is the value a verdict about a file
// may not resolve (basebranch.go's projectBaseBranchErr).
//
// The version is the one that is refused (refusedOlderVersion: every version
// between it and this binary's is shape-free and this reader reads those, so a
// node there would answer the read) and no stage of the same run repairs in the other
// direction: a node of an OLDER version is the state the update's own
// instrumentation stage tolerates (init.go's effectiveVerifiers answers a node
// older than this binary with the config's own list, and the policy stage
// migrates it in place afterwards), while a node with a key this Fugaro does
// not know is refused there too — and then the run stops at the installation
// with a sentence about verifier accounts, never reaching the referrer read
// this fixture is about.
func accountsRmBreakPolicyBaseBranch(t *testing.T, r *addRig, branch string) {
	t.Helper()
	node := addPolicyNode()
	node["version"] = refusedOlderVersion(t)
	node["base_branch"] = branch
	accountsRmPublishPolicyNode(t, r, node)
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

// accountsRmForgetCheckouts removes this machine's record of the checkouts it
// holds. LoadCheckouts answers a document that is not there with an empty one
// and not with an error, so a session that deletes the file reaches the same
// state as a machine that never checked the repository out: every enrolled
// repository is one this machine holds no checkout of.
func accountsRmForgetCheckouts(t *testing.T) {
	t.Helper()
	path, err := localcfg.CheckoutsPath(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// accountsRmUnenroll takes repo off the installation, which is the third way a
// session leaves the check nothing to ask about: the walk is over the enrolled
// repositories, so a repository the file no longer lists is one no read
// covers — and the file is the session's to write like the checkout and the
// record are.
func accountsRmUnenroll(t *testing.T, r *addRig, repo string) {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(readFileString(t, r.cfg)), &doc); err != nil {
		t.Fatal(err)
	}
	repos, ok := doc["repos"].(map[string]any)
	if !ok {
		t.Fatalf("the rig's config enrolls no repository:\n%s", readFileString(t, r.cfg))
	}
	if _, ok := repos[repo]; !ok {
		t.Fatalf("%s is not enrolled in the rig's config:\n%s", repo, readFileString(t, r.cfg))
	}
	delete(repos, repo)
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// accountsRmRemember records dir as the project's checkout of repo, which is
// what the reference check looks the checkout up through.
func accountsRmRemember(t *testing.T, repo, dir string) string {
	t.Helper()
	if err := localcfg.RecordCheckout(os.Getenv, "aurora",
		localcfg.CheckoutIdentity{Provider: "github", Repo: repo}, dir, time.Now(), checkoutTempRoots()); err != nil {
		t.Fatal(err)
	}
	return dir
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
profiles:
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

// accountsRmKeyPoolLocal is a key credential a pool lists: the state an entry's
// own removal may not proceed from, by this config's own rule (ValidatePools).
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

// accountsRmKeyCraftLocal is the same entry a craft's access names and no pool
// does: the half that is cleared with the entry instead of refusing it.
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

// TestAccountsRmRefusesAPoolMember is the guard on the typed half, for a key
// credential: the entry goes with the account (accountsRmTyped), and a pool
// left listing a member no block defines is the file this config's own loader
// rejects — the state `accounts add --type`'s guard exists to keep out of the
// file and `accounts pool rm` is the one command that ends. Nothing is written
// and nothing is deleted: the value of a refused removal stays where it is,
// which is the half of the refusal a session could otherwise take for a
// removal.
func TestAccountsRmRefusesAPoolMember(t *testing.T) {
	r := providerKeyRig(t, accountsRmKeyPoolLocal)
	bundleID := bundleFixtureFor(t, r.sm, "aurora", nil)
	r.add(t, "team-a")
	if _, key, ok := credsvc.ResolveProviderKey(bundleOf(t, r.sm, bundleID), mustSlug("github", "owner/repo-a"), "team-a"); !ok || key != projectProviderEntry(t, "team-a") {
		t.Fatalf("the fixture's bundle holds no project entry for team-a, so the refused delete would prove nothing")
	}
	before := readFileString(t, r.cfg)

	_, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatal("the key credential was removed while its entry was still a member of pools.paid.members")
	}
	for _, want := range []string{"credentials.team-a", "pools.paid.members", "accounts pool rm", "nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the refused removal changed %s:\n%s", r.cfg, got)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("the refusal deleted %v, want nothing: a removal that never happened may not take the value", got)
	}
	if _, err := localcfg.Load(r.cfg); err != nil {
		t.Fatalf("the config the refusal left is one its own next load refuses: %v", err)
	}
}

// TestAccountsRmClearsACraftAccess is the same entry named by a craft: the
// access is the one key that names a credential and that no command of this
// release writes (accountsRmPoolMember's own note), so refusing would leave the
// owner a hand edit as the only way through. It goes with the entry it named,
// the sentence names the key it cleared, and the rest of the craft — its model
// — is left where it was.
func TestAccountsRmClearsACraftAccess(t *testing.T) {
	r := newAddRigWith(t, accountsRmKeyCraftLocal)
	r.add(t, "team-a")

	out := r.rm(t, "team-a")

	lc := r.addLocal(t)
	if got := lc.Credentials; len(got) != 0 {
		t.Errorf("credentials.team-a is still declared after the removal: %v", got)
	}
	if _, ok := lc.ClaudeAccounts["team-a"]; ok {
		t.Errorf("claude_accounts.team-a is still declared: %v", slices.Sorted(maps.Keys(lc.ClaudeAccounts)))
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
	r := newAddRigWith(t, accountsRmKeyCraftLocal)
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

// TestAccountsRmIgnoresARetiredOAuthTokenKey: agent.oauth_token is retired, so
// a checkout whose committed file still writes it is scanned as one that does
// not: no referrer, no unknown, and the removal goes ahead.
func TestAccountsRmIgnoresARetiredOAuthTokenKey(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a")
	accountsRmCheckout(t, "owner/repo-a", accountsRmRepoYAML)
	id := gcp.ProjectSecretID("aurora", config.ClaudeAccountSecret("team-a"))

	out := r.rm(t, "team-a")

	for _, bad := range []string{"is named by", "agent.oauth_token", "could not read the committed fugaro.yaml"} {
		if strings.Contains(out, bad) {
			t.Errorf("the run prints %q over a retired key:\n%s", bad, out)
		}
	}
	if got := r.sm.Deleted(); !slices.Equal(got, []string{id}) {
		t.Errorf("the secret deletes were %v, want %v", got, id)
	}
}
