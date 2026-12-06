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

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// noAuthRootsYAML is the walk fixture's default branch with no agent.auth, so
// the file resolves to the vertex default (config.DefaultAgentAuth) — the cause
// of the stale record.
const noAuthRootsYAML = "version: 1\nproject: aurora\ngcp_project: proj-1234\n" +
	"git: { provider: bitbucket, base_branch: main }\n" +
	"workflows:\n  app:\n    commands: { build: sh build.sh, test: sh test.sh }\n"

// TestUpdateWalkClearsEveryStaleVertexRecord: an installation at the previous
// release converges with `fugaro update` alone. One plain run, from a directory
// that is no checkout of the repositories (the walk's own world), reads each
// repository's answer off the table, finds it false, and clears the record the
// release behind wrote — no operator step, and one line saying so for each.
//
// Two repositories, on purpose: the walk rewrites their entries in one pass and
// each write carries the whole `repos:` map, so a pass that builds every write
// on the config it started from puts the earlier repository's cleared record
// back as it writes the later one. The last repository written would be the
// only one that converged, and the line printed for the others would be a lie.
func TestUpdateWalkClearsEveryStaleVertexRecord(t *testing.T) {
	repos := []string{enrolledRootsSandbox, enrolledRootsSibling}
	r := newEnrolledRootsRig(t, enrolledRootsOpts{repos: repos, proxy: true, yaml: noAuthRootsYAML})
	// The entries the release behind left, and the table over them. The rig's
	// own base image is repoReady's.
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	next := string(b)
	for _, repo := range repos {
		entry := "  " + repo + ": { provider: bitbucket, base_branch: master, workflows: [app] }"
		stale := "  " + repo + ": { provider: bitbucket, base_branch: master, workflows: [app], vertex: true }"
		if !strings.Contains(next, entry) {
			t.Fatalf("the rig's local config no longer holds %q:\n%s", entry, next)
		}
		next = strings.Replace(next, entry, stale, 1)
	}
	if err := os.WriteFile(r.cfg, []byte(next+
		"model_routing:\n  - match: \"claude-*\"\n    chain:\n      - { kind: anthropic, admit: [\"acme/sandbox\", \"acme/other\"] }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range repos {
		if !before.Repos[repo].Vertex {
			t.Fatalf("the fixture's entry for %s does not carry the stale vertex record: the test would not see it clear", repo)
		}
	}
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("one fugaro update did not converge the records: %v\n%s", err, out)
	}
	after, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range repos {
		if after.Repos[repo].Vertex {
			t.Errorf("the stale repos.%s.vertex: true survived a plain update", repo)
		}
		if !strings.Contains(out, repo+" no longer reaches Vertex: its record is cleared") {
			t.Errorf("the update does not say it cleared %s's record:\n%s", repo, out)
		}
	}
}
