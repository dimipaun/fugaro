package projectpolicy

import (
	"fmt"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

func TestNodeCraftMaxOutputReadsAndValidates(t *testing.T) {
	node := func(v string) []byte {
		return fmt.Appendf(nil, `{"version":%d,"crafts":{"review":{"max_output_tokens":%s}}}`, Version, v)
	}
	p, ok, err := Decode(node("2000"))
	if err != nil || !ok || p.Crafts == nil || p.Crafts.Review.MaxOutputTokens != 2000 {
		t.Fatalf("Decode = %+v, %v, %v", p, ok, err)
	}
	for _, bad := range []string{"-1", fmt.Sprint(config.MaxOutputTokensLimit + 1), `"2000"`} {
		if _, _, err := Decode(node(bad)); err == nil {
			t.Errorf("%s: the node was read", bad)
		}
	}
}

func TestEngineCraftMaxOutputIsDropped(t *testing.T) {
	raw := fmt.Appendf(nil, `{"version":%d,"engines":{"deep":{"crafts":{"coder":{"model":"m","max_output_tokens":1000},"review":{"max_output_tokens":-1}}}}}`, Version)
	for name, decode := range map[string]func([]byte) (*Policy, bool, error){"reader": Decode, "writer": DecodeStrict} {
		p, ok, err := decode(raw)
		if err != nil || !ok {
			t.Fatalf("%s: %v, %v", name, ok, err)
		}
		cs := p.Engines["deep"].Crafts
		if len(cs) != 1 || cs[config.CraftCoder] != (config.Craft{Model: "m"}) {
			t.Errorf("%s: engine crafts = %+v", name, cs)
		}
	}
}
