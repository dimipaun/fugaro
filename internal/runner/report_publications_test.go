package runner

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
)

func TestReportPublicationLines(t *testing.T) {
	rec := &runstore.Record{RunID: "20261101-150000-c3c3", Outcome: runstore.OutcomeReady}
	if got := Report(rec, "loc", nil); strings.Contains(got, "Publications") {
		t.Fatalf("a run that published nothing:\n%s", got)
	}
	rec.Publications = []runstore.Publication{
		{Name: "web", Version: "1.2.0", Status: runstore.PublicationPublished},
		{Name: "api", Status: runstore.PublicationFailed},
		{Name: "web", Version: "`x`\n\n@someone **forged**", Status: runstore.PublicationReused},
		{Name: "", Version: "@someone", Status: runstore.PublicationPublished},
		{Name: "cli", Version: "\u200b", Status: "@someone"},
	}
	got := Report(rec, "loc", nil)
	want := "**Publications:**\n\n" +
		"- `web` `1.2.0` `published` (name listed more than once)\n" +
		"- `api` - `failed`\n" +
		"- `web` `` `x` @someone **forged** `` `reused` (name listed more than once)\n" +
		"- - `@someone` `published`\n" +
		"- `cli` - `@someone`\n\n"
	if !strings.Contains(got, want) {
		t.Errorf("report does not hold\n%s\ngot:\n%s", want, got)
	}
}

// TestReportPublicationKeptReason: an entry kept after a later publish failed
// says so; a failed one's reason stays in the record.
func TestReportPublicationKeptReason(t *testing.T) {
	rec := &runstore.Record{RunID: "20261101-150000-c3c3", Outcome: runstore.OutcomeReady, Publications: []runstore.Publication{
		{Name: "web", Version: "1.2.0", Status: runstore.PublicationPublished, Reason: "the final commit was not published: @someone"},
		{Name: "api", Version: "1.1.0", Status: runstore.PublicationReused, Reason: "kept"},
		{Name: "cli", Status: runstore.PublicationFailed, Reason: "exited 3"},
	}}
	got := Report(rec, "loc", nil)
	want := "- `web` `1.2.0` `published`: `the final commit was not published: @someone`\n" +
		"- `api` `1.1.0` `reused`: `kept`\n" +
		"- `cli` - `failed`\n\n"
	if !strings.Contains(got, want) {
		t.Errorf("report does not hold\n%s\ngot:\n%s", want, got)
	}
}
