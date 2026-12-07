package watch

import "testing"

func TestCursorFollowsRunAcrossRebuild(t *testing.T) {
	before := []Cursor{{"a", "r1"}, {"a", "r2"}, {"b", "r3"}}
	after := []Cursor{{"a", "r1"}, {"b", "r3"}} // r2 finished and was filtered out
	if got := Resolve(after, before, Cursor{"a", "r2"}); got != (Cursor{"b", "r3"}) {
		t.Fatalf("vanished run resolved to %+v, want the row that slid up", got)
	}
	if got := Resolve(after, before, Cursor{"b", "r3"}); got != (Cursor{"b", "r3"}) {
		t.Fatalf("present run moved to %+v", got)
	}
}

// The common case: a vanished row's "old position" is filled by the row that
// was after it, not the one before it (removing an item from a list slides the
// rest up, it doesn't slide them down). When both an earlier and a later row
// survive, Resolve must prefer the later one.
func TestCursorPrefersDownwardNeighbourOverUpward(t *testing.T) {
	before := []Cursor{{"a", "r1"}, {"a", "r2"}, {"a", "r3"}}
	after := []Cursor{{"a", "r1"}, {"a", "r3"}} // r2 vanished; r1 and r3 both remain
	if got := Resolve(after, before, Cursor{"a", "r2"}); got != (Cursor{"a", "r3"}) {
		t.Fatalf("got %+v, want r3 (the row that slid up into r2's old slot), not r1", got)
	}
}

// When nothing below the vanished row survives, Resolve climbs back to the row
// before it; when every earlier row is gone too, it falls back to the first
// row; and an empty list gives the zero Cursor.
func TestCursorFallsBackToPreviousThenFirstRow(t *testing.T) {
	before := []Cursor{{"a", "r1"}, {"a", "r2"}, {"b", "r3"}}
	if got := Resolve([]Cursor{{"a", "r1"}}, before, Cursor{"a", "r2"}); got != (Cursor{"a", "r1"}) {
		t.Fatalf("got %+v, want the previous row", got)
	}
	if got := Resolve([]Cursor{{"b", "r3"}}, before, Cursor{"a", "r1"}); got != (Cursor{"b", "r3"}) {
		t.Fatalf("got %+v, want the first row", got)
	}
	if got := Resolve(nil, before, Cursor{"a", "r1"}); got != (Cursor{}) {
		t.Fatalf("empty list gave %+v, want the zero Cursor", got)
	}
}

// A finished run is a selectable row too (design generic-tool §10.3: "x on
// the selected row" dismisses it, any finished run and not only a failure —
// owner spec 2026-10-22, item 4), listed after the live runs so x can target
// one without a special key.
func TestRowsIncludesFinishedAfterRuns(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "a", Runs: []RunRow{{Run: "r1"}}, Finished: []RunRow{{Run: "f1"}}},
		{Slug: "b", Runs: []RunRow{{Run: "r2"}}},
	}}
	got := Rows(v)
	want := []Cursor{{"a", "r1"}, {"b", "r2"}, {"a", "f1"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}

// The cursor walks runs only: no repository header is a row (D3704).
func TestRowsHasNoHeader(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "acme%2Fapp", Name: "acme/app", Runs: []RunRow{{Run: "r1"}}},
	}}
	got := Rows(v)
	want := []Cursor{{"acme%2Fapp", "r1"}}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
