package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const foldedCommand = "templates:\n  svc:\n    commands:\n      test: >\n        sh test.sh\n          --continued\n        --end\n"

// yaml re-emits a folded scalar with an indented continuation as another
// value. The first layer is cut in place; the second leaves a block-style
// engine empty, which only a re-render writes.
func TestStripCraftMaxOutputKeepsAFoldedCommand(t *testing.T) {
	for name, c := range map[string]struct {
		defaults string
		verbatim bool
	}{
		"cut":      {"defaults:\n  agent:\n    model: m # kept\n    crafts:\n      coder:\n        max_output_tokens: 1\n", true},
		"rendered": {"defaults:\n  engines:\n    e:\n      crafts:\n        coder:\n          max_output_tokens: 1\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			in := liftLayerHead + c.defaults + foldedCommand
			out, found, err := StripCraftMaxOutput([]byte(in))
			if err != nil || len(found) == 0 || strings.Contains(string(out), "max_output_tokens") {
				t.Fatalf("found %v, err %v:\n%s", found, err, out)
			}
			command := func(doc []byte) string {
				var l struct {
					Templates map[string]struct{ Commands map[string]string }
				}
				if err := yaml.Unmarshal(doc, &l); err != nil {
					t.Fatal(err)
				}
				return l.Templates["svc"].Commands["test"]
			}
			if got, want := command(out), command([]byte(in)); got != want {
				t.Errorf("command %q, want %q", got, want)
			}
			if want := liftLayerHead + "defaults:\n  agent:\n    model: m # kept\n" + foldedCommand; c.verbatim && string(out) != want {
				t.Errorf("got:\n%s\nwant:\n%s", out, want)
			}
		})
	}
}

func TestStripCraftModels(t *testing.T) {
	const list = "        models:\n          - a\n          - b\n"
	for name, c := range map[string]struct {
		craft, want string
		held        []string
	}{
		"alone":   {list, "", []string{"models"}},
		"both":    {"        max_output_tokens: 1\n" + list, "", []string{"max_output_tokens", "models"}},
		"a model": {"        model: m # kept\n" + list, "    crafts:\n      coder:\n        model: m # kept\n", []string{"models"}},
		"no list": {"        model: m\n", "    crafts:\n      coder:\n        model: m\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			head := liftLayerHead + "defaults:\n  agent:\n    model: m\n"
			out, held, err := StripCraftMaxOutput([]byte(head + "    crafts:\n      coder:\n" + c.craft + foldedCommand))
			if err != nil || !slices.Equal(held, c.held) {
				t.Fatalf("held %v, err %v", held, err)
			}
			if want := head + c.want + foldedCommand; string(out) != want {
				t.Errorf("got:\n%s\nwant:\n%s", out, want)
			}
		})
	}
}

// TestStripCraftMaxOutputRefusesHostileYAML: the strip decodes on the publish
// path. An alias cycle or bomb beside the key is refused before anything
// expands, and a key yaml.v3 panics on never takes the process down.
func TestStripCraftMaxOutputRefusesHostileYAML(t *testing.T) {
	const key = "defaults:\n  agent:\n    crafts:\n      coder:\n        max_output_tokens: 1\n"
	for name, doc := range hostileGrades(key) {
		var out []byte
		var err error
		const most = 20000
		a := testing.AllocsPerRun(1, func() { out, _, err = StripCraftMaxOutput([]byte(doc)) })
		if err == nil || string(out) != doc {
			t.Errorf("%s: err %v, want a refusal and the bytes as given", name, err)
		}
		if a > most {
			t.Errorf("%s: allocated %.0f times on its way to the refusal, want under %d", name, a, most)
		}
	}
	start := time.Now()
	out, found, err := StripCraftMaxOutput([]byte(key + unhashableKeys["merged list key"]))
	if err != nil || len(found) == 0 || strings.Contains(string(out), "max_output_tokens") {
		t.Errorf("a key yaml cannot hash: found %v, err %v:\n%s", found, err, out)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %s", d)
	}
}
