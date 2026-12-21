package projectpolicy

import (
	"slices"
	"testing"
)

// TestNodeWithModelGradesDecodes: a node the release behind published with a
// model_grades member decodes under both readers, the member a known key read
// and ignored, never an unknown one (docs/grade-engines X2).
func TestNodeWithModelGradesDecodes(t *testing.T) {
	raw := []byte(`{"version": ` + itoa(Version) + `, "budget": {"mode": "enforce", "per_run_usd": 5},` +
		`"model_grades": {"strong": {"model": "anthropic/claude-sonnet-5.5", "access": "openrouter-main"}}}`)
	for name, decode := range map[string]func([]byte) (*Policy, bool, error){"Decode": Decode, "DecodeStrict": DecodeStrict} {
		p, _, err := decode(raw)
		if err != nil {
			t.Fatalf("%s refused a node carrying model_grades: %v", name, err)
		}
		if slices.Contains(p.UnknownKeys, "model_grades") {
			t.Errorf("%s lists model_grades as unknown: %v", name, p.UnknownKeys)
		}
	}
}
