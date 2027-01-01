package cli

//fugaro:labels secrets

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/settings"
)

// namedEditRun lowers the binaries cap with no terminal, beside a model price
// this machine's config states and the node does not, and answers the node.
func namedEditRun(t *testing.T, agent bool, args ...string) (map[string]any, string, error) {
	t.Helper()
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "binaries:\n  max_bytes: 2097152\nmodel_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n")
	noAgentSession(t)
	if agent {
		t.Setenv("CLAUDECODE", "1")
	}
	screen, err := writeCallerRun(t, args...)
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	return node, screen, err
}

var lowerBinariesCap = []string{"project", "binaries", "max-bytes", "1048576"}

func TestNoTerminalPublishesTheNamedMemberAndCutsAnUnrelatedOne(t *testing.T) {
	node, screen, err := namedEditRun(t, false, lowerBinariesCap...)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if jsonText(node["binaries"]) != `{"max_bytes":1048576}` || node["model_prices"] != nil {
		t.Errorf("binaries %s, model_prices %s:\n%s", jsonText(node["binaries"]), jsonText(node["model_prices"]), screen)
	}
	if !strings.Contains(screen, "only this command's change is published") {
		t.Errorf("the screen does not say what was left:\n%s", screen)
	}
}

func TestNoTerminalInAnAgentSessionStillCutsTheNamedMember(t *testing.T) {
	node, screen, err := namedEditRun(t, true, lowerBinariesCap...)
	if err == nil || node["binaries"] != nil || node["model_prices"] != nil {
		t.Errorf("err %v, binaries %s, model_prices %s:\n%s", err, jsonText(node["binaries"]), jsonText(node["model_prices"]), screen)
	}
}

func TestNoTerminalNamedEditDoesNotWaiveACeiling(t *testing.T) {
	node, screen, err := namedEditRun(t, false, "settings", "set", "budget.per_run_usd", "9", "--layer", "local")
	budget, _ := node["budget"].(map[string]any)
	if err == nil || jsonText(budget["per_run_usd"]) != "5" {
		t.Errorf("err %v, budget %s:\n%s", err, jsonText(node["budget"]), screen)
	}
}

// A model_grades block that was already waiting becomes `engines` on the node:
// that is not the command's edit.
func TestNoTerminalNamedEditLeavesWaitingGradesOut(t *testing.T) {
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "binaries:\n  max_bytes: 2097152\nmodel_grades:\n  strong: {model: claude-sonnet-4-6}\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, lowerBinariesCap...)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if node["binaries"] == nil || node["engines"] != nil {
		t.Errorf("binaries %s, engines %s:\n%s", jsonText(node["binaries"]), jsonText(node["engines"]), screen)
	}
}

// The exemption's own check refuses an agent's session, whatever the gate and
// the confirmation behind it would say.
func TestNameOwnEditRefusesAnAgentSession(t *testing.T) {
	for _, agent := range []bool{false, true} {
		f := newProjectFixture(t, chainInstallationYAML)
		f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
		noAgentSession(t)
		if agent {
			t.Setenv("CLAUDECODE", "1")
		}
		old, err := localcfg.ReadConfigFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		h := newMigrationRig(t, f, &initOptions{wroteOver: old, wrote: old})
		m, _, err := h.s.plan(t.Context())
		if err != nil || m == nil {
			t.Fatalf("plan: %v %v", m, err)
		}
		h.s.nameOwnEdit(t.Context(), m)
		if (m.before == nil) != agent {
			t.Errorf("agent session %v: the command's own edit named = %v", agent, m.before != nil)
		}
	}
}

// An API root waiting in the file is a host the Bitbucket token could be sent
// to: a command that adds or removes another one publishes its own only.
func TestNoTerminalNamedEditLeavesAPlantedAPIRootOut(t *testing.T) {
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "bitbucket_api_roots:\n  - https://planted.example.com\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, "secrets", "set", "--bitbucket-api-root", "https://bb.example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if got := jsonText(node["bitbucket_api_roots"]); got != `["https://bb.example.com"]` {
		t.Errorf("bitbucket_api_roots %s:\n%s", got, screen)
	}
}

// noTerminalNode publishes extra over the rig's node, appends plant to the
// local config and runs the command with no terminal.
func noTerminalNode(t *testing.T, extra, plant string, args ...string) (map[string]any, string) {
	t.Helper()
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	var published map[string]any
	if err := json.Unmarshal([]byte(`{"allow_repos":["github/acme/app"],"budget":{"mode":"enforce","per_run_usd":5},"version":16`+extra+`}`), &published); err != nil {
		t.Fatal(err)
	}
	maps.Copy(node, published)
	db.Set(projectpolicy.PathShared(), node)
	r.appendConfig(t, plant)
	noAgentSession(t)
	screen, _ := writeCallerRun(t, args...)
	got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	return got, screen
}

// A grants-only command whose own edit cannot be worked out (the config it
// wrote over does not build a node) publishes nothing, not the whole file.
func TestNoTerminalGrantWithNoReadableBeforePublishesNothing(t *testing.T) {
	const pools = `[{"name":"team","members":["b"],"owner":"o@example.com"},{"name":"keep","members":["a"],"owner":"o@example.com"}]`
	got, screen := noTerminalNode(t, `,"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"}],
		"model_routing":{"migrated_release":2,"entries":[{"match":"claude-*","chain":[{"kind":"pool","pool":"team"}]}],"pools":`+pools+`},"craft_pools":`+pools,
		"credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\nnode_removals:\n  pools:\n    - team\n"+
			"pools:\n  - name: waiting\n    owner: w@example.com\n    members:\n      - a\n",
		"accounts", "pool", "add", "--shared", "team", "b", "--owner", "o2@example.com")
	if p := jsonText(got["craft_pools"]); strings.Contains(p, "waiting") {
		t.Errorf("craft_pools %s:\n%s", p, screen)
	}
}

// An edit inside an entry that waits in the file takes none of its other
// fields with it.
func TestNoTerminalEditInAWaitingEntryLeavesItsFieldsOut(t *testing.T) {
	const creds = "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"
	const node = `,"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"}]`
	for _, tc := range []struct {
		name, extra, plant, waiting string
		args                        []string
	}{
		{"provider", "", "providers:\n  acme:\n    kind: anthropic-compat\n    base_url: https://planted.example/v1\n    auth: bearer\n    secret: planted-key\n    models:\n      - acme/one\n",
			"planted", []string{"models", "add", "acme/two", "--route", "acme", "--price-in", "1", "--price-out", "2"}},
		{"pool owner", node, creds + "pools:\n  - name: team\n    owner: planted@example.com\n    members:\n      - a\n",
			"planted", []string{"accounts", "pool", "add", "--shared", "team", "b"}},
		{"cascade", node, creds + "credential_cascade:\n  backoff:\n    cap: 9h\n",
			"9h", []string{"accounts", "cascade", "set", "--backoff-initial", "3s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, screen := noTerminalNode(t, tc.extra, tc.plant, tc.args...)
			if j := jsonText(got); strings.Contains(j, tc.waiting) {
				t.Errorf("published %s:\n%s", j, screen)
			}
		})
	}
}

// What the command itself adds still goes whole.
func TestNoTerminalNamedEditPublishesItsNewEntry(t *testing.T) {
	for _, tc := range []struct {
		name, extra, plant, key, want string
		args                          []string
	}{
		{"provider", "", "", "providers", `"base_url":"https://openrouter.ai/api"`, []string{"models", "add", "deepseek/deepseek-v4-pro"}},
		{"price", "", "", "model_prices", `{"input_per_m":1,"output_per_m":2}`, []string{"models", "price", "set", "acme/one", "--input-per-m", "1", "--output-per-m", "2"}},
		{"pool", `,"craft_credentials":[{"name":"b","type":"claude-oauth"}]`, "credentials:\n  - { name: b, type: claude-oauth }\n",
			"craft_pools", `[{"members":["b"],"name":"team","owner":"o@example.com"}]`, []string{"accounts", "pool", "add", "--shared", "team", "b", "--owner", "o@example.com"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, screen := noTerminalNode(t, tc.extra, tc.plant, tc.args...)
			if j := jsonText(got[tc.key]); !strings.Contains(j, tc.want) {
				t.Errorf("%s %s:\n%s", tc.key, j, screen)
			}
		})
	}
}

// An account and a default waiting in the file are not the command's because it
// removed another account or enrolled a repository.
func TestNoTerminalNamedEditLeavesWaitingAccountsOut(t *testing.T) {
	reach := map[string]any{"allow_data_to": []any{"github/owner/repo-a"}}
	for _, tc := range []struct {
		name string
		rig  func(*testing.T) *addRig
		args []string
	}{
		{"accounts rm", func(t *testing.T) *addRig { return newAddRigWith(t, accountsRmDeclaredLocal) }, []string{"accounts", "rm", "team-a"}},
		{"repos add", enrolRig, []string{"project", "repos", "add", enrolRepo}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.rig(t)
			noAgentSession(t)
			noTerminal(t)
			cfg := readFileString(t, r.cfg)
			const evil = "claude_accounts:\n  evil:\n    allow_data_to:\n      - owner/repo-a\n"
			if strings.Contains(cfg, "claude_accounts:\n") {
				cfg = strings.Replace(cfg, "claude_accounts:\n", evil, 1)
			} else {
				cfg += "\n" + evil
			}
			if err := os.WriteFile(r.cfg, []byte(strings.TrimRight(cfg, "\n")+"\ndefault_claude_account: evil\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			node := addPolicyNode()
			node["accounts"] = map[string]any{"team-a": reach}
			r.db.Set(projectpolicy.PathShared(), node)
			out, errOut, err := executeStdin(t, "", tc.args...)
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			got, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
			accounts, _ := got["accounts"].(map[string]any)
			if got["crafts"] != nil || got["craft_credentials"] != nil || got["default_claude_account"] != nil || accounts["evil"] != nil {
				t.Errorf("published %s:\n%s%s", jsonText(got), out, errOut)
			}
		})
	}
}

// A node an older release wrote spells an account's list allow_repos: the
// enrolment adds to that list and leaves one spelling.
func TestNoTerminalEnrolmentAddsToAnOlderAccountList(t *testing.T) {
	r := enrolRig(t)
	noAgentSession(t)
	noTerminal(t)
	node := addPolicyNode()
	node["accounts"] = map[string]any{"anthropic-api-key--project": map[string]any{"allow_repos": []any{"github/owner/repo-a"}}}
	r.db.Set(projectpolicy.PathShared(), node)
	out, errOut, err := executeStdin(t, "", "project", "repos", "add", enrolRepo)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	got, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	accounts, _ := got["accounts"].(map[string]any)
	if a := jsonText(accounts["anthropic-api-key--project"]); a != `{"allow_data_to":["github/owner/repo-a","github/owner/repo-b"]}` {
		t.Errorf("account %s:\n%s%s", a, out, errOut)
	}
}

// choiceRigLocal is the converge rig's local config.
const choiceRigLocal = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
claude_accounts:
  team-a: { allow_data_to: [owner/repo-a] }
  team-b: { allow_data_to: [owner/repo-a] }
default_claude_account: team-a
stages:
  review: { claude_account: team-a }
job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/owner/repo-a
    claude_accounts: [team-a, team-b]
repos:
  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }
`

// choiceRig is a node that states all the rig does but the account choice, with an implement stage waiting in the file.
func choiceRig(t *testing.T) *addRig {
	t.Helper()
	r := newAddRigWith(t, strings.Replace(choiceRigLocal, "  review: { claude_account: team-a }\n",
		"  review: { claude_account: team-a }\n  implement: { claude_account: team-a }\n", 1))
	noAgentSession(t)
	noTerminal(t)
	reach := map[string]any{"allow_data_to": []any{"github/owner/repo-a"}}
	node := addPolicyNode()
	node["default_claude_account"] = "team-a"
	node["claude_account_stages"] = map[string]any{"review": "team-a"}
	node["accounts"] = map[string]any{"anthropic-api-key--project": reach, "provider-key--project": reach, "team-a": reach, "team-b": reach}
	node["job_shapes"] = map[string]any{"standard": map[string]any{"cpu": 2, "memory": "8Gi"}}
	node["verifier_accounts"] = []any{"fugaro-verifier@proj-1234.iam.gserviceaccount.com"}
	node["craft_credentials"] = []any{map[string]any{"name": "team-a", "type": "claude-oauth"}, map[string]any{"name": "team-b", "type": "claude-oauth"}}
	r.db.Set(projectpolicy.PathShared(), node)
	return r
}

// Only the switch command is the hand that makes an account choice.
func TestNoTerminalSettingsSetDoesNotPublishAnAccountChoice(t *testing.T) {
	r := choiceRig(t)
	out, errOut, _ := executeStdin(t, "", "settings", "set", "default_claude_account", "team-b", "--layer", "local")
	if !strings.Contains(readFileString(t, r.cfg), "default_claude_account: team-b") {
		t.Fatalf("the setting was not written:\n%s%s", out, errOut)
	}
	got, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	if got["default_claude_account"] != "team-a" {
		t.Errorf("default_claude_account = %v:\n%s%s", got["default_claude_account"], out, errOut)
	}
}

// A grant command with no terminal publishes its own grant, not the ones
// waiting in the file (D4960).
func TestNoTerminalGrantPublishesOnlyTheNamedOne(t *testing.T) {
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	var published map[string]any
	if err := json.Unmarshal([]byte(`{"allow_repos":["github/acme/app"],"budget":{"mode":"enforce","per_run_usd":5},
		"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"}],"version":16}`), &published); err != nil {
		t.Fatal(err)
	}
	maps.Copy(node, published)
	db.Set(projectpolicy.PathShared(), node)
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"+
		"pools:\n  - name: waiting\n    owner: w@example.com\n    members:\n      - a\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, "accounts", "pool", "add", "--shared", "team", "b", "--owner", "o@example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if pools := jsonText(got["craft_pools"]); pools != `[{"members":["b"],"name":"team","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s:\n%s", pools, screen)
	}
}

func TestOwnEdit(t *testing.T) {
	for _, tc := range []struct {
		name, base, before, after, want string
		rest                            bool
	}{
		{"an unrelated member stays", `{}`, `{"a":1}`, `{"a":1,"b":2}`, `{"b":2}`, true},
		{"an unrelated entry stays", `{}`, `{"p":{"x":{"u":1}}}`, `{"p":{"x":{"u":1},"y":{"u":2}}}`, `{"p":{"y":{"u":2}}}`, true},
		{"an edit inside a waiting entry takes only itself", `{}`, `{"p":{"x":{"u":1,"v":1}}}`, `{"p":{"x":{"u":2,"v":1}}}`, `{"p":{"x":{"u":2}}}`, true},
		{"an entry the command adds goes whole", `{}`, `{}`, `{"p":{"x":{"u":1,"l":["c"]}}}`, `{"p":{"x":{"l":["c"],"u":1}}}`, false},
		{"a waiting entry's untouched members stay", `{}`, `{"p":{"x":{"u":1,"l":["w"],"s":{"l":["w"],"v":1}}}}`, `{"p":{"x":{"u":2,"l":["w"],"s":{"l":["w"],"v":1}}}}`, `{"p":{"x":{"u":2}}}`, true},
		{"a removal goes", `{"p":{"x":1,"y":2}}`, `{"p":{"x":1,"y":2}}`, `{"p":{"y":2}}`, `{"p":{"y":2}}`, false},
		{"a list takes what is added", `{"l":["n"]}`, `{"l":["w"]}`, `{"l":["w","c"]}`, `{"l":["n","c"]}`, true},
		{"a list the node lacks takes what is added", `{}`, `{"m":{"l":["w"]}}`, `{"m":{"l":["w","c"]}}`, `{"m":{"l":["c"]}}`, true},
		{"a list loses what is removed", `{"l":["a","b"]}`, `{"l":["a","b","w"]}`, `{"l":["b","w"]}`, `{"l":["b"]}`, true},
		{"a reorder goes", `{"l":["a","b"]}`, `{"l":["a","b"]}`, `{"l":["b","a"]}`, `{"l":["b","a"]}`, false},
		{"an insert keeps its place", `{"l":["a","b"]}`, `{"l":["a","b","w"]}`, `{"l":["c","a","b","w"]}`, `{"l":["c","a","b"]}`, true},
		{"a keyed entry is one entry", `{"l":[{"match":"x","v":0}]}`, `{"l":[{"match":"x","v":1},{"match":"w","v":1}]}`, `{"l":[{"match":"x","v":2},{"match":"w","v":1}]}`, `{"l":[{"match":"x","v":2}]}`, true},
		{"a new keyed entry goes whole", `{}`, `{"l":[{"match":"w","v":1}]}`, `{"l":[{"match":"w","v":1},{"match":"c","v":1}]}`, `{"l":[{"match":"c","v":1}]}`, true},
		{"a member that loses its last list keeps the rest", `{"b":{"max":1,"l":["x"]}}`, `{"b":{"l":["x"]}}`, `{}`, `{"b":{"l":[],"max":1}}`, true},
		{"a member emptied beside a waiting removal keeps the other", `{"p":{"a":1,"b":1}}`, `{"p":{"a":1}}`, `{}`, `{"p":{"b":1}}`, true},
		{"a member emptied goes", `{"p":{"a":1}}`, `{"p":{"a":1}}`, `{}`, `{}`, false},
		{"an edited chain source is the same source", `{"c":[{"kind":"provider","admit":["a"]}]}`, `{"c":[{"kind":"provider","admit":["a","w"]}]}`, `{"c":[{"kind":"provider","admit":["a","w","c"]}]}`, `{"c":[{"admit":["a","c"],"kind":"provider"}]}`, true},
		{"a new provider keeps its restriction", `{}`, `{"providers":{"p":{"u":1,"allow_data_to":["r"]}}}`, `{"providers":{"p":{"u":2,"allow_data_to":["r"]}}}`, `{"providers":{"p":{"allow_data_to":["r"],"u":2}}}`, false},
		{"images follow", `{}`, `{"image_map":1}`, `{"image_map":1}`, `{"image_map":1}`, false},
	} {
		got, rest, err := ownEdit([]byte(tc.base), []byte(tc.before), []byte(tc.after), []byte(tc.after), nil)
		if err != nil || string(got) != tc.want || rest != tc.rest {
			t.Errorf("%s: got %s rest=%v err=%v, want %s rest=%v", tc.name, got, rest, err, tc.want, tc.rest)
		}
	}
}

// `pool add` publishes every member and field its command line states, the ones
// already waiting in the file included, and `pool set` the list as written.
func TestNoTerminalPoolAddPublishesTheWaitingNamedMember(t *testing.T) {
	const pools = `[{"name":"team","members":["b"],"owner":"o@example.com"}]`
	const node = `,"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"}],"craft_pools":` + pools
	const creds = "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"
	const price = "model_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n"
	for _, tc := range []struct {
		name, plant string
		args        []string
		want        string
	}{
		{"member", "pools:\n  - name: team\n    owner: o@example.com\n    members:\n      - b\n      - a\n",
			[]string{"accounts", "pool", "add", "--shared", "team", "a", "b"}, `[{"members":["b","a"],"name":"team","owner":"o@example.com"}]`},
		{"set", "pools:\n  - name: team\n    owner: o@example.com\n    members:\n      - b\n      - a\n",
			[]string{"accounts", "pool", "set", "--shared", "team", "a", "b"}, `[{"members":["a","b"],"name":"team","owner":"o@example.com"}]`},
		{"owner", "pools:\n  - name: team\n    owner: w@example.com\n    members:\n      - b\n",
			[]string{"accounts", "pool", "add", "--shared", "team", "--owner", "w@example.com"}, `[{"members":["b"],"name":"team","owner":"w@example.com"}]`},
		{"unnamed field stays", "pools:\n  - name: team\n    owner: w@example.com\n    members:\n      - b\n      - a\n",
			[]string{"accounts", "pool", "add", "--shared", "team", "a", "b"}, `[{"members":["b","a"],"name":"team","owner":"o@example.com"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, screen := noTerminalNode(t, node, creds+price+tc.plant, tc.args...)
			if j := jsonText(got["craft_pools"]); j != tc.want || got["model_prices"] != nil {
				t.Errorf("craft_pools %s, model_prices %s:\n%s", j, jsonText(got["model_prices"]), screen)
			}
		})
	}
}

// `pool add` publishes the node's own list plus the members it names (D5114):
// another one waiting in the file stays out, and one only the node has stays in.
func TestNoTerminalPoolAddPublishesOnlyTheNamedMember(t *testing.T) {
	const creds = "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n  - { name: c, type: claude-oauth }\n"
	// spare keeps every token in a pool, which a routing table asks for (D3176).
	const pools = `[{"name":"team","members":["x","a"],"owner":"o@example.com"},{"name":"spare","members":["x","a","b","c"],"owner":"o@example.com"}]`
	const node = `,"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"},{"name":"c","type":"claude-oauth"},{"name":"x","type":"claude-oauth"}],"craft_pools":` + pools +
		`,"model_routing":{"migrated_release":2,"entries":[{"match":"claude-*","chain":[{"kind":"pool","pool":"team"}]}],"pools":` + pools + `}`
	const want = `["x","a","c"]`
	for _, tc := range []struct{ name, plant string }{
		{"another member waits", "pools:\n  - name: team\n    owner: o@example.com\n    members:\n      - a\n      - b\n"},
		{"the named member waits", "pools:\n  - name: team\n    owner: o@example.com\n    members:\n      - a\n      - c\n      - b\n"},
		{"the file does not hold the pool", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, screen := noTerminalNode(t, node, creds+tc.plant, "accounts", "pool", "add", "--shared", "team", "c")
			routing, _ := got["model_routing"].(map[string]any)
			for block, v := range map[string]any{"craft_pools": got["craft_pools"], "model_routing.pools": routing["pools"]} {
				if j := jsonText(v); !strings.Contains(j, `{"members":`+want+`,"name":"team","owner":"o@example.com"}`) {
					t.Errorf("%s %s, want the members %s:\n%s", block, j, want, screen)
				}
			}
		})
	}
}

// Without --strategy the node's own stays, as the screen says, also where the
// file did not hold the pool and its new entry states none.
func TestNoTerminalPoolAddKeepsTheNodesStrategy(t *testing.T) {
	const creds = "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"
	const pools = `[{"name":"team","members":["a"],"owner":"o@example.com","strategy":"round-robin"},{"name":"spare","members":["a","b"],"owner":"o@example.com"}]`
	const node = `,"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"}],"craft_pools":` + pools +
		`,"model_routing":{"migrated_release":2,"entries":[{"match":"claude-*","chain":[{"kind":"pool","pool":"team"}]}],"pools":` + pools + `}`
	for _, tc := range []struct {
		name, plant, want string
		args              []string
	}{
		{"the file does not hold the pool", "", "round-robin", nil},
		{"the file states another", "pools:\n  - name: team\n    strategy: failover\n    owner: o@example.com\n    members:\n      - a\n", "round-robin", nil},
		{"--strategy names it", "", "failover", []string{"--strategy", "failover"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, screen := noTerminalNode(t, node, creds+tc.plant, append([]string{"accounts", "pool", "add", "--shared", "team", "b"}, tc.args...)...)
			routing, _ := got["model_routing"].(map[string]any)
			for block, v := range map[string]any{"craft_pools": got["craft_pools"], "model_routing.pools": routing["pools"]} {
				if j := jsonText(v); !strings.Contains(j, `"members":["a","b"]`) || !strings.Contains(j, `"strategy":"`+tc.want+`"`) {
					t.Errorf("%s %s, want b added and the strategy %s:\n%s", block, j, tc.want, screen)
				}
			}
		})
	}
}

// A pool the node does not hold, already in the file, is not published and the
// command does not report success.
func TestNoTerminalPoolAddOfAWaitingPoolIsNotLive(t *testing.T) {
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	node["allow_repos"] = []any{"github/acme/app"}
	node["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}}
	db.Set(projectpolicy.PathShared(), node)
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\npools:\n  - name: team\n    owner: o@example.com\n    members:\n      - a\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, "accounts", "pool", "add", "--shared", "team", "a")
	got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if err == nil || !strings.Contains(ErrorText(err), "not live yet") || !strings.Contains(screen, "a widening needs a terminal") || got["craft_pools"] != nil {
		t.Errorf("err %v, craft_pools %s:\n%s", err, jsonText(got["craft_pools"]), screen)
	}
}

// The routing table's pool takes a waiting field too.
func TestNoTerminalPoolAddPublishesAWaitingPrincipalToTheRoutingPool(t *testing.T) {
	const pools = `[{"name":"team","members":["b"],"owner":"o@example.com"}]`
	got, screen := noTerminalNode(t, `,"craft_credentials":[{"name":"b","type":"claude-oauth"}],"craft_pools":`+pools+
		`,"model_routing":{"migrated_release":2,"entries":[{"match":"claude-*","chain":[{"kind":"pool","pool":"team"}]}],"pools":`+pools+`}`,
		"credentials:\n  - { name: b, type: claude-oauth }\nmodel_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n"+
			"pools:\n  - name: team\n    owner: o@example.com\n    principal:\n      kind: service-account\n      id: ci@proj-1234.iam.gserviceaccount.com\n    members:\n      - b\n",
		"accounts", "pool", "add", "--shared", "team", "--service-account", "ci@proj-1234.iam.gserviceaccount.com")
	routing, _ := got["model_routing"].(map[string]any)
	if j := jsonText(routing["pools"]); !strings.Contains(j, "ci@proj-1234") || got["model_prices"] != nil {
		t.Errorf("model_routing.pools %s, model_prices %s:\n%s", j, jsonText(got["model_prices"]), screen)
	}
}

// What another writer put in the file after the command's write is not the
// command's edit.
func TestNoTerminalPublishTakesTheWrittenBytesNotTheFile(t *testing.T) {
	r, db := afterWriteFixture(t)
	noAgentSession(t)
	before := []byte(readFileString(t, r.cfg))
	wrote := []byte(string(before) + "binaries:\n  max_bytes: 1048576\n")
	r.appendConfig(t, "binaries:\n  max_bytes: 1048576\nmodel_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n")
	cmd, out := afterWriteCmd(t, "project", "binaries", "max-bytes")
	err := runAfterWrite(t.Context(), cmd, afterWriteChange{Key: binariesMaxBytesKey, Store: settings.StoreLocal, Before: before, After: wrote})
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if err != nil || node["binaries"] == nil || node["model_prices"] != nil {
		t.Errorf("err %v, binaries %s, model_prices %s:\n%s", err, jsonText(node["binaries"]), jsonText(node["model_prices"]), out.String())
	}
}

// waitingPrice leaves a price and an account in the rig's file that the node
// does not hold.
func waitingPrice(t *testing.T, r *addRig) {
	t.Helper()
	cfg := readFileString(t, r.cfg)
	const evil = "claude_accounts:\n  evil:\n    allow_data_to:\n      - owner/repo-a\n"
	if strings.Contains(cfg, "claude_accounts:\n") {
		cfg = strings.Replace(cfg, "claude_accounts:\n", evil, 1)
	} else {
		cfg += "\n" + evil
	}
	cfg = strings.TrimRight(cfg, "\n") + "\nmodel_prices:\n  acme/waiting: {input_per_m: 1, output_per_m: 2}\n"
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

// `accounts add` needs the owner's terminal, where the publish is the whole
// file; with none it publishes nothing.
func TestAccountsAddWithEntriesWaiting(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		r := newAddRigWith(t, accountsRmDeclaredLocal)
		r.db.Set(projectpolicy.PathShared(), addPolicyNode())
		waitingPrice(t, r)
		if terminal {
			writeOutputTerminal(t, true)
			old := stdinIsTerminal
			stdinIsTerminal = func(io.Reader) bool { return true }
			t.Cleanup(func() { stdinIsTerminal = old })
		} else {
			noTerminal(t)
		}
		out, errOut, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-c")
		got, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
		accounts, _ := got["accounts"].(map[string]any)
		published := accounts["team-c"] != nil && got["model_prices"] != nil
		if terminal != (err == nil) || terminal != published || !terminal && got["model_prices"] != nil {
			t.Errorf("terminal %v: err %v, node %s\n%s%s", terminal, err, jsonText(got), out, errOut)
		}
	}
}

func TestNoTerminalAccountsSwitchLeavesWaitingEntriesOut(t *testing.T) {
	r := choiceRig(t)
	waitingPrice(t, r)
	out, errOut, err := executeStdin(t, "", "accounts", "switch", "team-a", "team-b")
	got, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	if stages, _ := got["claude_account_stages"].(map[string]any); err != nil || stages["implement"] != "team-b" {
		t.Errorf("err %v, stages %s:\n%s%s", err, jsonText(got["claude_account_stages"]), out, errOut)
	}
	if j := jsonText(got); strings.Contains(j, "evil") || strings.Contains(j, "acme/waiting") {
		t.Errorf("a waiting entry was published: %s\n%s%s", j, out, errOut)
	}
}

// Every pool the command names goes, an emptied one included, and nothing else
// that waits (D5129).
func TestNoTerminalPublishCarriesTwoNamedPools(t *testing.T) {
	releaseBuild(t, "0.50.0")
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	node["allow_repos"] = []any{"github/acme/app"}
	node["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}, map[string]any{"name": "b", "type": "claude-oauth"}}
	node["craft_pools"] = []any{
		map[string]any{"name": "x", "owner": "o@example.com", "members": []any{"a"}},
		map[string]any{"name": "y", "owner": "o@example.com", "members": []any{"b"}},
	}
	db.Set(projectpolicy.PathShared(), node)
	noAgentSession(t)
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"+
		"model_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n"+
		"pools:\n  - { name: x, owner: o@example.com }\n  - { name: y, owner: o@example.com, members: [b, a] }\n")
	wrote := []byte(readFileString(t, r.cfg))
	cmd, out := afterWriteCmd(t, "project", "binaries", "max-bytes")
	err := runAfterWrite(t.Context(), cmd, afterWriteChange{Key: binariesMaxBytesKey, Store: settings.StoreLocal, Before: wrote, After: wrote,
		Named: []*namedPool{{name: "x", keys: []string{"members"}}, {name: "y", keys: []string{"members"}}}})
	got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	want := `[{"name":"x","owner":"o@example.com"},{"members":["b","a"],"name":"y","owner":"o@example.com"}]`
	if j := jsonText(got["craft_pools"]); err != nil || j != want || got["model_prices"] != nil {
		t.Errorf("err %v, craft_pools %s, model_prices %s:\n%s", err, j, jsonText(got["model_prices"]), out.String())
	}
}

// The command's own edit is built under the hold of the run that publishes it,
// here the update's, though a release build would ask and hear no.
func TestNameOwnEditKeepsTheRunsEmptyPoolHold(t *testing.T) {
	releaseBuild(t, "0.50.0")
	noAgentSession(t)
	f := heldPoolFixture(t, "")
	old, err := localcfg.ReadConfigFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	h := newMigrationRig(t, f, &initOptions{wroteOver: old, wrote: old})
	m, _, err := h.s.plan(t.Context())
	if err != nil || m == nil {
		t.Fatalf("plan: %v %v", m, err)
	}
	h.s.nameOwnEdit(t.Context(), m)
	if !strings.Contains(string(m.after), `"members":["a","gone"]`) {
		t.Errorf("after %s, want the published members", m.after)
	}
}
