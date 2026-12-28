package cli

//fugaro:labels accounts

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// poolMembersIn is the members of one pool of the config file at path.
func poolMembersIn(t *testing.T, path, name string) []string {
	t.Helper()
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := accountsPoolOf(lc, name)
	if !ok {
		t.Fatalf("no pool %s:\n%s", name, readFileString(t, path))
	}
	return p.Members
}

const poolMoveRoute = "model_routing:\n  - match: \"claude-*\"\n    chain:\n      - {kind: pool, pool: claude}\n      - {kind: anthropic}\n"

func TestPoolRmTakesOneAccountOut(t *testing.T) {
	path := accountsPoolHome(t, "")
	out, _, err := execute(t, "accounts", "pool", "rm", "claude", "oauth-one", "--shared")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := poolMembersIn(t, path, "claude"); !slices.Equal(got, []string{"key-one"}) {
		t.Errorf("members %v", got)
	}
	if file := readFileString(t, path); !strings.Contains(file, "# the owner's pool") || strings.Contains(file, "node_removals") {
		t.Errorf("the file lost its comment, or records a removed pool:\n%s", file)
	}
}

func TestPoolRmOfTheLastAccountLeavesThePool(t *testing.T) {
	releaseBuild(t, "0.50.0")
	path := accountsPoolHome(t, poolMoveRoute)
	out, errOut, err := execute(t, "accounts", "pool", "rm", "claude", "oauth-one", "key-one", "--shared")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if got := poolMembersIn(t, path, "claude"); len(got) != 0 {
		t.Errorf("members %v", got)
	}
	if block := accountsPoolBlock(t, path); strings.Contains(block, "members: []") {
		t.Errorf("an empty pool has no members key:\n%s", block)
	}
	if want := "pool claude is empty: claude-* now uses the project's Anthropic key (paid)"; !strings.Contains(errOut, want) {
		t.Errorf("want %q:\n%s", want, errOut)
	}
}

// The config is read as its two files joined, so an edit that wrote nothing is
// not taken for one that did.
func TestPoolRmThatWritesNothingWarnsOfNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	releaseBuild(t, "0.50.0")
	path := accountsPoolHome(t, poolMoveRoute)
	if err := os.WriteFile(strings.TrimSuffix(path, ".yaml")+".local.yaml", []byte("commit_name: Dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	before := readFileString(t, path)
	out, errOut, err := execute(t, "accounts", "pool", "rm", "claude", "oauth-one", "key-one", "--shared")
	if err == nil || readFileString(t, path) != before {
		t.Fatalf("the write went through: %v\n%s%s", err, out, errOut)
	}
	if strings.Contains(errOut, "pool claude is empty") {
		t.Errorf("warns of a pool that is not empty:\n%s", errOut)
	}
}

func TestPoolRmRefusesAnAccountThePoolDoesNotList(t *testing.T) {
	path := accountsPoolHome(t, "")
	before := readFileString(t, path)
	for _, args := range [][]string{{"claude", "oauth-one", "oauth-two"}, {"claude", "key-one", "key-one"}, {"nope", "oauth-one"}} {
		out, _, err := execute(t, append([]string{"accounts", "pool", "rm", "--shared"}, args...)...)
		if err == nil || (!strings.Contains(err.Error(), "nothing was written") && !strings.Contains(err.Error(), "listed twice")) {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
		if readFileString(t, path) != before {
			t.Fatalf("%v wrote the file", args)
		}
	}
}

func TestPoolMoveIsOneWrite(t *testing.T) {
	path := accountsPoolHome(t, "  - name: spare\n    members:\n      - oauth-two\n")
	out, _, err := execute(t, "accounts", "pool", "move", "oauth-one", "--to", "spare", "--shared")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if from, to := poolMembersIn(t, path, "claude"), poolMembersIn(t, path, "spare"); !slices.Equal(from, []string{"key-one"}) || !slices.Equal(to, []string{"oauth-two", "oauth-one"}) {
		t.Errorf("claude %v, spare %v", from, to)
	}
	// Already in TO: it only leaves FROM.
	if out, _, err = execute(t, "accounts", "pool", "add", "claude", "oauth-one", "--shared"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err = execute(t, "accounts", "pool", "move", "oauth-one", "--from", "claude", "--to", "spare", "--shared"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if from, to := poolMembersIn(t, path, "claude"), poolMembersIn(t, path, "spare"); !slices.Equal(from, []string{"key-one"}) || !slices.Equal(to, []string{"oauth-two", "oauth-one"}) {
		t.Errorf("claude %v, spare %v", from, to)
	}
}

func TestPoolMoveNeedsFromWhenTwoPoolsList(t *testing.T) {
	path := accountsPoolHome(t, "  - name: spare\n    members:\n      - oauth-one\n  - name: other\n    members:\n      - oauth-two\n")
	before := readFileString(t, path)
	for want, args := range map[string][]string{
		"claude, spare":     {"oauth-one", "--to", "other"},
		"pool add":          {"oauth-two", "--to", "nope"},
		"does not list":     {"oauth-two", "--from", "claude", "--to", "other"},
		"no pool lists":     {"nobody", "--to", "other"},
		"already in pool":   {"oauth-two", "--to", "other"},
		"pools.gone is not": {"oauth-two", "--from", "gone", "--to", "other"},
	} {
		out, _, err := execute(t, append([]string{"accounts", "pool", "move", "--shared"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: got %v, want %q\n%s", args, err, want, out)
		}
		if readFileString(t, path) != before {
			t.Fatalf("%v wrote the file", args)
		}
	}
}

func TestPoolMoveRefusesTheOtherHalf(t *testing.T) {
	path := accountsPoolHome(t, "")
	before := readFileString(t, path)
	out, _, err := execute(t, "accounts", "pool", "move", "oauth-one", "--to", "routes", "--shared")
	if err == nil || !strings.Contains(err.Error(), "halves of a run") {
		t.Errorf("got %v\n%s", err, out)
	}
	if readFileString(t, path) != before {
		t.Error("the refused move wrote the file")
	}
}

func TestPoolCommandsRefuseAnEmptyPoolBeforeTheUpdate(t *testing.T) {
	path := accountsPoolHome(t, "  - name: solo\n    members:\n      - oauth-two\n")
	before := readFileString(t, path)
	for _, args := range [][]string{{"rm", "solo", "oauth-two"}, {"move", "oauth-two", "--to", "claude"}} {
		out, _, err := execute(t, append(append([]string{"accounts", "pool"}, args...), "--shared")...)
		if err == nil || !strings.Contains(err.Error(), "fugaro update") {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
		if readFileString(t, path) != before {
			t.Fatalf("%v wrote the file", args)
		}
	}
}

func TestNoTerminalPoolMovePublishesBothPools(t *testing.T) {
	releaseBuild(t, "0.50.0")
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	node["allow_repos"] = []any{"github/acme/app"}
	node["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}, map[string]any{"name": "b", "type": "claude-oauth"}, map[string]any{"name": "c", "type": "claude-oauth"}}
	node["craft_pools"] = []any{
		map[string]any{"name": "x", "owner": "o@example.com", "members": []any{"a"}},
		map[string]any{"name": "y", "owner": "o@example.com", "members": []any{"b"}},
		map[string]any{"name": "z", "owner": "o@example.com", "members": []any{"b", "c"}},
	}
	db.Set(projectpolicy.PathShared(), node)
	noAgentSession(t)
	// model_prices waits in the file and stays out.
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n  - { name: c, type: claude-oauth }\n"+
		"model_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n"+
		"pools:\n  - name: x\n    owner: o@example.com\n    members:\n      - a\n  - name: y\n    owner: o@example.com\n    members:\n      - b\n  - name: z\n    owner: o@example.com\n    members:\n      - b\n      - c\n")
	published := func(want string) {
		t.Helper()
		got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
		if j := jsonText(got["craft_pools"]); j != want || got["model_prices"] != nil {
			t.Errorf("craft_pools %s, model_prices %s", j, jsonText(got["model_prices"]))
		}
	}
	// x is emptied: no members key, and y gains.
	out, errOut, err := execute(t, "accounts", "pool", "move", "a", "--to", "y", "--shared")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	published(`[{"name":"x","owner":"o@example.com"},{"members":["b","a"],"name":"y","owner":"o@example.com"},{"members":["b","c"],"name":"z","owner":"o@example.com"}]`)
	if out, errOut, err = execute(t, "accounts", "pool", "rm", "z", "b", "--shared"); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	published(`[{"name":"x","owner":"o@example.com"},{"members":["b","a"],"name":"y","owner":"o@example.com"},{"members":["c"],"name":"z","owner":"o@example.com"}]`)
}

// poolWorld is the world the tests below share: a published project of accounts
// a, b and c holding craft_pools, and the config file the command edits. Its
// publish has no terminal and no agent marker, so it carries only the command's
// own change (D5129).
type poolWorld struct {
	db     *gcpfake.RTDB
	config string
}

// noTerminalPoolWorld is that world at build version, with the given pools
// published: a development build's empty-pool hold stands whatever the
// installation is, a release's is lifted where there is nothing to read
// (empty_pool.go).
func noTerminalPoolWorld(t *testing.T, version, file string, pools ...any) *poolWorld {
	t.Helper()
	r, db := afterWriteFixture(t)
	n := rigDerived(v3Node(nil))
	n["allow_repos"] = []any{"github/acme/app"}
	n["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}, map[string]any{"name": "b", "type": "claude-oauth"}, map[string]any{"name": "c", "type": "claude-oauth"}}
	n["craft_pools"] = pools
	db.Set(projectpolicy.PathShared(), n)
	noAgentSession(t)
	noTerminal(t)
	withVersion(t, version)
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n  - { name: c, type: claude-oauth }\n"+file)
	return &poolWorld{db: db, config: os.Getenv("FUGARO_CONFIG")}
}

// run is one command over this world, and what it said.
func (w *poolWorld) run(t *testing.T, args string) (string, error) {
	t.Helper()
	_, errOut, err := execute(t, strings.Fields(args)...)
	return errOut, err
}

// node is the published node as it stands.
func (w *poolWorld) node() map[string]any {
	got, _ := w.db.Value(projectpolicy.PathShared()).(map[string]any)
	return got
}

// published is the node's craft_pools as JSON.
func (w *poolWorld) published() string {
	return jsonText(w.node()["craft_pools"])
}

// file is the config file as it stands.
func (w *poolWorld) file(t *testing.T) string {
	t.Helper()
	return readFileString(t, w.config)
}

// poolRouteNode is this world's node with the claude-* route going to pool.
func (w *poolWorld) poolRouteNode(pool string) {
	n := w.node()
	n["model_routing"] = map[string]any{"entries": []any{map[string]any{"match": "claude-*",
		"chain": []any{map[string]any{"kind": "pool", "pool": pool}, map[string]any{"kind": "anthropic"}}}}}
	w.db.Set(projectpolicy.PathShared(), n)
}

func TestNoTerminalPoolRmHoldsAPoolThePublishWouldEmpty(t *testing.T) {
	// b waits in the file: the published x lists a alone, so removing a leaves
	// the file's x with b, which the no-terminal publish leaves out.
	w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a", "b"), publishedPoolNode("x", "a"))
	before := w.file(t)
	errOut, err := w.run(t, "accounts pool rm x a --shared")
	if err == nil || !strings.Contains(ErrorText(err), "run `fugaro update` first") {
		t.Fatalf("got %v\n%s", err, errOut)
	}
	if w.file(t) != before {
		t.Error("the refused rm wrote the file")
	}
	if got := w.published(); got != `[{"members":["a"],"name":"x","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", got)
	}
}

// A move's from half is read the same way: what the account leaving leaves of
// the node's from is none, so the hold refuses it before anything is written.
func TestNoTerminalPoolMoveHoldsAPoolThePublishWouldEmpty(t *testing.T) {
	w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a", "b")+filePool("y", "o@example.com", "b"),
		publishedPoolNode("x", "a"), publishedPoolNode("y", "b"))
	before := w.file(t)
	errOut, err := w.run(t, "accounts pool move a --from x --to y --shared")
	if err == nil || !strings.Contains(ErrorText(err), "pools.x would be empty") {
		t.Fatalf("got %v\n%s", err, errOut)
	}
	if w.file(t) != before {
		t.Error("the refused move wrote the file")
	}
	if got := w.published(); got != `[{"members":["a"],"name":"x","owner":"o@example.com"},{"members":["b"],"name":"y","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", got)
	}
}

// The policy the destination is judged against may not be read: a move
// published blind could leave the account in no published pool, so it is
// refused unwritten (#5928).
func TestPoolMoveIsRefusedWhenThePolicyCannotBeRead(t *testing.T) {
	w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a", "b")+filePool("y", "o@example.com", "b"),
		publishedPoolNode("x", "a"), publishedPoolNode("y", "b"))
	w.db.DenyRead(projectpolicy.PathShared())
	before := w.file(t)
	errOut, err := w.run(t, "accounts pool move a --from x --to y --shared")
	if err == nil || !strings.Contains(ErrorText(err), "nothing was written") {
		t.Fatalf("got %v\n%s", err, errOut)
	}
	if w.file(t) != before {
		t.Error("the refused move wrote the file")
	}
}

// A config the publish already refuses is repaired with no terminal too, as at
// one (#7283).
func TestNoTerminalPoolEditSavesOverARefusedConfig(t *testing.T) {
	for _, args := range []string{"accounts pool rm x a --shared", "accounts pool move a --from x --to y --shared"} {
		w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a", "b")+filePool("y", "o@example.com", "b")+
			"model_routing:\n  - match: \"claude-*\"\n    chain:\n      - {kind: pool, pool: nope}\n      - {kind: anthropic}\n",
			publishedPoolNode("x", "a"), publishedPoolNode("y", "b"))
		before, published := w.file(t), w.published()
		errOut, err := w.run(t, args)
		if w.file(t) == before || err == nil || !strings.Contains(ErrorText(err), "is saved and is not live yet") {
			t.Errorf("%s: got %v\n%s", args, err, errOut)
		}
		if w.published() != published {
			t.Errorf("%s: craft_pools %s", args, w.published())
		}
	}
}

// One read that fails and then works never publishes a pool emptied while the
// hold stands.
func TestNoTerminalPoolEditSurvivesOneFailedRead(t *testing.T) {
	for _, args := range []string{"accounts pool rm x a --shared", "accounts pool move a --from x --to y --shared"} {
		for n := 1; n <= 40; n++ {
			w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a", "b")+filePool("y", "o@example.com", "b"),
				publishedPoolNode("x", "a"), publishedPoolNode("y", "b"))
			w.db.DenyNthRead(n)
			errOut, err := w.run(t, args)
			x, _ := w.node()["craft_pools"].([]any)[0].(map[string]any)
			if x["members"] == nil {
				t.Errorf("%s, read %d failed: published %s: %v\n%s", args, n, w.published(), err, errOut)
			}
		}
	}
}

func TestPoolRmIsRefusedWhenThePolicyCannotBeRead(t *testing.T) {
	w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a", "b"), publishedPoolNode("x", "a"))
	w.db.DenyRead(projectpolicy.PathShared())
	before := w.file(t)
	errOut, err := w.run(t, "accounts pool rm x a --shared")
	if err == nil || w.file(t) != before {
		t.Fatalf("got %v\n%s", err, errOut)
	}
}

// An unreadable policy is not "nothing emptied" (#6949).
func TestCutEmptiedPoolsReturnsAReadError(t *testing.T) {
	w := noTerminalPoolWorld(t, "dev", "pools:\n"+filePool("x", "o@example.com", "a"), publishedPoolNode("x", "a"))
	w.db.DenyRead(projectpolicy.PathShared())
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	cmd.SetContext(context.Background())
	old := []byte(w.file(t))
	if _, err := cutEmptiedPools(context.Background(), cmd, w.config, old, old, nil); err == nil {
		t.Error("an unreadable policy was judged to empty nothing")
	}
}

// A route that would lose its source is the cut's own refusal and not the
// pool's: the publish leaves the local edits out, the node keeps the members it
// had, and nothing is emptied — so no pool is held and no pool is said empty.
func TestNoTerminalPoolRmLeavesARoutedPoolToThePublish(t *testing.T) {
	w := noTerminalPoolWorld(t, "0.50.0", "pools:\n"+filePool("x", "o@example.com", "a", "b"), publishedPoolNode("x", "a"))
	w.poolRouteNode("x")
	errOut, err := w.run(t, "accounts pool rm x a --shared")
	if err == nil || !strings.Contains(ErrorText(err), "is saved and is not live yet") {
		t.Fatalf("got %v\n%s", err, errOut)
	}
	if got := w.published(); got != `[{"members":["a"],"name":"x","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", got)
	}
	if !strings.Contains(errOut, "the policy node is migrated without your local edits") {
		t.Errorf("want the publish's own reason:\n%s", errOut)
	}
	if strings.Contains(errOut, "pool x is empty") {
		t.Errorf("a pool the publish leaves alone is not emptied:\n%s", errOut)
	}
}

func TestAccountsSwitchHintWorksOnARoutedProject(t *testing.T) {
	releaseBuild(t, "0.50.0")
	// A pool of one, and a pool of one named after its account (F18).
	for _, pool := range []string{"paid", "team-a"} {
		t.Run(pool, func(t *testing.T) {
			typed(t)
			accounts := strings.Replace(poolCheckAccounts, "pool: paid", "pool: "+pool, 1)
			r := newAddRigWith(t, accounts+"default_claude_account: team-a\npools:\n  - name: "+pool+"\n    owner: test@example.com\n    members:\n      - team-a\n")
			want := "accounts pool rm " + pool + " team-a --shared"
			if _, _, err := execute(t, "accounts", "switch", "team-a", "team-b"); err == nil || !strings.Contains(err.Error(), "`fugaro "+want+"`") {
				t.Fatalf("got %v, want %s", err, want)
			}
			if out, errOut, err := execute(t, strings.Fields(want)...); err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if out, errOut, err := execute(t, "accounts", "switch", "team-a", "team-b"); err != nil {
				t.Fatalf("the switch after it: %v\n%s%s", err, out, errOut)
			}
			if got := r.addLocal(t).DefaultClaudeAccount; got != "team-b" {
				t.Errorf("default_claude_account %q", got)
			}
		})
	}
}

// publishedPools is a published project of accounts a, b and c with the given
// craft_pools, under a config that states file after the credentials.
func publishedPools(t *testing.T, file string, pools ...any) (publish func(string) (string, error), node func() string) {
	t.Helper()
	releaseBuild(t, "0.50.0")
	r, db := afterWriteFixture(t)
	n := rigDerived(v3Node(nil))
	n["allow_repos"] = []any{"github/acme/app"}
	n["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}, map[string]any{"name": "b", "type": "claude-oauth"}, map[string]any{"name": "c", "type": "claude-oauth"}}
	n["craft_pools"] = pools
	db.Set(projectpolicy.PathShared(), n)
	noAgentSession(t)
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n  - { name: c, type: claude-oauth }\n"+file)
	publish = func(args string) (string, error) {
		_, errOut, err := execute(t, strings.Fields(args)...)
		return errOut, err
	}
	return publish, func() string {
		got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
		return jsonText(got["craft_pools"])
	}
}

func publishedPoolNode(name string, members ...any) map[string]any {
	return map[string]any{"name": name, "owner": "o@example.com", "members": members}
}

func filePool(name, owner string, members ...string) string {
	s := "  - name: " + name + "\n"
	if owner != "" {
		s += "    owner: " + owner + "\n"
	}
	if len(members) > 0 {
		s += "    members:\n      - " + strings.Join(members, "\n      - ") + "\n"
	}
	return s
}

func TestAnEmptiedPoolIsSaidAfterARealPublish(t *testing.T) {
	run, node := publishedPools(t, "pools:\n"+filePool("x", "o@example.com", "a")+
		"model_routing:\n  - match: \"claude-*\"\n    chain:\n      - {kind: pool, pool: x}\n      - {kind: anthropic}\n",
		publishedPoolNode("x", "a"))
	typed(t) // the file's routes are new to the policy
	errOut, err := run("accounts pool rm x a --shared")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if got := node(); got != `[{"name":"x","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", got)
	}
	if want := "warning: pool x is empty: claude-* now uses the project's Anthropic key (paid)"; !strings.Contains(errOut, want) {
		t.Errorf("want %q:\n%s", want, errOut)
	}
}

// Undoing an add takes out what it added, and nothing only the policy has (D5129).
func TestAnEmptiedPoolKeepsWhatOnlyThePolicyHas(t *testing.T) {
	run, node := publishedPools(t, "", publishedPoolNode("x", "a", "b"))
	for _, c := range []string{"accounts pool add x c --shared", "accounts pool rm x c --shared"} {
		if errOut, err := run(c); err != nil {
			t.Fatalf("%s: %v\n%s", c, err, errOut)
		}
	}
	if got := node(); got != `[{"members":["a","b"],"name":"x","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", got)
	}
}

// A destination the publish leaves out would leave the account in no published pool.
func TestPoolMoveRefusesAnUnpublishableDestination(t *testing.T) {
	run, node := publishedPools(t, "pools:\n"+filePool("x", "o@example.com", "a", "b")+filePool("y", "", "c"),
		publishedPoolNode("x", "a", "b"))
	file := readFileString(t, os.Getenv("FUGARO_CONFIG"))
	before := node()
	_, err := run("accounts pool move a --to y --shared")
	if err == nil || !strings.Contains(err.Error(), "`fugaro accounts pool add y --shared --owner EMAIL`; nothing was written") {
		t.Errorf("got %v", err)
	}
	if node() != before || readFileString(t, os.Getenv("FUGARO_CONFIG")) != file {
		t.Errorf("the refused move wrote: %s", node())
	}
	if _, err = run("accounts pool move a --to nope --shared"); err == nil || !strings.Contains(err.Error(), "pool add nope a --shared --owner EMAIL") {
		t.Errorf("got %v", err)
	}
}

// The file's destination already lists the account and the published one does not.
func TestPoolMovePublishesAWaitingDestinationMember(t *testing.T) {
	run, node := publishedPools(t, "pools:\n"+filePool("x", "o@example.com", "a", "c")+filePool("y", "o@example.com", "b", "a"),
		publishedPoolNode("x", "a", "c"), publishedPoolNode("y", "b"))
	if errOut, err := run("accounts pool move a --from x --to y --shared"); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if got := node(); got != `[{"members":["c"],"name":"x","owner":"o@example.com"},{"members":["b","a"],"name":"y","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", got)
	}
}
