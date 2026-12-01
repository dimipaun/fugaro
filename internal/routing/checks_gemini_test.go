package routing

import (
	"strings"
	"testing"
)

// TestProblemsAcceptGeminiOnVertex is GV4's pin on D3193's rule: a model the
// checked-in map spells for Vertex — the Gemini catalog GV3 put beside the
// Claude rows, which is also the row the price table charges — is a model
// Vertex may carry, on a source that names it and on one that names it as a
// written downgrade; every other model that is not Claude's is refused there,
// with Vertex's own reason.
//
// The map is the whole authority for both facts the rule names (a translation
// and a price): a spelling and a price are one row of vertex_gemini.go, and
// TestAnUnpricedGeminiModelIsRefused holds every row it lists to a price of its
// own (internal/pricing). So the check reads the map and not a second table,
// exactly as the rung under it does.
//
// The models here are canonical IDs and the patterns are prefixes of them
// (config.PatternMatches), which is how a project writes a table for a vendor's
// models: "google/gemini-*" claims both catalog rows, and Vertex's own spelling
// of a model ("gemini-3-pro") is not a model a run may call at all — it is an
// alias, and nothing may pin, route or charge one.
func TestProblemsAcceptGeminiOnVertex(t *testing.T) {
	t.Run("a_mapped_gemini_is_accepted", func(t *testing.T) {
		in := checksFixture(Table{{Match: "google/gemini-*", Chain: []Source{{Kind: KindVertex}}}},
			"google/gemini-3-flash", "google/gemini-3-pro")
		wantProblems(t, in)
	})

	t.Run("a_written_downgrade_to_a_gemini_model_is_accepted", func(t *testing.T) {
		// The rule is asked of the model the source would be SENT, which is the
		// one it names where it names one: an entry that runs Claude's models on
		// a cheaper Gemini one is a table a project may write, and it is the
		// written model that has to be one Vertex carries.
		in := checksFixture(Table{{Match: "claude-*", Chain: []Source{
			{Kind: KindVertex, Model: "google/gemini-3-flash"},
		}}}, "claude-sonnet-5-5")
		wantProblems(t, in)
	})

	t.Run("an_unmapped_non_claude_model_is_still_refused", func(t *testing.T) {
		in := checksFixture(Table{{Match: "deepseek/*", Chain: []Source{{Kind: KindVertex}}}},
			"deepseek/deepseek-v4")
		ps := wantProblems(t, in, CodeVertexModel)
		if ps[0].Path != "model_routing[0].chain[0]" {
			t.Errorf("the problem is at %s, want model_routing[0].chain[0]", ps[0].Path)
		}
		// The refusal is the Vertex rule's and not the map's generic one: a
		// model Vertex does not carry is refused with the reason it is not
		// carried, and a reader of the sentence knows both facts it names.
		if !strings.Contains(ps[0].Message, "deepseek/deepseek-v4") {
			t.Errorf("the problem is %q, and it does not name the model Vertex would be sent", ps[0].Message)
		}
		if !strings.Contains(ps[0].Message, "Vertex") {
			t.Errorf("the problem is %q, and it does not name the source the rule is about", ps[0].Message)
		}
	})

	t.Run("vertexs_own_spelling_is_not_a_model_a_run_can_call", func(t *testing.T) {
		// A pin carries the canonical ID and the map translates it; Vertex's own
		// spelling is not a model this build may be asked for (an alias is not a
		// model), so a table routing one to Vertex is refused rather than served
		// the ID it was written with.
		in := checksFixture(Table{{Match: "gemini-*", Chain: []Source{{Kind: KindVertex}}}},
			"gemini-3-pro")
		wantProblems(t, in, CodeVertexModel)
	})

	t.Run("the_claude_half_of_vertex_is_unchanged", func(t *testing.T) {
		// The lift is about the models that are not Claude's, and it reads the
		// map rather than replacing it: a Claude model a run's pins write as a
		// route's own ID has no Vertex spelling (the map's column is Vertex's
		// own ID for a Claude model), so it is refused as it was — the refusal
		// is the rung under the lift's, which is where it belongs.
		routed := checksFixture(Table{{Match: "anthropic/*", Chain: []Source{{Kind: KindVertex}}}},
			"anthropic/claude-sonnet-5.5")
		wantProblems(t, routed, CodeNoSpelling)
		// And a Gemini model through the project's Anthropic key is a model the
		// key does not reach: Vertex is a source of its own, and a table that
		// routes a vendor's model to the key is refused there.
		key := checksFixture(Table{{Match: "google/gemini-*", Chain: []Source{{Kind: KindAnthropic}}}},
			"google/gemini-3-flash")
		wantProblems(t, key, CodeNoReach)
	})
}
