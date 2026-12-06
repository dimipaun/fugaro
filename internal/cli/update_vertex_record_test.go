package cli

// The stale Vertex record (owner 2026-12-06). A fugaro.yaml that names no
// agent.auth resolves to the vertex default, and the release behind recorded
// repos.<r>.vertex: true out of it for a repository the project's routing table
// routes nowhere near Vertex — enabling the Vertex AI API for a project that
// makes no Vertex call. Once a table governs, the record is the table's answer
// (infra.ReachesVertex), so a plain `fugaro update` writes the true answer and
// the record converges in place: no operator step, and one line saying so.

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// staleVertexConfig is the local config the release behind left: the project's
// published table routes acme/sandbox's Claude models through its own Anthropic
// key and names Vertex nowhere, and the repository's entry carries the
// repos.<r>.vertex: true that release wrote out of the vertex default.
const staleVertexConfig = "model_routing:\n  - match: \"claude-*\"\n    chain:\n      - { kind: anthropic, admit: [\"acme/sandbox\"] }\n"

// noAuthRepoYAML is a repository's own file naming no agent.auth: it resolves to
// config.DefaultAgentAuth (vertex), which is the whole cause of the stale record.
const noAuthRepoYAML = "version: 1\nproject: aurora\ngit: { provider: bitbucket, base_branch: master }\n" +
	"workflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// TestUpdateClearsAStaleVertexRecord: an installation at the previous release
// converges with `fugaro update` alone. The update's own entry write
// (writeRepoConfig, which the plain walk reaches for every served repository)
// reads the repository's answer off the table, finds it false, and clears the
// record — and the operator reads one line saying it did.
func TestUpdateClearsAStaleVertexRecord(t *testing.T) {
	r := newInitRig(t)
	// The entry as the release behind wrote it, and the table over it.
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	entry := "  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }"
	stale := "  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web], vertex: true }"
	if !strings.Contains(string(b), entry) {
		t.Fatalf("the rig's local config no longer holds %q:\n%s", entry, b)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(b), entry, stale, 1)+
		"base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }\n"+
		staleVertexConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !before.Repos["acme/sandbox"].Vertex {
		t.Fatal("the fixture's entry does not carry the stale vertex record: the test would not see it clear")
	}

	e := rigEngine(t, r, &initOptions{yes: true})
	out := atTerminal(t, e, "")
	cfg, problems := config.Parse([]byte(noAuthRepoYAML))
	if len(problems) > 0 {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	spec, err := infra.Repo(infra.Inputs{LC: e.lc, Repo: "acme/sandbox", Cfg: cfg, Installation: switchOutputs()})
	if err != nil {
		t.Fatal(err)
	}
	if spec.UsesVertex() {
		t.Fatal("the fixture's table routes this repository to Vertex: the test would not see the record clear")
	}
	if err := e.r.writeRepoConfig(t.Context(), e.lc, spec, cfg, r.cfg, e.old); err != nil {
		t.Fatalf("the update's entry write failed: %v", err)
	}
	after, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if after.Repos["acme/sandbox"].Vertex {
		t.Error("the stale repos.acme/sandbox.vertex: true survived the update: the installation keeps the Vertex AI API on for a project whose table routes nowhere near Vertex")
	}
	if !strings.Contains(out.String(), "acme/sandbox no longer reaches Vertex: its record is cleared") {
		t.Errorf("the update does not say it cleared the record:\n%s", out.String())
	}
}
