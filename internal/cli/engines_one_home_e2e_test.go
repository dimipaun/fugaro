package cli

//fugaro:labels project,update

import (
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestEnginesOneHomeEndToEnd drives what release 0.48.0 left (#6790) through
// this one: the models and the pick in the repos file, an effort-only engine in
// the local config and, from the update that failed, in the bucket's project
// file, and no engine on the node.
func TestEnginesOneHomeEndToEnd(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	// Twice: the rig's own first two updates write a default profile, which
	// the byte comparison below would take for a write of the second update.
	r.update(t)
	r.update(t)
	r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      coder: {effort: high}\n")
	r.reposFile(t, enginesMoveBlock)
	r.base(t)
	if p := convergeNode(t, r.conv); len(p.Engines) != 0 || p.Engine != nil {
		t.Fatalf("the node starts with engines: %+v %+v", p.Engines, p.Engine)
	}

	first := r.update(t)
	wantLines(t, first,
		"engine deep moved from the repos file into the local config",
		"engine wide moved from the repos file into the local config",
		"engine.default (deep) moved from the repos file into the local config",
		"engine.repos.acme/app (wide) moved from the repos file into the local config",
		"moved 4 engine entries")

	list, _, err := execute(t, "engines", "list")
	if err != nil {
		t.Fatalf("engines list: %v\n%s", err, list)
	}
	for _, row := range []string{`(?m)^deep\s.*coder=claude-opus-5`, `(?m)^wide\s.*review=claude-sonnet-5-5`} {
		if !regexp.MustCompile(row).MatchString(list) {
			t.Errorf("engines list shows no row %s:\n%s", row, list)
		}
	}

	// The rig is a managed project at a terminal with nothing held, so the
	// effort stage of the same update publishes the effort (D5095).
	p := convergeNode(t, r.conv)
	if got := p.Engines["deep"].Crafts["coder"]; got.Model != "claude-opus-5" || got.Effort != "high" {
		t.Errorf("the node's deep runs coder as %+v after one update, want claude-opus-5 at high:\n%s", got, first)
	}
	if got := p.Engines["wide"]; got.Extends != "deep" || got.Crafts["review"].Model != "claude-sonnet-5-5" {
		t.Errorf("the node's wide = %+v", got)
	}
	if p.Engine == nil || p.Engine.Default != "deep" || p.Engine.Repos["acme/app"] != "wide" {
		t.Errorf("the node's pick = %+v", p.Engine)
	}

	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
	layer, ps := config.ParseProjectRepos(readFile(t, localLayerPath(t)), config.ReposAnchor{})
	if len(ps) > 0 {
		t.Fatalf("the repos file does not parse after the move: %v", ps)
	}
	_, res, ps := config.Resolve([]byte(settingsRepoYAML("gcp_project: proj-1234\n")), layer)
	if len(ps) > 0 {
		t.Fatalf("a repository does not resolve against the repos file: %v", ps)
	}
	for _, n := range res.IgnoredKeys {
		if strings.HasPrefix(n.Path, "defaults.engine") {
			t.Errorf("the repos file still draws the note %q", n.Why)
		}
	}

	files := func() [3]string {
		return [3]string{string(readJoined(t, r.cfg)), readFileString(t, localLayerPath(t)), nodeJSONOf(t, r.conv)}
	}
	names := [3]string{"the local config", "the repos file", "the policy node"}
	before := files()
	second := r.update(t)
	for i, now := range files() {
		if now != before[i] {
			t.Errorf("a second update wrote %s:\n%s\nwas:\n%s", names[i], now, before[i])
		}
	}
	// Today a returned error, which r.update fails on: this holds if it becomes a warning.
	for _, out := range []string{first, second} {
		if strings.Contains(out, "still does not carry what the local config states") {
			t.Errorf("an update reports drift:\n%s", out)
		}
	}
	if strings.Contains(second, "moved from the repos file") {
		t.Errorf("a second update moved an engine:\n%s", second)
	}

	agentSession(t)
	for _, args := range [][]string{
		{"engines", "set", "deep", "--craft", "coder=claude-sonnet-5-5", "--effort", "coder=low"},
		{"engines", "use", "wide"},
	} {
		out, _, err := execute(t, args...)
		if err == nil || out != "" || len(err.Error()) > 140 || !strings.Contains(err.Error(), "nothing was written") {
			t.Errorf("%v in an agent's session: want the one refusal line, got %v after %q", args, err, out)
		}
	}
	for i, now := range files() {
		if now != before[i] {
			t.Errorf("a refused engines write changed %s", names[i])
		}
	}
}
