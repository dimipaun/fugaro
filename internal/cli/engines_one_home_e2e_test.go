package cli

//fugaro:labels project,update

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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

	ctx := context.Background()
	files := func() [5]string {
		layer, _, err := r.bucket.Read(ctx, config.ReposKey)
		if err != nil {
			t.Fatal(err)
		}
		project, _, err := r.bucket.Read(ctx, infra.ProjectConfigObject)
		if err != nil {
			t.Fatal(err)
		}
		return [5]string{string(readJoined(t, r.cfg)), readFileString(t, localLayerPath(t)), nodeJSONOf(t, r.conv), string(layer), string(project)}
	}
	names := [5]string{"the local config", "the repos file", "the policy node", "the published layer", "the bucket's project file"}
	// A write of the bytes already there is a write: each place is counted as
	// well as read. A file is counted by its backups and by what it is on disk,
	// which a replaced file is no longer.
	local := map[string]string{"the local config": r.cfg, "the repos file": localLayerPath(t)}
	writes := func() (map[string]int, map[string]os.FileInfo) {
		node := 0
		for _, rq := range r.conv.db.Requests() {
			if rq.Method != "GET" && strings.HasPrefix(rq.Path, "/"+projectpolicy.PathShared()) {
				node++
			}
		}
		count := map[string]int{
			"the policy node":           node,
			"the published layer":       r.gcs.ObjectWrites(initRunsBucket, config.ReposKey),
			"the bucket's project file": r.gcs.ObjectWrites(initRunsBucket, infra.ProjectConfigObject),
		}
		on := map[string]os.FileInfo{}
		for name, path := range local {
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			backups, _ := filepath.Glob(path + ".bak-*")
			count[name+"'s backups"], on[name] = len(backups), st
		}
		return count, on
	}
	before := files()
	counted, was := writes()
	second := r.update(t)
	for i, now := range files() {
		if now != before[i] {
			t.Errorf("a second update wrote %s:\n%s\nwas:\n%s", names[i], now, before[i])
		}
	}
	count, on := writes()
	for what, n := range count {
		if n != counted[what] {
			t.Errorf("a second update wrote %s %d times", what, n-counted[what])
		}
	}
	for what, st := range on {
		if !os.SameFile(st, was[what]) || !st.ModTime().Equal(was[what].ModTime()) {
			t.Errorf("a second update wrote %s again, with the bytes it held", what)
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
