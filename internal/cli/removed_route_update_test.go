package cli

//fugaro:labels update,routing,craft

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

const (
	routedModel  = "deepseek/deepseek-v4.1-flash"
	routedOther  = "deepseek/deepseek-v4.1-pro"
	removedModel = "mistralai/mistral-5-flash"
	removedOther = "mistralai/mistral-5-large"
)

var routeLeft = routing.Table{{Match: "deepseek/*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter"}}}}

// removedRouteRig is a project published with block beside a routed coder, its
// file still routing the model block names.
func removedRouteRig(t *testing.T, block string) *convergeRig {
	t.Helper()
	doc := strings.NewReplacer("crafts:\n  coder: { models: ["+routedModel+", "+removedModel+"] }\n", block,
		"model_routing:\n", "model_routing:\n  - { match: \"mistralai/*\", chain: [{ kind: provider, provider: openrouter }] }\n").Replace(listUpdateYAML)
	if !strings.Contains(doc, block) {
		t.Fatalf("the rig's config did not take the block:\n%s", doc)
	}
	r, _, _ := catalogStaleRigYAML(t, doc, thisReleaseBuild(), thisReleaseBuild())
	fakeTerminal(t)
	return r
}

// asBudgetAdmin makes the caller of what follows an admin of the project.
func asBudgetAdmin(t *testing.T) {
	t.Helper()
	editProject(t, func(doc []byte) ([]byte, error) {
		return yamledit.AddListItem(doc, []string{"terraform", "budget_admins"}, "user:ops@example.com")
	})
	old := userCallerLookup
	userCallerLookup = func(context.Context) (string, error) { return "user:ops@example.com", nil }
	t.Cleanup(func() { userCallerLookup = old })
}

// editProject applies edits to this machine's project file.
func editProject(t *testing.T, edits ...func([]byte) ([]byte, error)) {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	doc, err := os.ReadFile(path)
	for _, edit := range edits {
		if err == nil {
			doc, err = edit(doc)
		}
	}
	if err == nil {
		err = os.WriteFile(path, doc, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func dropKey(path ...string) func([]byte) ([]byte, error) {
	return func(doc []byte) ([]byte, error) { return yamledit.RemoveKey(doc, path) }
}

func setKey(value string, path ...string) func([]byte) ([]byte, error) {
	return func(doc []byte) ([]byte, error) { return yamledit.SetScalar(doc, path, value) }
}

func dropRoute(doc []byte) ([]byte, error) { return localcfg.SetModelRouting(doc, routeLeft) }

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", args...)
	if err != nil {
		t.Fatalf("%q: %v\n%s%s", args, err, out, errOut)
	}
	return out + errOut
}

func routesOf(node *projectpolicy.Policy) []string {
	var out []string
	for _, e := range node.ModelRouting.Entries {
		out = append(out, e.Match)
	}
	return out
}

// A model the node keeps because the file is silent on it keeps its route too,
// until the command the update names takes the model off (#7014).
func TestUpdateKeepsTheRouteOfAModelItKeeps(t *testing.T) {
	const coder = "crafts:\n  coder: { model: " + routedModel + " }\n"
	ofCraft := func(name string) func(*projectpolicy.Policy) config.Craft {
		return func(p *projectpolicy.Policy) config.Craft { return p.Crafts.Of(name) }
	}
	for name, c := range map[string]struct {
		block  string
		edit   []func([]byte) ([]byte, error)
		craft  func(*projectpolicy.Policy) config.Craft
		kept   []string
		remove []string
	}{
		"an engine cut to an effort": {
			block:  coder + "engines:\n  deep: { crafts: { coder: { model: " + removedModel + " } } }\n",
			edit:   []func([]byte) ([]byte, error){dropKey("engines", "deep", "crafts", "coder", "model"), setKey("high", "engines", "deep", "crafts", "coder", "effort")},
			craft:  func(p *projectpolicy.Policy) config.Craft { return p.Engines["deep"].Crafts[config.CraftCoder] },
			kept:   []string{removedModel},
			remove: []string{"engines", "set", "deep", "--craft", "coder=" + routedModel},
		},
		"the test selector": {
			block:  coder + "  test-selector: { model: " + removedModel + " }\n",
			edit:   []func([]byte) ([]byte, error){dropKey("crafts", "test-selector")},
			craft:  ofCraft(config.CraftTestSelector),
			kept:   []string{removedModel},
			remove: []string{"accounts", "craft", "rm", "test-selector"},
		},
		"the security review": {
			block:  coder + "  security-review: { model: " + removedModel + " }\n",
			edit:   []func([]byte) ([]byte, error){dropKey("crafts", "security-review")},
			craft:  ofCraft(config.CraftSecurityReview),
			kept:   []string{removedModel},
			remove: []string{"accounts", "craft", "rm", "security-review"},
		},
		"a model list": {
			block:  coder + "  merge-judge: { models: [" + removedModel + ", " + removedOther + "] }\n",
			edit:   []func([]byte) ([]byte, error){dropKey("crafts", "merge-judge")},
			craft:  ofCraft(config.CraftMergeJudge),
			kept:   []string{removedModel, removedOther},
			remove: []string{"accounts", "craft", "rm", "merge-judge"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := removedRouteRig(t, c.block)
			nodeWrites := (&mapRetireRig{db: r.db}).nodeWrites
			mustRun(t, "update")
			held := c.craft(selectorNode(t, r))
			if held.Model != removedModel {
				t.Fatalf("first: the node runs %+v", held)
			}

			editProject(t, append(slices.Clone(c.edit), dropRoute, setKey(routedOther, "crafts", "coder", "model"))...)
			said := mustRun(t, "update")
			node := selectorNode(t, r)
			got := c.craft(node)
			got.Effort = ""
			if got != held {
				t.Errorf("the node runs %+v, want %+v kept", got, held)
			}
			if want := append([]string{"deepseek/*"}, c.kept...); !slices.Equal(routesOf(node), want) {
				t.Errorf("the node routes %q, want %q", routesOf(node), want)
			}
			if node.Crafts.Coder.Model != routedOther {
				t.Errorf("the rest of the edit is not published: %+v", node.Crafts.Coder)
			}
			for _, model := range c.kept {
				line := ""
				for _, l := range strings.Split(said+newestLog(t, "update"), "\n") {
					if strings.Contains(l, model+" stays published with its route") {
						line = l
					}
				}
				if !strings.Contains(line, "`fugaro "+strings.Join(c.remove[:3], " ")) {
					t.Errorf("no line names %s and the command that removes it: %q\n%s", model, line, said)
				}
			}

			writes := nodeWrites()
			mustRun(t, "update")
			if nodeWrites() != writes {
				t.Errorf("a second update wrote the node again: %q", routesOf(selectorNode(t, r)))
			}

			asBudgetAdmin(t)
			mustRun(t, c.remove...)
			mustRun(t, "update")
			node = selectorNode(t, r)
			if got := c.craft(node).Model; got == removedModel {
				t.Errorf("the node still runs %s after %q", got, c.remove)
			}
			if !slices.Equal(routesOf(node), []string{"deepseek/*"}) {
				t.Errorf("the node routes %q after the removal", routesOf(node))
			}
		})
	}
}

// A model the file states is refused while unrouted, and the installation that
// refusal leaves behind needs only its next update.
func TestUpdateRefusesAStatedModelWithNoRoute(t *testing.T) {
	r := removedRouteRig(t, "crafts:\n  coder: { model: "+routedModel+" }\n  security-review: { model: "+removedModel+" }\n")
	mustRun(t, "update")
	nodeWrites := (&mapRetireRig{db: r.db}).nodeWrites
	writes := nodeWrites()

	editProject(t, dropKey("crafts", "security-review"), dropRoute, setKey(removedModel, "crafts", "coder", "model"))
	for range 2 {
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil || !strings.Contains(err.Error()+out+errOut, "no entry of the table matches") {
			t.Fatalf("err = %v, want the stated model refused\n%s%s", err, out, errOut)
		}
	}
	if nodeWrites() != writes {
		t.Error("the refused update wrote the node")
	}

	editProject(t, setKey(routedModel, "crafts", "coder", "model"))
	t.Setenv("CLAUDECODE", "1")
	_, _, _ = executeStdin(t, "", "update")
	if nodeWrites() != writes {
		t.Error("an agent's session published the edit")
	}
	t.Setenv("CLAUDECODE", "")
	mustRun(t, "update")
	if got := routesOf(selectorNode(t, r)); !slices.Equal(got, []string{"deepseek/*", removedModel}) {
		t.Errorf("the node routes %q after the stuck installation's update", got)
	}
}

// A launch, and the installation's own plan, read the routes the node keeps
// beside the file's table; a model the kept one matched by pattern alone stays
// unrouted.
func TestKeptRoutesServeTheRunsThatUseThem(t *testing.T) {
	noAgentSession(t)
	useSelf(t)
	const claude = "claude-opus-5"
	env := fileEnv(t, newCloudFixture(t))
	env.lc.RunsBucket = "fugaro-runs-aurora"
	env.lc.ModelRouting = routeLeft
	env.lc.Crafts = config.Crafts{Coder: config.Craft{Model: routedModel}}
	env.lc.Engines = config.Engines{"deep": effortOnly("high")}
	node := &projectpolicy.Policy{
		Engines:      config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: claude}}}},
		Engine:       &config.LayerEngine{Default: "deep"},
		ModelRouting: &projectpolicy.ModelRouting{Entries: routing.Table{{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindVertex}}}}},
	}
	env.policy = policyReadOnce{done: true, found: true, p: node}
	if err := env.chainRoutingGate(t.Context(), &task.Spec{Version: 1, Repo: "acme/app"}); err != nil {
		t.Errorf("the launch refuses the kept model: %v", err)
	}
	table := env.routes(t.Context())
	if e, err := routing.Resolve(table, claude); err != nil || e.Chain[0].Kind != routing.KindVertex {
		t.Errorf("the kept model resolves to %+v, %v", e, err)
	}
	if _, err := routing.Resolve(table, "claude-sonnet-5-5"); !errors.Is(err, routing.ErrNoEntry) {
		t.Errorf("a model nothing keeps is routed: %v", err)
	}
	for _, p := range []*projectpolicy.Policy{node, nil} {
		spec, err := installOptions(&initOptions{publishedPolicy: p}, env.lc)
		if err != nil || spec.EnableVertex != (p != nil) {
			t.Errorf("policy %v: Vertex planned = %v, %v", p != nil, spec.EnableVertex, err)
		}
	}

	node.Engines[strings.Repeat("n", 32)] = config.Engine{Crafts: map[string]config.Craft{config.CraftCoder: {Model: "claude-" + strings.Repeat("m", 120)}}}
	_, lines := keptRoutes(env.lc, node)
	for _, line := range lines {
		if len(line) > withheldLineMax || !strings.HasSuffix(line, "`") {
			t.Errorf("%d characters: %s", len(line), line)
		}
	}
	if len(lines) != 2 {
		t.Errorf("lines = %q, want one per kept model", lines)
	}
}

// A kept route whose chain names a pool only the node holds is planned from the
// published pools and credentials, not the file's: reading the file alone
// withdrew Vertex for a pool holding its member, and planned it for a pool whose
// member is a non-builtin credential the file does not state, which PoolMembers
// reads as vertex (#7029).
func TestKeptRoutesReadThePublishedPoolsForVertex(t *testing.T) {
	noAgentSession(t)
	const claude = "claude-opus-5"
	for name, c := range map[string]struct {
		pool  config.Pool
		creds []config.Credential
		want  bool
	}{
		"the built-in vertex member": {
			pool: config.Pool{Name: "shared", Members: []string{config.CredentialVertex}},
			want: true,
		},
		"a non-builtin member the file does not state": {
			pool:  config.Pool{Name: "shared", Members: []string{"router-one"}},
			creds: []config.Credential{{Name: "router-one", Type: config.CredentialTypeOpenRouter}},
			want:  false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := fileEnv(t, newCloudFixture(t))
			env.lc.RunsBucket = "fugaro-runs-aurora"
			env.lc.ModelRouting = routeLeft
			env.lc.Crafts = config.Crafts{Coder: config.Craft{Model: routedModel}}
			env.lc.Engines = config.Engines{"deep": effortOnly("high")}
			node := &projectpolicy.Policy{
				Engines:          config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: claude}}}},
				Engine:           &config.LayerEngine{Default: "deep"},
				ModelRouting:     &projectpolicy.ModelRouting{Entries: routing.Table{{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "shared"}}}}},
				CraftPools:       []config.Pool{c.pool},
				CraftCredentials: c.creds,
			}
			if len(env.lc.Pools) != 0 || len(env.lc.Credentials) != 0 {
				t.Fatalf("the file states pools or credentials: %+v %+v", env.lc.Pools, env.lc.Credentials)
			}
			spec, err := installOptions(&initOptions{publishedPolicy: node}, env.lc)
			if err != nil {
				t.Fatalf("installOptions: %v", err)
			}
			if spec.EnableVertex != c.want {
				t.Errorf("Vertex planned = %v, want %v", spec.EnableVertex, c.want)
			}
		})
	}
}
