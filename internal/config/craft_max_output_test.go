package config

import "testing"

func TestCraftMaxOutputRange(t *testing.T) {
	for n, ok := range map[int64]bool{-1: false, 0: true, 1: true, MaxOutputTokensLimit: true, MaxOutputTokensLimit + 1: false} {
		ps := ValidateCrafts(Crafts{Review: Craft{MaxOutputTokens: n}})
		if (len(ps) == 0) != ok {
			t.Errorf("%d: %v, want ok=%v", n, ps, ok)
		}
		if !ok && len(ps) == 1 && ps[0].Path != "agent.crafts.review.max_output_tokens" {
			t.Errorf("%d: path %q", n, ps[0].Path)
		}
	}
}
