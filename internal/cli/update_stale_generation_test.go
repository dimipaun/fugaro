package cli

//fugaro:labels init

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// A stage that patches the node leaves a file that was behind it behind: a
// record of the new generation would let the next settings write publish that
// file over another admin's change (D854).
func TestPatchingStagesLeaveAStaleFileStale(t *testing.T) {
	recorded := func(t *testing.T, path string) string {
		t.Helper()
		lc, err := localcfg.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return lc.PolicyGeneration
	}
	t.Run("craft effort", func(t *testing.T) {
		r, _, _ := catalogStaleRigYAML(t, catalogStaleYAML+"credentials:\n  - name: a\n    type: claude-oauth\n  - name: b\n    type: claude-oauth\npools:\n  - name: team\n    owner: o@example.com\n", thisReleaseBuild(), thisReleaseBuild())
		fakeTerminal(t)
		set := func(members ...any) {
			n := r.db.Value(projectpolicy.PathShared()).(map[string]any)
			n["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}, map[string]any{"name": "b", "type": "claude-oauth"}}
			n["craft_pools"] = []any{map[string]any{"name": "team", "owner": "o@example.com", "members": members}}
			r.db.Set(projectpolicy.PathShared(), n)
		}
		cfg, err := localcfg.ProjectPath(os.Getenv, initProjectName)
		if err != nil {
			t.Fatal(err)
		}
		update := func() string {
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("%v\n%s", err, out+errOut)
			}
			return out + errOut
		}
		set("a")
		update()
		was := recorded(t, cfg)
		set("a", "b") // another admin
		b, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg, append(b, []byte("crafts:\n  coder: { effort: high }\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
		out := update()
		if node := jsonText(convergeNode(t, r).Crafts); !strings.Contains(node, "high") {
			t.Fatalf("the stage published no effort, so this proves nothing: %s\n%s", node, out)
		}
		if got := recorded(t, cfg); got != was {
			t.Errorf("recorded %q, want it left at %q", got, was)
		}
	})
	stale := func(t *testing.T, node map[string]any) (*mapRetireRig, *initEngine) {
		t.Helper()
		rg := newMapRetireRig(t)
		rg.r.appendConfig(t, "policy_generation: stale\n")
		e := rg.engine(t, &initOptions{yes: true})
		rg.node(t, node)
		return rg, e
	}
	check := func(t *testing.T, rg *mapRetireRig, e *initEngine, out string) {
		t.Helper()
		if rg.nodeWrites() != 1 {
			t.Fatalf("%d node writes, want the stage's one:\n%s", rg.nodeWrites(), out)
		}
		if got := recorded(t, e.path); got != "stale" {
			t.Errorf("recorded %q, want the file left stale", got)
		}
	}
	t.Run("image map retire", func(t *testing.T) {
		rg, e := stale(t, withBothMembers())
		_, out, err := runRetireStage(t, e)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		check(t, rg, e, out)
	})
	t.Run("retired profile keys", func(t *testing.T) {
		rg, e := stale(t, map[string]any{"version": projectpolicy.Version, "allow_repos": []any{"github/acme/app"},
			"job_shapes": map[string]any{"standard": map[string]any{"provider": "github", "claude_accounts": []any{"default"}}}})
		out := atTerminal(t, e, "")
		e.removeRetiredJobShapeKeys(t.Context())
		check(t, rg, e, out.String())
	})
}
