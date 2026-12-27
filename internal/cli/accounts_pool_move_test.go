package cli

//fugaro:labels accounts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

// A member waiting in the file is left out of a no-terminal publish, so a pool
// the file still lists can reach the node empty: the hold refuses it (D5129).
func TestNoTerminalPoolRmHoldsAPoolThePublishWouldEmpty(t *testing.T) {
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	node["allow_repos"] = []any{"github/acme/app"}
	node["craft_credentials"] = []any{
		map[string]any{"name": "a", "type": "claude-oauth"},
		map[string]any{"name": "b", "type": "claude-oauth"},
	}
	node["craft_pools"] = []any{
		map[string]any{"name": "x", "owner": "o@example.com", "members": []any{"a"}},
	}
	db.Set(projectpolicy.PathShared(), node)
	noAgentSession(t)
	noTerminal(t)
	// The rig's world is a release with no credentials service to read, whose
	// hold is lifted; a development build holds whatever the installation is.
	withVersion(t, "dev")
	// b waits in the file: the published x lists a alone, so removing a leaves
	// the file's x with b, which the no-terminal publish leaves out.
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"+
		"pools:\n  - name: x\n    owner: o@example.com\n    members:\n      - a\n      - b\n")
	before := readFileString(t, os.Getenv("FUGARO_CONFIG"))
	out, errOut, err := execute(t, "accounts", "pool", "rm", "x", "a", "--shared")
	if err == nil || !strings.Contains(ErrorText(err), "run `fugaro update` first") {
		t.Fatalf("got %v\n%s%s", err, out, errOut)
	}
	if readFileString(t, os.Getenv("FUGARO_CONFIG")) != before {
		t.Error("the refused rm wrote the file")
	}
	if got, _ := db.Value(projectpolicy.PathShared()).(map[string]any); jsonText(got["craft_pools"]) != `[{"members":["a"],"name":"x","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s", jsonText(got["craft_pools"]))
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
