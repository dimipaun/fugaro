package cli

//fugaro:labels accounts

import (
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
