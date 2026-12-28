package cli

//fugaro:labels update,project,init

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The three faults of the local-config write path an agent session's update
// takes (#6999, #6968, #7065): an unknown key must be kept, a local key that is
// already there must be replaced and not appended, and the unpublished
// repository must survive a later write of the view.

// setTopLevelKey tests presence with topKeyTexts, not projectKeyTexts, so a
// local key that is already there is replaced: with the project-only list the
// key is appended a second time and Parse refuses "already defined" (#7065).
func TestSetTopLevelKeyReplacesAnExistingLocalKey(t *testing.T) {
	src := []byte(projProjectKeys + "layer_generation: \"3\"\n")
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "4"}
	out, err := setTopLevelKey(src, "layer_generation", node, "\"4\"")
	if err != nil {
		t.Fatalf("setting a local key that is already there was refused: %v", err)
	}
	if n := strings.Count(string(out), "layer_generation"); n != 1 {
		t.Errorf("layer_generation appears %d times, want once:\n%s", n, out)
	}
	if _, err := localcfg.ParseJoined(out); err != nil {
		t.Errorf("the result does not load: %v\n%s", err, out)
	}
}

// The same presence test, on a local key whose value is a mapping: the scalar
// splice above answers only a scalar, so the presence test is the only thing
// that cuts the old copy, and with the project-only list endpoints is appended
// a second time and the result does not load (#7065).
func TestSetTopLevelKeyReplacesAnExistingLocalMapping(t *testing.T) {
	src := []byte(projProjectKeys + "endpoints:\n    no_auth: true\n")
	mem := []byte("endpoints:\n    no_auth: true\n    storage: http://127.0.0.1:1\n")
	node, text := projectKeyNodes(mem)["endpoints"], topKeyTexts(mem)["endpoints"]
	out, err := setTopLevelKey(src, "endpoints", node, text)
	if err != nil {
		t.Fatalf("setting a local mapping that is already there was refused: %v", err)
	}
	if n := strings.Count(string(out), "endpoints:"); n != 1 {
		t.Errorf("endpoints appears %d times, want once:\n%s", n, out)
	}
	if _, err := localcfg.ParseJoined(out); err != nil {
		t.Errorf("the result does not load: %v\n%s", err, out)
	}
}

// An agent session's update keeps a top-level key this release does not know:
// the file's own bytes carry it, and the write's parse must not refuse it
// (#6968).
func TestAgentUpdateKeepsAnUnknownLocalKey(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "future_key: true\n")
	t.Setenv("CLAUDECODE", "1")
	p.update(t)
	if got := readFileString(t, p.cfg); !strings.Contains(got, "future_key") {
		t.Errorf("the update dropped a key this release does not know:\n%s", got)
	}
}

// A later write of the view keeps the repository the published document does
// not carry: the view's repos now carries vertex: true and the published one
// does not, so writing the whole member must not drop the unpublished entry
// (#6999).
func TestAgentMinimalWriteKeepsAnUnpublishedRepo(t *testing.T) {
	pubDoc := projProjectKeys + pubRepos
	old := []byte(pubDoc + "  acme/extra: { workflows: [web] }\n")
	path := pubHome(t, string(old), pubLayer)
	file, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := parseProjectDoc([]byte(pubDoc), pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	r := &initRun{agentPub: pub}
	view := r.agentViewOf(file)
	view.Repos = maps.Clone(view.Repos)
	for name, repo := range view.Repos {
		repo.Vertex = true
		view.Repos[name] = repo
	}
	next, err := view.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.agentMinimalWrite(old, next)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "acme/extra") {
		t.Errorf("the write dropped the unpublished repository:\n%s", out)
	}
	if !strings.Contains(string(out), "vertex: true") {
		t.Errorf("the write dropped the Vertex record it was making:\n%s", out)
	}
	if _, err := localcfg.ParseJoined(out); err != nil {
		t.Errorf("the result does not load: %v\n%s", err, out)
	}
}

// The pins stage's rewrite parses the file it is about to overwrite with the
// same lenient read every other reader takes: a top-level key this release does
// not know must not refuse the rewrite (#6968).
func TestRewriteAtKeysKeepsAnUnknownLocalKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.yaml")
	body := projectConfigText(t.TempDir(), "https://x.firebaseio.com", projectProvidersYAML,
		"future_key: true\nexclude_repos:\n  - \"bitbucket/acme/@CORE/*\"\nexclude_project_uuids:\n  \"bitbucket/acme/@CORE/*\": \"{11111111-1111-1111-1111-111111111111}\"\n")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	next, err := rewriteAtKeys(&out, path)
	if err != nil || next == nil {
		t.Fatalf("a key this release does not know refused the rewrite: %v, %s", err, out.String())
	}
	if got := readFileString(t, path); !strings.Contains(got, "future_key") {
		t.Errorf("the rewrite dropped a key this release does not know:\n%s", got)
	}
}

// A stage's own write of a document holding a key this release does not know is
// read back the way the loader reads the file, so the view is the written
// document and not the config the stage held (#6968).
func TestReloadWrittenKeepsAnUnknownLocalKey(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	r := &initRun{}
	keep := &localcfg.Config{User: "stale@example.com"}
	got := r.reloadWritten([]byte(projProjectKeys+"future_key: true\nuser: me@example.com\n"), keep)
	if got.User != "me@example.com" {
		t.Errorf("a key this release does not know left the config reloaded as %q, want the written one", got.User)
	}
}
