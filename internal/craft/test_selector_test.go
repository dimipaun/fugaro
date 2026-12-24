package craft

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// An unset test-selector is the coder's model and access (D5004), and its own
// keys win one half at a time.
func TestCraftTestSelectorFollowsTheCoder(t *testing.T) {
	coder := config.Craft{Model: "claude-coder", Access: config.CredentialVertex}
	for _, tc := range []struct {
		own           config.Craft
		model, access string
	}{
		{config.Craft{}, "claude-coder", config.CredentialVertex},
		{config.Craft{Model: "claude-cheap"}, "claude-cheap", config.CredentialVertex},
	} {
		eff, ps := Resolve([]Layer{{Name: SourceLocal, Crafts: config.Crafts{Coder: coder, TestSelector: tc.own}}}, false)
		if len(ps) > 0 {
			t.Fatal(ps)
		}
		model, name := ModelFor(eff, "test-selector")
		if access := eff[config.CraftTestSelector].Access; model != tc.model || access != tc.access || name != config.CraftTestSelector {
			t.Errorf("own %+v: (%q, %q, %q), want (%q, %q, %q)", tc.own, model, access, name, tc.model, tc.access, config.CraftTestSelector)
		}
	}
}
