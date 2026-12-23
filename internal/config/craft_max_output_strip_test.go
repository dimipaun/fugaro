package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const foldedCommand = "profiles:\n  svc:\n    commands:\n      test: >\n        sh test.sh\n          --continued\n        --end\n"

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
			if err != nil || !found || strings.Contains(string(out), "max_output_tokens") {
				t.Fatalf("found %v, err %v:\n%s", found, err, out)
			}
			command := func(doc []byte) string {
				var l struct {
					Profiles map[string]struct{ Commands map[string]string }
				}
				if err := yaml.Unmarshal(doc, &l); err != nil {
					t.Fatal(err)
				}
				return l.Profiles["svc"].Commands["test"]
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
