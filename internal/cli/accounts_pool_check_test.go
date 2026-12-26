package cli

//fugaro:labels accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// poolCheckAccounts is three subscription tokens the config declares.
const poolCheckAccounts = addRigLocal + `claude_accounts:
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
model_routing:
  - match: "claude-*"
    chain:
      - {kind: pool, pool: paid}
`

// poolCheckLocal is them in one routed pool that keeps members without team-a.
// It ends in the pools block, so a test may add one.
const poolCheckLocal = poolCheckAccounts + `pools:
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

// poolCheckRouted is team-a as the whole of the routed pool.
const poolCheckRouted = poolCheckAccounts + `pools:
  - name: rest
    owner: test@example.com
    members:
      - team-b
      - team-c
  - name: paid
    owner: test@example.com
    members:
      - team-a
`

// poolCheckKeys is two provider keys in a pool the coder's model is routed to,
// which team-a alone serves.
const poolCheckKeys = accountsRmKeyPoolLocal + `    owner: test@example.com
crafts:
  coder:
    model: deepseek/deepseek-v4
model_routing:
  - match: "deepseek/*"
    chain:
      - {kind: pool, pool: paid}
`

// poolCheckNode is the published node with edit applied, as JSON values.
func poolCheckNode(t *testing.T, r *addRig, edit func(node map[string]any)) map[string]any {
	t.Helper()
	raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	edit(node)
	return node
}

// poolCheckNodePool puts a pool only the node holds on it.
func poolCheckNodePool(t *testing.T, r *addRig, credentials []string, members ...string) {
	t.Helper()
	accountsRmPublishPolicyNode(t, r, poolCheckNode(t, r, func(node map[string]any) {
		pools, _ := node["craft_pools"].([]any)
		node["craft_pools"] = append(pools, map[string]any{"name": "theirs", "strategy": "round-robin", "owner": "test@example.com", "members": members})
		creds, _ := node["craft_credentials"].([]any)
		for _, c := range credentials {
			creds = append(creds, map[string]any{"name": c, "type": "claude-oauth"})
		}
		node["craft_credentials"] = creds
	}))
}

// TestAccountsRmDeletesNothingThePublishWouldRefuse: the delete cannot be
// undone, so a removal whose publish is refused leaves the bundle, the file and
// the secret as they were (D5112).
func TestAccountsRmDeletesNothingThePublishWouldRefuse(t *testing.T) {
	for _, tc := range []struct {
		name, local string
		key         bool
		world       func(t *testing.T, r *addRig)
		want        []string
	}{
		{name: "the members left serve no routed model", local: poolCheckKeys, key: true,
			want: []string{`no member of the pool "paid" can be sent "deepseek/deepseek-v4"`}},
		{name: "a pool only the node holds", local: poolCheckLocal,
			world: func(t *testing.T, r *addRig) { poolCheckNodePool(t, r, nil, "team-a", "team-b") },
			want:  []string{"pools.theirs is published but not in this config: run `fugaro accounts pool add --shared theirs team-a team-b --strategy round-robin` first"}},
		{name: "a pool only the node holds, with a member only it defines", local: poolCheckLocal,
			world: func(t *testing.T, r *addRig) { poolCheckNodePool(t, r, []string{"team-z"}, "team-a", "team-z") },
			want:  []string{"pools.theirs also lists team-z, which this config does not define: run this from the config that does"}},
		{name: "a node newer than the file", local: poolCheckLocal,
			world: func(t *testing.T, r *addRig) {
				r.db.Set(projectpolicy.PathShared(), poolCheckNode(t, r, func(node map[string]any) {
					node["allow_repos"] = []string{"github/owner/repo-a", "github/owner/repo-b"}
				}))
			},
			want: []string{"the published policy is newer than this config: run `fugaro update` first"}},
		{name: "an older release cannot read the emptied pool", local: poolCheckRouted,
			world: func(t *testing.T, _ *addRig) {
				old := accountsRmPoolHold
				accountsRmPoolHold = emptyPoolHold
				t.Cleanup(func() { accountsRmPoolHold = old })
			},
			want: []string{"an older release cannot read an empty pool"}},
		{name: "the database's mark cannot be read", local: poolCheckRouted,
			world: func(t *testing.T, r *addRig) { r.db.DenyRead(budget.PathMark) },
			want:  []string{"budget database unreadable: "}},
		{name: "the database's mark cannot be read in an outage", local: poolCheckRouted,
			world: func(t *testing.T, r *addRig) {
				r.db.RefusePath(budget.PathMark, http.StatusInternalServerError, "INTERNAL", "", "backend error")
			},
			want: []string{"budget database unreadable: "}},
		{name: "a refused publish is said before a live run", local: poolCheckKeys, key: true,
			world: func(t *testing.T, r *addRig) { accountsRmSeedRun(t, r, "run-1", "team-a") },
			want:  []string{`no member of the pool "paid" can be sent`}},
		{name: "an account with no credentials entry, in a pool only the node holds", local: poolCheckLocal,
			world: func(t *testing.T, r *addRig) {
				poolCheckUntype(t, r)
				poolCheckNodePool(t, r, nil, "team-a", "team-b")
			},
			want: []string{"pools.theirs also lists team-a, which this config does not define: run this from the config that does"}},
		{name: "an account only the node types, in no pool", local: poolCheckLocal,
			world: func(t *testing.T, r *addRig) { poolCheckUntype(t, r) },
			want:  []string{"this config has no credentials entry for team-a: run this from the config that does"}},
		{name: "a key only the node types, with no routing table", local: accountsRmKeyPoolLocal, key: true,
			world: func(t *testing.T, r *addRig) {
				next, err := yamledit.RemoveSeqItemByKeyWithOptions([]byte(readFileString(t, r.cfg)), []string{"credentials"}, "name", "team-a", yamledit.RemoveOptions{})
				if err != nil {
					t.Fatal(err)
				}
				next, err = yamledit.UpsertSeqItemListByKey(next, []string{"pools"}, "name", "paid", "members", []string{"team-b"})
				if err != nil {
					t.Fatal(err)
				}
				if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"this config has no credentials entry for team-a: run this from the config that does"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typed(t)
			var r *addRig
			if tc.key {
				r = providerKeyRig(t, tc.local)
			} else {
				r = newAddRigWith(t, tc.local)
			}
			r.sm.AllowAccess()
			r.add(t, "team-a")
			entry := config.CredentialValueSecret(r.addLocal(t).Credentials, "team-a")
			container := gcp.ProjectSecretID("aurora", entry)
			if tc.key {
				// The add keeps a provider's key in the bundle alone; an earlier
				// release left it in this container too.
				r.sm.Seed(container, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: "aurora"}, []byte(addToken()))
			}
			value := bytes.Clone(r.sm.Latest(container))
			if len(value) == 0 {
				t.Fatalf("%s holds no value, so a refused delete would prove nothing", container)
			}
			id := accountsRmSeedBundle(t, r, entry, config.ClaudeAccountSecret("team-b"))
			if tc.world != nil {
				tc.world(t, r)
			}
			file, bundle := readFileString(t, r.cfg), bytes.Clone(r.sm.Latest(id))

			out, _, err := executeStdin(t, "", "accounts", "rm", "team-a")

			if err == nil {
				t.Errorf("the removal was not refused:\n%s", out)
			} else {
				for _, want := range append(tc.want, "nothing was written") {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not say %q: %v", want, err)
					}
				}
				if n := strings.Count(err.Error(), "nothing was written"); n != 1 {
					t.Errorf("the refusal says %d times that nothing was written: %v", n, err)
				}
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
		})
	}
}

// TestAccountsRmPassesAForeignDatabase: nothing is published into a database
// that is not this project's, so what its node holds refuses no removal.
func TestAccountsRmPassesAForeignDatabase(t *testing.T) {
	for name, world := range map[string]func(*testing.T, *addRig){"typed": nil, "no credentials entry": poolCheckUntype} {
		t.Run(name, func(t *testing.T) {
			typed(t)
			r := newAddRigWith(t, poolCheckLocal)
			r.add(t, "team-a")
			if world != nil {
				world(t, r)
			}
			poolCheckNodePool(t, r, nil, "team-a", "team-b")
			r.db.Set(budget.PathMark, birchMark())

			if out, errOut, err := executeStdin(t, "", "accounts", "rm", "team-a", "--no-apply"); err != nil {
				t.Fatalf("the removal was refused: %v\n%s%s", err, out, errOut)
			}
			if got := r.sm.Deleted(); len(got) != 1 {
				t.Errorf("the secret deletes were %v, want the account's own", got)
			}
		})
	}
}

// TestAccountsRmPrintsACommandThatWorks: the way out the refusal names for a
// pool only the node holds is run as printed, and the removal then goes.
func TestAccountsRmPrintsACommandThatWorks(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal)
	r.add(t, "team-a")
	poolCheckNodePool(t, r, nil, "team-a", "team-b")
	_, _, err := executeStdin(t, "", "accounts", "rm", "team-a")
	if err == nil {
		t.Fatal("the removal was not refused")
	}
	_, rest, _ := strings.Cut(err.Error(), "`fugaro ")
	line, _, _ := strings.Cut(rest, "`")

	if out, errOut, err := executeStdin(t, "", strings.Fields(line)...); err != nil {
		t.Fatalf("fugaro %s: %v\n%s%s", line, err, out, errOut)
	}
	r.rm(t, "team-a")

	p, ok := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "theirs")
	if !ok || !slices.Equal(p.Members, []string{"team-b"}) || p.Strategy != "round-robin" || p.Owner != "test@example.com" {
		t.Errorf("the published pool is %+v, want team-b alone under its own strategy and owner", p)
	}
}

// TestAccountsRmFinishesASavedDrop: a config saved without the member, whose
// publish was refused, is what `accounts rm` finishes (F3).
func TestAccountsRmFinishesASavedDrop(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal)
	r.add(t, "team-a")
	poolCheckDrop(t, r, "paid", "team-b")

	r.rm(t, "team-a")

	if p, _ := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "paid"); !slices.Equal(p.Members, []string{"team-b"}) {
		t.Errorf("the published members are %v, want [team-b]", p.Members)
	}
	if got := r.sm.Deleted(); len(got) != 1 {
		t.Errorf("the secret deletes were %v, want the account's own", got)
	}
}

// poolCheckDrop saves pool with only members left and publishes nothing.
func poolCheckDrop(t *testing.T, r *addRig, pool string, members ...string) {
	t.Helper()
	next, err := yamledit.UpsertSeqItemListByKey([]byte(readFileString(t, r.cfg)), []string{"pools"}, "name", pool, "members", members)
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}
}

// poolCheckUntype saves team-a declared with no credentials entry, which no
// pool of this config can then list.
func poolCheckUntype(t *testing.T, r *addRig) {
	t.Helper()
	poolCheckDrop(t, r, "paid", "team-b")
	next, err := yamledit.RemoveSeqItemByKeyWithOptions([]byte(readFileString(t, r.cfg)), []string{"credentials"}, "name", "team-a", yamledit.RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, next); err != nil {
		t.Fatal(err)
	}
}

// TestAccountsRmWithAnotherIdleToken: a second token in no pool is a warning
// (D5126), so it blocks no removal.
func TestAccountsRmWithAnotherIdleToken(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal)
	r.add(t, "team-a")
	poolCheckDrop(t, r, "paid", "team-b")
	poolCheckDrop(t, r, "rest", "team-b")

	r.rm(t, "team-a")

	if got := r.sm.Deleted(); len(got) != 1 {
		t.Errorf("the secret deletes were %v, want the account's own", got)
	}
}

// TestAccountsRmPassesAPoolRemovalStillWaiting: a pool this config removed and
// has not published yet is no pool only the node holds.
func TestAccountsRmPassesAPoolRemovalStillWaiting(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal+"node_removals:\n  pools:\n    - theirs\n")
	r.add(t, "team-a")
	poolCheckNodePool(t, r, nil, "team-a", "team-b")
	text := readFileString(t, r.cfg)
	if !strings.Contains(text, "theirs") {
		// The add's own publish spent the record: put it back, as waiting.
		if err := localcfg.WriteConfigFile(r.cfg, []byte(text+"node_removals:\n  pools:\n    - theirs\n")); err != nil {
			t.Fatal(err)
		}
	}

	r.rm(t, "team-a")

	if p, ok := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "theirs"); ok {
		t.Errorf("the published node still holds %+v", p)
	}
}

// TestPublishRefusalPassesAPoolOfOne: a 0.42.2 pool of one names no owner and
// the stage gives it the project's principal, so the check passes it too.
func TestPublishRefusalPassesAPoolOfOne(t *testing.T) {
	r := newAddRigWith(t, strings.Replace(poolCheckAccounts, "pool: paid", "pool: team-a", 1)+`pools:
  - name: team-a
    members:
      - team-a
  - name: rest
    owner: test@example.com
    members:
      - team-b
      - team-c
`)
	if newer, err := poolCheckAsk(t, r, readFileString(t, r.cfg)); newer || err != nil {
		t.Errorf("the check answers newer=%v, %v, want a pass", newer, err)
	}
}

// TestPublishRefusalJudgesTheEditInAnAgentSession: the project keys judged are
// the edit's, never the published ones a converge overlays in a session.
func TestPublishRefusalJudgesTheEditInAnAgentSession(t *testing.T) {
	r := newAddRigWith(t, poolCheckLocal)
	t.Setenv("CLAUDECODE", "1")
	published := r.addLocal(t)
	old := agentViewRead
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return published, 1, nil, true, nil
	}
	t.Cleanup(func() { agentViewRead = old })

	_, err := poolCheckAsk(t, r, strings.Replace(readFileString(t, r.cfg), "pool: paid}", "pool: nope}", 1))

	if err == nil || !strings.Contains(err.Error(), `the source names the pool "nope"`) {
		t.Errorf("the check answers %v, want the pool the edit's route names", err)
	}
}

func poolCheckAsk(t *testing.T, r *addRig, doc string) (bool, error) {
	t.Helper()
	cmd := &cobra.Command{Use: "fugaro"}
	cmd.SetContext(t.Context())
	cmd.SetIn(strings.NewReader(""))
	return publishRefusal(t.Context(), cmd, r.cfg, []byte(doc))
}

// poolCheckRefused runs a pool command the publish would refuse and answers the
// refusal: the file is as it was, at a terminal and in an agent's session.
func poolCheckRefused(t *testing.T, r *addRig, args ...string) string {
	t.Helper()
	file := readFileString(t, r.cfg)
	args = append([]string{"accounts", "pool"}, args...)
	out, errOut, err := executeStdin(t, "", append(args, "--shared")...)
	if got := readFileString(t, r.cfg); got != file {
		t.Errorf("%v changed the file:\n%s", args, got)
	}
	if err == nil {
		t.Fatalf("%v was not refused:\n%s%s", args, out, errOut)
	}
	if n := strings.Count(err.Error(), "nothing was written"); n != 1 {
		t.Errorf("the refusal says %d times that nothing was written: %v", n, err)
	}
	return err.Error()
}

// TestPoolSetMayLeaveATokenIdle: a token in no pool is a warning (D5126), so
// the edit is saved, and `accounts rm` still removes it.
func TestPoolSetMayLeaveATokenIdle(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal)
	r.add(t, "team-a")

	if out, errOut, err := executeStdin(t, "", "accounts", "pool", "set", "paid", "team-b", "--shared"); err != nil {
		t.Fatalf("pool set: %v\n%s%s", err, out, errOut)
	}
	r.rm(t, "team-a")
	if p, _ := accountsPoolOf(&localcfg.Config{Pools: r.policy(t).CraftPools}, "paid"); !slices.Equal(p.Members, []string{"team-b"}) {
		t.Errorf("the published members are %v, want [team-b]", p.Members)
	}
}

// TestPoolRmRefusesARoutedPool: a pool the table names is not taken out of the
// file.
func TestPoolRmRefusesARoutedPool(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal+`  - name: spare
    owner: test@example.com
    members:
      - team-a
      - team-b
`)
	if why := poolCheckRefused(t, r, "rm", "paid"); !strings.Contains(why, `the source names the pool "paid"`) || strings.Contains(why, "accounts rm") {
		t.Errorf("the refusal does not name the routed pool alone: %s", why)
	}
}

// TestPoolEditRepairsOneProblemAtATime: an edit of a config the publish already
// refuses is saved, or one with two problems could never be repaired.
func TestPoolEditRepairsOneProblemAtATime(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, strings.Replace(poolCheckLocal, "{kind: pool, pool: paid}",
		"{kind: pool, pool: paid}\n      - {kind: pool, pool: team-b}\n      - {kind: pool, pool: team-c}", 1))

	out, errOut, err := executeStdin(t, "", "accounts", "pool", "add", "team-b", "team-b", "--shared")
	if err == nil || !strings.Contains(out+errOut, `the source names the pool "team-c"`) {
		t.Errorf("the publish does not name what is still wrong: %v\n%s%s", err, out, errOut)
	}
	if _, ok := accountsPoolOf(r.addLocal(t), "team-b"); !ok {
		t.Fatal("the first repair was not saved")
	}

	if out, errOut, err := executeStdin(t, "", "accounts", "pool", "add", "team-c", "team-c", "--shared"); err != nil {
		t.Fatalf("the second repair: %v\n%s%s", err, out, errOut)
	}
}

// TestPoolEditIsSavedWhenTheDatabaseIsUnreadable: a read that fails refuses the
// config before the edit as well, and a pool edit deletes nothing.
func TestPoolEditIsSavedWhenTheDatabaseIsUnreadable(t *testing.T) {
	typed(t)
	r := newAddRigWith(t, poolCheckLocal)
	r.db.DenyRead(budget.PathMark)

	_, _, _ = executeStdin(t, "", "accounts", "pool", "set", "paid", "team-b", "team-a", "--shared")

	if p, _ := accountsPoolOf(r.addLocal(t), "paid"); !slices.Equal(p.Members, []string{"team-b", "team-a"}) {
		t.Errorf("the edit was not saved: %v", p.Members)
	}
}

// TestNodeOnlyCredential: an entry only the node types is one, unless this
// config recorded its removal.
func TestNodeOnlyCredential(t *testing.T) {
	node := &projectpolicy.Policy{CraftCredentials: []config.Credential{{Name: "team-a", Type: config.CredentialTypeClaudeOAuth}}}
	if !nodeOnlyCredential(node, &localcfg.Config{}, "team-a") {
		t.Error("an entry only the node types was not seen")
	}
	removed := &localcfg.Config{NodeRemovals: &localcfg.NodeRemovals{CraftCredentials: []string{"team-a"}}}
	if nodeOnlyCredential(node, removed, "team-a") {
		t.Error("a recorded removal was refused")
	}
}
