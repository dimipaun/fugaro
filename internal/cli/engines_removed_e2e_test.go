package cli

//fugaro:labels project,update

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
)

// removalMachine is one operator's directories over the rig's one bucket and
// one policy node.
type removalMachine struct {
	*enginesMoveRig
	name string
	home map[string]string
}

var removalMachineDirs = []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"}

// use makes this machine the one the next command and the rig's readers run as.
func (m *removalMachine) use(t *testing.T) {
	t.Helper()
	for k, dir := range m.home {
		t.Setenv(k, dir)
	}
}

// secondRemovalMachine is a teammate's machine at the state a's is in now.
func secondRemovalMachine(t *testing.T, a *removalMachine) *removalMachine {
	t.Helper()
	b := &removalMachine{name: "B", home: map[string]string{}}
	root := t.TempDir()
	for _, k := range removalMachineDirs {
		b.home[k] = filepath.Join(root, strings.ToLower(k))
		if err := os.CopyFS(b.home[k], os.DirFS(a.home[k])); err != nil {
			t.Fatalf("copying machine A's %s: %v", k, err)
		}
	}
	rig := *a.enginesMoveRig
	b.enginesMoveRig = &rig
	b.use(t)
	b.cfg = installationConfigPath()
	return b
}

// update is `fugaro update` as this machine, and the screen alone: the run log
// is left out, so a line found in it is one the person saw.
func (m *removalMachine) update(t *testing.T) string {
	t.Helper()
	m.use(t)
	out, errOut, err := executeScreen(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("machine %s: fugaro update stopped at %s: %v\n%s", m.name, stoppedStage(out), err, out+errOut)
	}
	if strings.Contains(strings.ToLower(out+errOut), "conflict") {
		t.Errorf("machine %s: the update reports a conflict:\n%s", m.name, out+errOut)
	}
	return out + errOut
}

func (m *removalMachine) engines(t *testing.T, args ...string) string {
	t.Helper()
	m.use(t)
	out, errOut, err := execute(t, append([]string{"engines"}, args...)...)
	if err != nil {
		t.Fatalf("machine %s: engines %v: %v\n%s", m.name, args, err, out+errOut)
	}
	return out
}

// removalProjectFile is the engine keys of the bucket's project file, and the
// generation it is at.
type removalProjectFile struct {
	Engines        config.Engines  `yaml:"engines"`
	EnginesRemoved map[string]bool `yaml:"engines_removed"`
	gen            int64
}

func (m *removalMachine) projectFile(t *testing.T) removalProjectFile {
	t.Helper()
	data, gen, err := m.bucket.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatalf("the bucket's project file: %v", err)
	}
	doc := removalProjectFile{gen: gen}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("the bucket's project file does not parse: %v\n%s", err, data)
	}
	return doc
}

// written is everything an update of this machine can write: its two files,
// the node, and the two documents in the bucket with their generations.
func (m *removalMachine) written(t *testing.T) map[string]string {
	t.Helper()
	m.use(t)
	ctx := context.Background()
	project, pgen, err := m.bucket.Read(ctx, infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	layer, lgen, err := m.bucket.Read(ctx, config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"its local config":          string(readJoined(t, m.cfg)),
		"its repos file":            readFileString(t, localLayerPath(t)),
		"the policy node":           nodeJSONOf(t, m.conv),
		"the bucket's project file": jsonText(pgen) + "\n" + string(project),
		"the published repos file":  jsonText(lgen) + "\n" + string(layer),
	}
}

// updateWritesNothing runs one more update on a machine that has converged.
// With anyKeyOrder the local config is compared as what it states: the update
// that takes a teammate's removal leaves `engines_removed` after the other
// project keys, and the next one writes the same keys back in the file's order.
func (m *removalMachine) updateWritesNothing(t *testing.T, anyKeyOrder bool) {
	t.Helper()
	state := func() map[string]string {
		w := m.written(t)
		if anyKeyOrder {
			stated, err := m.local(t).Marshal()
			if err != nil {
				t.Fatal(err)
			}
			w["its local config"] = string(stated)
		}
		return w
	}
	before := state()
	screen := m.update(t)
	for what, now := range state() {
		if now != before[what] {
			t.Errorf("machine %s: a second update wrote %s:\n%s\nwas:\n%s", m.name, what, now, before[what])
		}
	}
	for _, said := range []string{"removed from the published policy", "is not moved", "moved from the repos file"} {
		if strings.Contains(screen, said) {
			t.Errorf("machine %s: a second update says %q:\n%s", m.name, said, screen)
		}
	}
}

// wantEngine checks one engine in every place the two machines share or keep:
// held, stated and unlisted everywhere, or gone everywhere and listed as
// removed in each file.
func wantEngine(t *testing.T, name string, held bool, when string, machines ...*removalMachine) {
	t.Helper()
	a := machines[0]
	if _, ok := convergeNode(t, a.conv).Engines[name]; ok != held {
		t.Errorf("%s: engine %s on the node = %v, want %v:\n%s", when, name, ok, held, nodeJSONOf(t, a.conv))
	}
	doc := a.projectFile(t)
	if _, ok := doc.Engines[name]; ok != held || doc.EnginesRemoved[name] == held {
		t.Errorf("%s: the bucket's project file states %s = %v and lists it removed = %v, want %v and %v", when, name, ok, doc.EnginesRemoved[name], held, !held)
	}
	for _, m := range machines {
		m.use(t)
		lc := m.local(t)
		if _, ok := lc.Engines[name]; ok != held || lc.EnginesRemoved[name] == held {
			t.Errorf("%s: machine %s's local config states %s = %v and lists it removed = %v, want %v and %v", when, m.name, name, ok, lc.EnginesRemoved[name], held, !held)
		}
		if file, _ := m.repos(t); file.found {
			t.Errorf("%s: machine %s's repos file still holds an engine key:\n%s", when, m.name, readFileString(t, localLayerPath(t)))
		}
	}
}

// TestEnginesRemovalEndToEnd joins `engines rm` and `engines set` (T5), the
// publish that drops a removed engine (T6) and the move that skips one (T7)
// across two machines: a removal one machine publishes is not brought back by
// the stale repos file of the other.
func TestEnginesRemovalEndToEnd(t *testing.T) {
	const (
		deepBlock = "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n"
		dropped   = "engine deep removed from the published policy"
		skipped   = "removed engine deep is not moved: fugaro engines set deep"
	)
	rig := newEnginesTeammateRig(t)
	noAgentSession(t)
	a := &removalMachine{enginesMoveRig: rig, name: "A", home: map[string]string{}}
	for _, k := range removalMachineDirs {
		a.home[k] = os.Getenv(k)
	}
	for _, name := range []string{"one", "two"} {
		a.engines(t, "set", name, "--craft", "coder=claude-opus-5")
	}
	a.update(t)
	a.reposFile(t, deepBlock)

	// B is cut here, before A's update moves the engine: its repos file is the
	// release-behind one that still holds deep.
	b := secondRemovalMachine(t, a)
	staleRepos := readFileString(t, localLayerPath(t))
	if !readReposEngines([]byte(staleRepos)).found {
		t.Fatalf("machine B's repos file holds no engine:\n%s", staleRepos)
	}

	a.update(t)
	wantEngine(t, "deep", true, "after A's move", a)
	// Once more before the removal: the update after a move still writes this
	// rig's repository entry, which the comparisons below would take for a
	// write of the removal's second update.
	a.update(t)

	a.engines(t, "rm", "deep")
	if screen := a.update(t); strings.Count(screen, dropped) != 1 {
		t.Errorf("machine A's screen does not say %q once:\n%s", dropped, screen)
	}
	wantEngine(t, "deep", false, "after A's removal", a)
	a.updateWritesNothing(t, false)

	b.use(t)
	if now := readFileString(t, localLayerPath(t)); now != staleRepos {
		t.Fatalf("machine B's repos file changed before its own update:\n%s", now)
	}
	if screen := b.update(t); strings.Count(screen, skipped) != 1 {
		t.Errorf("machine B's screen does not say %q once:\n%s", skipped, screen)
	}
	wantEngine(t, "deep", false, "after B's update", a, b)
	b.updateWritesNothing(t, true)
	a.updateWritesNothing(t, false)

	a.engines(t, "rm", "one")
	b.engines(t, "rm", "two")
	a.update(t)
	b.update(t)
	a.update(t)
	for _, name := range []string{"deep", "one", "two"} {
		wantEngine(t, name, false, "after each machine removed its own", a, b)
	}
	if _, held := convergeNode(t, a.conv).Engines["b"]; !held {
		t.Errorf("the removals took an engine nobody removed:\n%s", nodeJSONOf(t, a.conv))
	}

	b.engines(t, "set", "deep", "--craft", "coder=claude-sonnet-5-5")
	b.update(t)
	wantEngine(t, "deep", true, "after B set it again", b)
	// A listed deep as removed until now: its update takes B's statement and
	// must not delete the engine a second time.
	a.update(t)
	wantEngine(t, "deep", true, "after A took B's engine", a, b)
	if got := convergeNode(t, a.conv).Engines["deep"].Crafts["coder"].Model; got != "claude-sonnet-5-5" {
		t.Errorf("the node's deep runs coder on %q, want the model B set", got)
	}
	for _, name := range []string{"one", "two"} {
		wantEngine(t, name, false, "after deep came back", a, b)
	}
}

// TestEnginesRenameAtTheSameStrength: `engines rm` then `engines set` at the
// strength the removed engine held is the supported rename, and neither the
// machine that made it nor one still stating the old name meets the tie
// refusal (D5170, #6911).
func TestEnginesRenameAtTheSameStrength(t *testing.T) {
	rig := newEnginesTeammateRig(t)
	noAgentSession(t)
	a := &removalMachine{enginesMoveRig: rig, name: "A", home: map[string]string{}}
	for _, k := range removalMachineDirs {
		a.home[k] = os.Getenv(k)
	}
	a.engines(t, "set", "old", "--craft", "coder=claude-opus-5", "--strength", "7")
	a.update(t)
	// The comparisons below read a published repos file, and the update after
	// one appears still writes this rig's repository entry: twice more.
	a.reposFile(t, "")
	a.update(t)
	a.update(t)
	wantEngine(t, "old", true, "before the rename", a)
	b := secondRemovalMachine(t, a)

	a.engines(t, "rm", "old")
	a.engines(t, "set", "new", "--craft", "coder=claude-opus-5", "--strength", "7")
	renamed := func(when, screen string, machines ...*removalMachine) {
		t.Helper()
		if strings.Contains(screen, "strength") {
			t.Errorf("%s: the screen names a strength:\n%s", when, screen)
		}
		wantEngine(t, "old", false, when, machines...)
		wantEngine(t, "new", true, when, machines...)
		if s := convergeNode(t, a.conv).Engines["new"].Strength; s == nil || *s != 7 {
			t.Errorf("%s: the node's new is at strength %v, want 7", when, s)
		}
	}
	renamed("after A's rename", a.update(t), a)
	a.updateWritesNothing(t, false)

	renamed("after B's update", b.update(t), a, b)
	b.updateWritesNothing(t, true)
	a.updateWritesNothing(t, false)
}
