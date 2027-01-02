package followup

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

func TestSnapshotRoundTrip(t *testing.T) {
	sel := sample()
	fetched := t0.Add(10 * time.Minute)
	s := NewSnapshot(7, sel, fetched)
	if s.Version != 1 || s.PR != 7 || !s.Since.Equal(t0) || !s.Fetched.Equal(fetched) {
		t.Fatalf("snapshot header: %+v", s)
	}
	if len(s.Comments) != len(sel.Comments) || s.Comments[0].Path != "internal/app/app.go" || s.Comments[0].Line != 42 || !s.Comments[0].Outdated {
		t.Fatalf("snapshot comments: %+v", s.Comments)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"version":1`, `"fetched_at"`, `"comments"`, `"author_id"`, `"created_at"`, `"omitted"`, `"untrusted_authors"`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("comments.json lacks %s: %s", key, b)
		}
	}
	var back Snapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, s) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", back, s)
	}

	// An empty selection still writes objects, never null.
	e, err := json.Marshal(NewSnapshot(7, Selection{}, fetched))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(e), "null") {
		t.Fatalf("empty snapshot has a null: %s", e)
	}
}

// TestSnapshotReasons: two accounts with one display name keep both reasons,
// each once, and an author whose comments were left out has none.
func TestSnapshotReasons(t *testing.T) {
	tr := trust()
	tr.Roles = map[string]bool{"3003": true}
	other := general("3", t0.Add(3*time.Minute), "a namesake")
	other.AuthorID = "3003"
	stranger := general("4", t0.Add(4*time.Minute), "me too")
	stranger.Author, stranger.AuthorID = "Mallory", unlistedID
	sel := Select([]gitprov.Comment{
		general("1", t0.Add(time.Minute), "one"), general("2", t0.Add(2*time.Minute), "two"), other, stranger,
	}, t0, tr, DefaultLimits, keep)
	snap := NewSnapshot(7, sel, t0)
	snap.TrustNotes = []string{"a note"}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"trust_notes":["a note"]`; !strings.Contains(string(b), want) {
		t.Fatalf("comments.json lacks %s: %s", want, b)
	}
	if want := `"author_reasons":{"Alice":["listed","fugaro_role"]}`; !strings.Contains(string(b), want) {
		t.Fatalf("comments.json lacks %s: %s", want, b)
	}
}
