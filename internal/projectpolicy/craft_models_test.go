package projectpolicy

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

const (
	agreeing = `{"model": "a", "models": ["a", "b"]}`
	stray    = `{"model": "c", "models": ["a", "b"]}`
)

func listNode(top, engine string) []byte {
	return effortNode(`"crafts": {"coder": ` + top + `}, "engines": {"e": {"crafts": {"coder": ` + engine + `}}}`)
}

func TestNodeDropsAListThatDisagrees(t *testing.T) {
	p, _, err := Decode(listNode(stray, stray))
	if err != nil {
		t.Fatal(err)
	}
	want := config.Craft{Model: "c"}
	if p.Crafts == nil || p.Crafts.Coder != want || p.Engines["e"].Crafts["coder"] != want {
		t.Errorf("crafts = %+v, engines = %+v, want the model alone", p.Crafts, p.Engines)
	}
	noModel := `{"models": ["a", "b"]}`
	if p, _, err = Decode(listNode(noModel, noModel)); err != nil || p.Crafts != nil || len(p.Engines["e"].Crafts) != 0 {
		t.Errorf("a list with no model: (%+v, %v), want no craft set", p, err)
	}
}

func TestStrictNodeRefusesAListThatDisagrees(t *testing.T) {
	for at, node := range map[string][]byte{
		"crafts.coder.models":           listNode(stray, agreeing),
		"engines.e.crafts.coder.models": listNode(agreeing, stray),
	} {
		if _, _, err := DecodeStrict(node); err == nil || !strings.Contains(err.Error(), "projectpolicy: "+at) {
			t.Errorf("err = %v, want a refusal at %s", err, at)
		}
	}
	want := config.Craft{Model: "a", Models: config.NewModelList("a", "b")}
	for name, decode := range map[string]func([]byte) (*Policy, bool, error){"Decode": Decode, "DecodeStrict": DecodeStrict} {
		p, _, err := decode(listNode(agreeing, agreeing))
		if err != nil || p.Crafts.Coder != want || p.Engines["e"].Crafts["coder"] != want {
			t.Errorf("%s = (%+v, %v), want the list kept", name, p, err)
		}
	}
}
