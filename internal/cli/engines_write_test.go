package cli

//fugaro:labels run

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The tests here pin T1 of docs/engines-one-home/implementation-plan.md: the
// writes of `fugaro engines set|rm|use` into this machine's project config.

func enginesLocal(t *testing.T, body string) string {
	t.Helper()
	_, path := settingsWriteHomeWith(t, body)
	return path
}

func enginesRead(t *testing.T, path string) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatalf("the file does not read back: %v", err)
	}
	return lc
}

func TestEnginesSetWritesTheLocalConfig(t *testing.T) {
	path := enginesLocal(t, "")
	noAgentSession(t)
	noTerminal(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a", "--craft", "senior-review=vendor/model-b", "--description", "cheap")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Engines["fast"]
	if e.Description != "cheap" || e.Crafts["coder"].Model != "vendor/model-a" || e.Crafts["senior-review"].Model != "vendor/model-b" {
		t.Fatalf("engine = %+v", e)
	}
	if out, _, err := execute(t, "engines", "set", "fast", "--effort", "coder=high"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e = enginesRead(t, path).Engines["fast"]
	if e.Crafts["coder"].Effort != "high" || e.Crafts["coder"].Model != "vendor/model-a" || e.Description != "cheap" {
		t.Fatalf("a bare --effort must change only the effort: %+v", e)
	}
	if _, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-c"); err != nil {
		t.Fatal(err)
	}
	e = enginesRead(t, path).Engines["fast"]
	if e.Crafts["coder"].Model != "vendor/model-c" || e.Crafts["coder"].Effort != "" || len(e.Crafts) != 1 || e.Description != "" {
		t.Fatalf("a second set must replace the engine whole, efforts included: %+v", e)
	}
	before := readFileString(t, path)
	if out, _, err := execute(t, "engines", "set", "bad", "--craft", "nope=vendor/model-a"); err == nil {
		t.Fatalf("an unknown craft was written:\n%s", out)
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}

func TestEnginesRmRefusesWhileUsed(t *testing.T) {
	path := enginesLocal(t, "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n  lean:\n    extends: fast\nengine:\n  default: fast\n  repos:\n    acme/app: lean\n")
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	_, _, err := execute(t, "engines", "rm", "fast")
	if err == nil || !strings.Contains(err.Error(), "the default") || !strings.Contains(err.Error(), "lean") {
		t.Fatalf("err = %v, want the default and lean named", err)
	}
	if !strings.Contains(err.Error(), "`fugaro engines use --none`, move the rest; nothing was removed") {
		t.Errorf("err = %v, want the command that clears the default", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused rm changed the file")
	}
	_, _, err = execute(t, "engines", "rm", "lean")
	if err == nil || !strings.Contains(err.Error(), "acme/app") {
		t.Fatalf("err = %v, want the repository named", err)
	}
	if strings.Contains(err.Error(), "--none") {
		t.Errorf("err = %v: the default does not point at lean", err)
	}
}

func TestEnginesRmRemovesAnUnusedEngine(t *testing.T) {
	path := enginesLocal(t, "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n")
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "rm", "fast"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := enginesRead(t, path).Engines; len(got) != 0 {
		t.Fatalf("engines = %v", got)
	}
}

func TestEnginesUseRepoAndArea(t *testing.T) {
	path := enginesLocal(t, "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n  lean:\n    extends: fast\n")
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "use", "fast"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "engines", "use", "lean", "--repo", "acme/app"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "engines", "use", "lean", "--area", "docs/**", "--name", "docs"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "engines", "use", "lean", "--area", "web/**", "--name", "web", "--repo", "acme/app"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Engine
	if e.Default != "fast" || e.Repos["acme/app"] != "lean" || len(e.Areas) != 2 {
		t.Fatalf("engine = %+v", e)
	}
	if e.Areas[0].Match != "docs/**" || e.Areas[0].Engine != "lean" || len(e.Areas[1].Members) != 1 || e.Areas[1].Members[0].Repo != "acme/app" {
		t.Fatalf("areas = %+v", e.Areas)
	}
	before := readFileString(t, path)
	if _, _, err := execute(t, "engines", "use", "ghost"); err == nil {
		t.Fatal("an engine outside the catalog was made the default")
	}
	if readFileString(t, path) != before {
		t.Error("a refused use changed the file")
	}
}

// TestEnginesUseNoneClears: `use --none` writes the word `none` for the default
// and for a repository, removes an area rule whole, and refuses every shape
// that names nothing to clear (D5151, D5166, D5177, D5179).
func TestEnginesUseNoneClears(t *testing.T) {
	catalog := "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n"
	path := enginesLocal(t, catalog+"engine:\n  default: fast\n  repos:\n    acme/app: fast\n  areas:\n"+
		"    - name: docs\n      match: 'docs/**'\n      engine: fast\n"+
		"    - name: web\n      engine: fast\n      members:\n        - repo: acme/app\n          paths: ['web/**']\n")
	noAgentSession(t)
	noTerminal(t)

	before := readFileString(t, path)
	for _, args := range [][]string{
		{"engines", "use"},
		{"engines", "use", "fast", "--none"},
		{"engines", "use", "--none", "--area", "docs/**", "--name", "docs", "--repo", "acme/app"},
		{"engines", "use", "--none", "--name", "web", "--repo", "acme/app"},
		{"engines", "use", "--none", "--area", "docs/**"},
		{"engines", "use", "--none", "--area", "docs/**", "--name", "web"},
		{"engines", "use", "--none", "--name", "docs"},
		{"engines", "use", "fast", "--name", "docs"},
	} {
		out, _, err := execute(t, args...)
		if err == nil {
			t.Fatalf("%v was not refused:\n%s", args, out)
		}
		if msg := err.Error(); strings.Contains(msg, "\n") || len(msg) > 140 || !strings.Contains(msg, "nothing was written") {
			t.Errorf("%v: want one line of at most 140 characters, got %q", args, msg)
		}
	}
	if readFileString(t, path) != before {
		t.Fatal("a refused clear changed the file")
	}

	for _, args := range [][]string{
		{"engines", "use", "--none"},
		{"engines", "use", "--none", "--repo", "acme/app"},
		{"engines", "use", "--none", "--area", "docs/**", "--name", "docs"},
	} {
		out, _, err := execute(t, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if !strings.HasSuffix(strings.TrimSpace(out), "next: fugaro update") {
			t.Errorf("%v does not end with the update line:\n%s", args, out)
		}
	}
	e := enginesRead(t, path).Engine
	if e.Default != "none" || e.Repos["acme/app"] != "none" || len(e.Areas) != 1 || e.Areas[0].Name != "web" {
		t.Fatalf("engine = %+v", e)
	}

	if out, _, err := execute(t, "engines", "use", "--none", "--name", "web"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "areas: []") {
		t.Fatalf("the last rule's removal does not leave a stated empty list:\n%s", got)
	}

	cleared := readFileString(t, path)
	for _, args := range [][]string{
		{"engines", "use", "--none"},
		{"engines", "use", "--none", "--repo", "acme/app"},
		{"engines", "use", "--none", "--area", "docs/**", "--name", "docs"},
		{"engines", "use", "--none", "--name", "web"},
	} {
		out, _, err := execute(t, args...)
		if err != nil {
			t.Fatalf("%v, already clear: %v\n%s", args, err, out)
		}
		if !strings.Contains(out, "already") || strings.Contains(out, "next: fugaro update") {
			t.Errorf("%v, already clear, printed:\n%s", args, out)
		}
	}
	if readFileString(t, path) != cleared {
		t.Error("clearing what is already clear wrote the file")
	}

	if out, _, err := execute(t, "engines", "use", "fast", "--area", "docs/**", "--name", "docs"); err != nil {
		t.Fatalf("a rule after the list was emptied: %v\n%s", err, out)
	}
	if e := enginesRead(t, path).Engine; len(e.Areas) != 1 || e.Areas[0].Engine != "fast" {
		t.Fatalf("areas = %+v", e.Areas)
	}
	cleared = readFileString(t, path)

	if out, _, err := execute(t, "engines", "set", "none", "--craft", "coder=vendor/model-a"); err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("engines set none: err = %v\n%s", err, out)
	}
	if readFileString(t, path) != cleared {
		t.Error("a refused set wrote the file")
	}
}

// TestEnginesUseNoneRefusesACatalogHoldingNone: a file an earlier release let
// name an engine `none` still loads, and beside it neither the word nor a
// second engine of that name is written (D5179).
func TestEnginesUseNoneRefusesACatalogHoldingNone(t *testing.T) {
	path := enginesLocal(t, "engines:\n  none:\n    crafts:\n      coder:\n        model: vendor/model-a\n")
	noAgentSession(t)
	noTerminal(t)
	if _, ok := enginesRead(t, path).Engines["none"]; !ok {
		t.Fatal("the engine named none did not load")
	}
	before := readFileString(t, path)
	for _, args := range [][]string{
		{"engines", "use", "--none"},
		{"engines", "use", "--none", "--repo", "acme/app"},
	} {
		out, _, err := execute(t, args...)
		if err == nil {
			t.Fatalf("%v was not refused:\n%s", args, out)
		}
		if msg := err.Error(); len(msg) > 140 || !strings.Contains(msg, "engines.none") || !strings.Contains(msg, "nothing was written") {
			t.Errorf("%v: err = %q", args, msg)
		}
	}
	if readFileString(t, path) != before {
		t.Error("the refused clear changed the file")
	}
}

// TestEnginesSetNoneRefused: `none` is the word that clears a pick, so no
// engine is written under it, on a file with or without one (D5179).
func TestEnginesSetNoneRefused(t *testing.T) {
	for _, body := range []string{"", "engines:\n  none:\n    crafts:\n      coder:\n        model: vendor/model-a\n"} {
		path := enginesLocal(t, body)
		noAgentSession(t)
		noTerminal(t)
		before := readFileString(t, path)
		out, _, err := execute(t, "engines", "set", "none", "--craft", "coder=vendor/model-b")
		if err == nil {
			t.Fatalf("engines set none was not refused:\n%s", out)
		}
		if msg := err.Error(); len(msg) > 140 || !strings.Contains(msg, "reserved") || !strings.Contains(msg, "nothing was written") {
			t.Errorf("err = %q", msg)
		}
		if readFileString(t, path) != before {
			t.Error("the refused set changed the file")
		}
	}
}

func TestEnginesWriteAsksNothing(t *testing.T) {
	enginesLocal(t, "")
	noAgentSession(t)
	noTerminal(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertNoPrompt(t, out)
}

func TestEnginesWriteEndsWithUpdate(t *testing.T) {
	enginesLocal(t, "")
	noAgentSession(t)
	noTerminal(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "next: fugaro update") {
		t.Errorf("output does not end with the update line:\n%s", out)
	}
}

// TestEnginesRefuseAnAgentSessionWhole: in a coding agent's session each writer
// refuses before it reads anything, in one short line, also for an edit that
// would change nothing (D5091, D5093).
func TestEnginesRefuseAnAgentSessionWhole(t *testing.T) {
	path := enginesLocal(t, "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n")
	layer := settingsManagedLayerFile(t, rigorAnchors)
	agentSession(t)
	local, repos := readFileString(t, path), readFileString(t, layer)
	for _, args := range [][]string{
		{"engines", "set", "deep", "--craft", "coder=vendor/model-b", "--effort", "coder=high"},
		{"engines", "set", "node-only", "--strength", "3"},
		{"engines", "set", "fast", "--craft", "coder=vendor/model-a"},
		{"engines", "rm", "fast"},
		{"engines", "use", "fast"},
		{"engines", "use", "--none"},
	} {
		out, _, err := execute(t, args...)
		if err == nil {
			t.Fatalf("%v ran in an agent session:\n%s", args, out)
		}
		if msg := err.Error(); out != "" || strings.Contains(msg, "\n") || len(msg) > 140 || !strings.Contains(msg, "nothing was written") {
			t.Errorf("%v: want one line of at most 140 characters, got %q after %q", args, msg, out)
		}
	}
	if readFileString(t, path) != local || readFileString(t, layer) != repos {
		t.Error("a refused write changed a file")
	}
}

// A key a newer teammate's CLI wrote is left as it is, so a write that changes
// nothing still exits 0 on such a file.
func TestEnginesUseToleratesAnUnknownKey(t *testing.T) {
	path := enginesLocal(t, "newer_key: 1\nengines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\nengine:\n  default: fast\n")
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	if out, _, err := execute(t, "engines", "use", "fast"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if readFileString(t, path) != before {
		t.Error("a write that changes nothing changed the file")
	}
}
