package cli

//fugaro:labels run

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// The tests here pin T5 of docs/engines-default/implementation-plan.md:
// `engines rm` records the name in `engines_removed`, and `engines set` takes
// it back (D5155, D5156, D5163, D5164).

const rmLongName = "an-engine-name-of-32-characters-"

func rmOneLine(t *testing.T, msg string) {
	t.Helper()
	if strings.Contains(msg, "\n") || len(msg) > 140 {
		t.Errorf("want one line of at most 140 characters, got %d: %q", len(msg), msg)
	}
}

func TestEnginesRmRecordsTheRemoval(t *testing.T) {
	// The `false` entry removes nothing until rm writes it true: the value is
	// what counts, never the key.
	for _, listed := range []string{"", "engines_removed:\n  fast: false\n"} {
		path := enginesLocal(t, "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n"+listed)
		noAgentSession(t)
		noTerminal(t)
		out, _, err := execute(t, "engines", "rm", "fast")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		lc := enginesRead(t, path)
		if len(lc.Engines) != 0 || !lc.EnginesRemoved["fast"] || len(lc.EnginesRemoved) != 1 {
			t.Fatalf("engines = %v, engines_removed = %v, want fast gone and recorded:\n%s", lc.Engines, lc.EnginesRemoved, readFileString(t, path))
		}
		if !strings.HasSuffix(strings.TrimSpace(out), "next: fugaro update") {
			t.Errorf("output does not end with the update line:\n%s", out)
		}
	}
}

// TestEnginesRmRefusalNamesTheClear: the refusal stays, and names the command
// that clears the default when the default is what points (D5163).
func TestEnginesRmRefusalNamesTheClear(t *testing.T) {
	path := enginesLocal(t, "engines:\n  "+rmLongName+":\n    crafts:\n      coder:\n        model: vendor/model-a\nengine:\n  default: "+rmLongName+"\n")
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	_, _, err := execute(t, "engines", "rm", rmLongName)
	if err == nil || !strings.Contains(err.Error(), "`fugaro engines use --none`") || !strings.Contains(err.Error(), "nothing was removed") {
		t.Fatalf("err = %v, want the clear named", err)
	}
	rmOneLine(t, err.Error())
	if readFileString(t, path) != before {
		t.Error("a refused rm changed the file")
	}
}

// Two pointers at a 32-character name: the list is cut, never the fix.
func TestEnginesRmRefusalFitsALineWithTwoPointers(t *testing.T) {
	engine := "engines:\n  " + rmLongName + ":\n    crafts:\n      coder:\n        model: vendor/model-a\n"
	for local, want := range map[string]string{
		engine + "engine:\n  default: " + rmLongName + "\n  repos:\n    acme/app: " + rmLongName + "\n":                                                       "`fugaro engines use --none`",
		engine + "engine:\n  repos:\n    acme/app: " + rmLongName + "\n    acme/a-much-longer-repository-name: " + rmLongName + "\n":                          "move them first",
		engine + "  " + strings.Repeat("a", 32) + ":\n    extends: " + rmLongName + "\n  " + strings.Repeat("b", 32) + ":\n    extends: " + rmLongName + "\n": "move them first",
	} {
		path := enginesLocal(t, local)
		noAgentSession(t)
		noTerminal(t)
		before := readFileString(t, path)
		_, _, err := execute(t, "engines", "rm", rmLongName)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.HasSuffix(err.Error(), "; nothing was removed") {
			t.Fatalf("err = %v, want %q and that nothing was removed", err, want)
		}
		rmOneLine(t, err.Error())
		if readFileString(t, path) != before {
			t.Error("a refused rm changed the file")
		}
	}
}

// A `false` entry is not a record: the value is read, never the key's presence.
func TestEnginesRmFalseEntryIsNotARemoval(t *testing.T) {
	_, path := rmNodeOnly(t, "engines_removed:\n  ghost: false\n")
	before := readFileString(t, path)
	_, _, err := execute(t, "engines", "rm", "ghost")
	if err == nil || !strings.Contains(err.Error(), "no engine named ghost") {
		t.Fatalf("err = %v, want the unknown engine refused", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused rm changed the file")
	}
}

// TestEnginesSetTakesTheRemovalBack: the entry goes in the write that states
// the engine (D5164), and the last one leaves the mapping stated empty, since a
// deleted key would conflict with a teammate's added name at the next merge.
func TestEnginesSetTakesTheRemovalBack(t *testing.T) {
	base := "engines_removed:\n  old: true\n"
	path := enginesLocal(t, base)
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "old", "--craft", "coder=vendor/model-a"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ours := readFileString(t, path)
	lc := enginesRead(t, path)
	if lc.Engines["old"].Crafts["coder"].Model != "vendor/model-a" || lc.EnginesRemoved["old"] {
		t.Fatalf("engines = %v, engines_removed = %v:\n%s", lc.Engines, lc.EnginesRemoved, ours)
	}
	if !strings.Contains(ours, "engines_removed: {}") {
		t.Fatalf("the last name's taking back does not leave a stated empty mapping:\n%s", ours)
	}

	theirs := "engines_removed:\n  old: true\n  deep: true\n"
	res, err := configmerge.Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("taking the last name back conflicts with a teammate's removal: %+v", res.Conflicts)
	}
	merged, err := localcfg.Parse(res.Merged)
	if err != nil {
		t.Fatal(err)
	}
	if !merged.EnginesRemoved["deep"] || merged.EnginesRemoved["old"] {
		t.Errorf("merged engines_removed = %v, want deep removed and old not:\n%s", merged.EnginesRemoved, res.Merged)
	}

	path = enginesLocal(t, "engines_removed: {old: true}\n")
	if out, _, err := execute(t, "engines", "set", "old", "--craft", "coder=vendor/model-a"); err != nil {
		t.Fatalf("a flow mapping: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "engines_removed: {}") {
		t.Errorf("a flow mapping's last name does not leave it stated empty:\n%s", got)
	}

	path = enginesLocal(t, "engines_removed:\n  old: true\n  deep: true\n")
	if out, _, err := execute(t, "engines", "set", "old", "--craft", "coder=vendor/model-a"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if lc := enginesRead(t, path); lc.EnginesRemoved["old"] || !lc.EnginesRemoved["deep"] {
		t.Errorf("engines_removed = %v, want only old taken back", lc.EnginesRemoved)
	}
}

func rmNodeOnly(t *testing.T, local string) (*cloudFixture, string) {
	t.Helper()
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	appendConfig(t, local)
	publishEngines(t, f, `"engines":{"`+rmLongName+`":{"crafts":{"coder":{"model":"vendor/model-a"},"senior-review":{"model":"vendor/model-b"}}}}`)
	noAgentSession(t)
	noTerminal(t)
	return f, os.Getenv("FUGARO_CONFIG")
}

func TestEnginesRmOnANodeOnlyEngine(t *testing.T) {
	t.Run("held by the node", func(t *testing.T) {
		// A `false` entry is not a removal, so the node is still asked.
		for _, local := range []string{strengthLocalBody, "engines_removed:\n  " + rmLongName + ": false\n"} {
			_, path := rmNodeOnly(t, local)
			engines := len(enginesRead(t, path).Engines)
			out, _, err := execute(t, "engines", "rm", rmLongName)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			lc := enginesRead(t, path)
			if !lc.EnginesRemoved[rmLongName] || len(lc.Engines) != engines {
				t.Fatalf("engines = %v, engines_removed = %v, want the name alone recorded", lc.Engines, lc.EnginesRemoved)
			}
			if !strings.HasSuffix(strings.TrimSpace(out), "next: fugaro update") {
				t.Errorf("output does not end with the update line:\n%s", out)
			}
			out, _, err = execute(t, "engines", "rm", rmLongName)
			if err != nil || !strings.Contains(out, "engines_removed."+rmLongName+" already") {
				t.Errorf("a second rm: %v\n%s", err, out)
			}
		}
	})
	t.Run("in neither", func(t *testing.T) {
		_, path := rmNodeOnly(t, strengthLocalBody)
		before := readFileString(t, path)
		ghost := strings.Repeat("g", 32)
		_, _, err := execute(t, "engines", "rm", ghost)
		want := "no engine named " + ghost + " here or in the published policy; nothing was removed"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		rmOneLine(t, err.Error())
		if readFileString(t, path) != before {
			t.Error("a refused rm changed the file")
		}
	})
	t.Run("node unreadable", func(t *testing.T) {
		f, path := rmNodeOnly(t, strengthLocalBody)
		f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`"not a policy"`))
		before := readFileString(t, path)
		out, _, err := execute(t, "engines", "rm", rmLongName)
		if err == nil || strings.Contains(err.Error(), "no engine named") {
			t.Fatalf("err = %v, want the read's own error\n%s", err, out)
		}
		if readFileString(t, path) != before {
			t.Error("a failed read changed the file")
		}
	})
}
