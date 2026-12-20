package escalation

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/rigor"
)

var catalog = map[string]int{"small": 5, "mid": 10, "big": 20}

func TestPickEngineNext(t *testing.T) {
	for cur, want := range map[string]string{"small": "mid", "mid": "big"} {
		if got, ok := PickEngine(catalog, cur, Next); !ok || got != want {
			t.Errorf("next above %s = %q, %v; want %q", cur, got, ok, want)
		}
	}
}

func TestPickEngineHighest(t *testing.T) {
	if got, ok := PickEngine(catalog, "small", Highest); !ok || got != "big" {
		t.Errorf("highest = %q, %v; want big", got, ok)
	}
}

// TestPickEngineNoBaselineTakesLowest: no engine, or one with no strength,
// starts below the lowest (D4573).
func TestPickEngineNoBaselineTakesLowest(t *testing.T) {
	for _, cur := range []string{"", "unranked"} {
		if got, ok := PickEngine(catalog, cur, Next); !ok || got != "small" {
			t.Errorf("next from %q = %q, %v; want small", cur, got, ok)
		}
		if got, ok := PickEngine(catalog, cur, Highest); !ok || got != "big" {
			t.Errorf("highest from %q = %q, %v; want big", cur, got, ok)
		}
	}
}

func TestPickEngineNothingAboveRefuses(t *testing.T) {
	for _, p := range Picks {
		if got, ok := PickEngine(catalog, "big", p); ok {
			t.Errorf("%s above the top = %q; want a refusal", p, got)
		}
	}
}

func TestPickEngineNoStrengthsRefuses(t *testing.T) {
	for _, p := range Picks {
		if got, ok := PickEngine(nil, "", p); ok {
			t.Errorf("%s with no strengths = %q; want a refusal", p, got)
		}
	}
	if _, ok := PickEngine(catalog, "", "stronger"); ok {
		t.Error("an unknown pick answered")
	}
}

// TestRowRefusesAnUnknownPick: a threshold row with no pick, or one outside
// the vocabulary, is refused like an unknown grade.
func TestRowRefusesAnUnknownPick(t *testing.T) {
	for _, p := range []Pick{"", "stronger"} {
		th := DefaultThresholds()
		row := th.Rows[rigor.Pro]
		row.Pick = p
		th.Rows[rigor.Pro] = row
		if got, reason := Decide(settled(rigor.Pro), th); !got.Refuse {
			t.Errorf("pick %q: Decide = %+v, %q; want a refusal", p, got, reason)
		}
	}
}
