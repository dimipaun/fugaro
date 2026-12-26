package localcfg

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

const listProvider = sample + `providers:
  openrouter: {kind: anthropic-compat, auth: bearer, base_url: "https://openrouter.ai/api", secret: openrouter-key, models: ["x/*"]}
`

const listed = listProvider + `crafts:
  coder: {models: [x/a, x/b]}
  test-selector: {models: [x/b, x/a]}
engines:
  e: {crafts: {coder: {models: [x/b, x/a]}}}
`

func mustParse(t *testing.T, doc string) *Config {
	t.Helper()
	c, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	return c
}

func TestLocalConfigFillsTheFirstModel(t *testing.T) {
	c := mustParse(t, listed)
	ab, ba := config.NewModelList("x/a", "x/b"), config.NewModelList("x/b", "x/a")
	if got, want := c.Crafts.Coder, (config.Craft{Model: "x/a", Models: ab}); got != want {
		t.Errorf("coder = %+v, want %+v", got, want)
	}
	if got, want := c.Crafts.TestSelector, (config.Craft{Model: "x/b", Models: ba}); got != want {
		t.Errorf("test-selector = %+v, want %+v", got, want)
	}
	if got, want := c.Engines["e"].Crafts["coder"], (config.Craft{Model: "x/b", Models: ba}); got != want {
		t.Errorf("engine coder = %+v, want %+v", got, want)
	}
}

func TestLocalConfigWithAListSurvivesARewrite(t *testing.T) {
	c := mustParse(t, listed)
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back := mustParse(t, string(out))
	if back.Crafts != c.Crafts || !reflect.DeepEqual(back.Engines, c.Engines) {
		t.Errorf("read back as %+v %+v, want %+v %+v", back.Crafts, back.Engines, c.Crafts, c.Engines)
	}
	reordered := strings.NewReplacer("- x/a", "- x/b", "- x/b", "- x/a").Replace(string(out))
	if got := mustParse(t, reordered).Crafts.Coder.Model; got != "x/b" {
		t.Errorf("a reordered list gives model %q, want x/b", got)
	}
}

func TestOverrideAcceptsALoadedList(t *testing.T) {
	c := mustParse(t, listed)
	for range 2 {
		if err := c.Override("", ""); err != nil {
			t.Fatal(err)
		}
	}
	c.Crafts.Coder.Model = "x/b"
	if err := c.Override("", ""); err == nil || !strings.Contains(err.Error(), "crafts.coder.model") {
		t.Errorf("err = %v, want a model that is not the first refused", err)
	}
}

func TestLocalConfigRefusesBadCraftModels(t *testing.T) {
	for name, c := range map[string]struct{ doc, want string }{
		"model beside models":    {"crafts: {coder: {model: x/a, models: [x/a, x/b]}}\n", "crafts.coder.model: stands beside models"},
		"in an engine":           {"engines: {e: {crafts: {review: {model: x/a, models: [x/a, x/b]}}}}\n", "engines.e.crafts.review.model: stands beside models"},
		"a model with no route":  {"crafts: {coder: {models: [x/a, claude-opus-5-5]}}\n", "crafts.coder.models[1]: no OpenRouter provider"},
		"a bad first, said once": {"crafts: {coder: {models: ['x/ a', x/b]}}\n", "crafts.coder.models[0]: must not contain whitespace"},
		"an engine's, said once": {"engines: {e: {crafts: {coder: {models: ['x/ a', x/b]}}}}\n", "engines.e.crafts.coder.models[0]: must not contain whitespace"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(listProvider + c.doc))
			if err == nil || !strings.HasPrefix(err.Error(), "local config: "+c.want) || strings.Contains(err.Error(), "\n") {
				t.Errorf("err = %v, want one line: %s", err, c.want)
			}
		})
	}
}

func TestEffortBesideAListIsRefused(t *testing.T) {
	for _, doc := range []string{
		"crafts: {coder: {models: [x/a, x/b], effort: high}}\n",
		"engines: {e: {crafts: {coder: {models: [x/a, x/b], effort: high}}}}\n",
	} {
		if _, err := Parse([]byte(listProvider + doc)); err == nil || !strings.Contains(err.Error(), "crafts.coder.effort: refused") {
			t.Errorf("err = %v, want the effort refused", err)
		}
	}
}

func TestEmptyCraftModelsReadsAsUnset(t *testing.T) {
	for _, list := range []string{"[]", "null"} {
		c := mustParse(t, listProvider+"crafts: {coder: {model: x/a, models: "+list+"}}\n")
		if got := c.Crafts.Coder; got != (config.Craft{Model: "x/a"}) {
			t.Errorf("models: %s reads as %+v", list, got)
		}
	}
}
