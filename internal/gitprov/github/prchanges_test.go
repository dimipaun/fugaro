package github

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// changesHandler answers pull request 12 at each of heads in turn (the last one
// for good), changing changed files, and its files listing through files.
func changesHandler(changed int, heads []string, files func(w http.ResponseWriter, r *http.Request)) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/repos/acme/web/pulls/12":
			body := pullJSON(12, "T", heads[0], false)
			io.WriteString(w, fmt.Sprintf(`{"changed_files": %d, %s`, changed, body[1:]))
			if len(heads) > 1 {
				heads = heads[1:]
			}
		case "/repos/acme/web/pulls/12/files":
			files(w, r)
		default:
			return false
		}
		return true
	}
}

// atHead is the field that says which commit a row was read at.
func atHead(sha string) string {
	return `"contents_url": "https://api.github.com/repos/acme/web/contents/a.go?ref=` + sha + `", `
}

func TestPRChangesReportsBothSidesOfARename(t *testing.T) {
	p := fakeAPI(t, changesHandler(3, []string{mergeHead}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "" {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/acme/web/pulls/12/files?per_page=100&page=2>; rel="next"`, r.Host))
			io.WriteString(w, `[{`+atHead(mergeHead)+`"filename": "docs/a.go", "previous_filename": "auth/a.go", "status": "renamed", "changes": 0},
				{`+atHead(mergeHead)+`"filename": "b.go", "status": "modified", "changes": 2, "patch": "@@ -1 +1 @@"}]`)
			return
		}
		io.WriteString(w, `[{`+atHead(mergeHead)+`"filename": "c.go", "status": "added", "changes": 1, "patch": "@@ +1 @@"}]`)
	}))
	got, err := p.PRChanges(ctx, 12, mergeHead)
	if err != nil {
		t.Fatal(err)
	}
	want := []gitprov.PRChange{
		{Path: "docs/a.go", PreviousPath: "auth/a.go"},
		{Path: "b.go", Patch: "@@ -1 +1 @@"},
		{Path: "c.go", Patch: "@@ +1 @@"},
	}
	if !slices.Equal(got.Files, want) || got.Truncated || got.PatchTruncated {
		t.Fatalf("PRChanges = %+v", got)
	}
}

func TestPRChangesWithNoPatchIsPatchTruncated(t *testing.T) {
	for _, file := range []string{
		`{"filename": "big.go", "status": "modified", "changes": 9000}`,
		`{"filename": "logo.png", "status": "added", "changes": 0}`,
		`{"filename": "b.go", "previous_filename": "a.go", "status": "renamed", "changes": 3}`,
	} {
		p := fakeAPI(t, changesHandler(1, []string{mergeHead}, func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "[{"+atHead(mergeHead)+file[1:]+"]")
		}))
		got, err := p.PRChanges(ctx, 12, mergeHead)
		if err != nil || !got.PatchTruncated {
			t.Errorf("PRChanges of %s = %+v, %v; want PatchTruncated", file, got, err)
		}
	}
}

func TestPRChangesRefusesAMovedHead(t *testing.T) {
	for name, heads := range map[string][]string{
		"before the paging": {mergeOther},
		"after the paging":  {mergeHead, mergeOther},
	} {
		p := fakeAPI(t, changesHandler(0, heads, func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `[]`)
		}))
		if _, err := p.PRChanges(ctx, 12, mergeHead); !errors.Is(err, gitprov.ErrHeadMoved) {
			t.Errorf("%s: PRChanges = %v, want ErrHeadMoved", name, err)
		}
	}
}

func TestPRChangesAtTheLimitIsTruncated(t *testing.T) {
	page := "[" + strings.TrimSuffix(strings.Repeat(`{`+atHead(mergeHead)+`"filename": "a.go", "patch": "@@"},`, 100), ",") + "]"
	pages := 0
	p := fakeAPI(t, changesHandler(changesLimit, []string{mergeHead}, func(w http.ResponseWriter, r *http.Request) {
		if pages++; pages < changesMaxPages {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/acme/web/pulls/12/files?page=%d>; rel="next"`, r.Host, pages+1))
		}
		io.WriteString(w, page)
	}))
	got, err := p.PRChanges(ctx, 12, mergeHead)
	if err != nil || !got.Truncated || len(got.Files) != changesLimit {
		t.Fatalf("PRChanges = %d files, truncated %v, %v", len(got.Files), got.Truncated, err)
	}
}

// GitHub may serve the listing of an older head after the pull request moved.
func TestPRChangesRefusesARowOfAnotherHead(t *testing.T) {
	for name, tc := range map[string]struct {
		row   string
		moved bool
	}{
		"another head":   {`{` + atHead(mergeOther) + `"filename": "a.go", "status": "modified", "patch": "@@"}`, true},
		"no head at all": {`{"filename": "a.go", "status": "modified", "patch": "@@"}`, true},
		"a removed file": {`{` + atHead(mergeOther) + `"filename": "a.go", "status": "removed", "patch": "@@"}`, false},
	} {
		p := fakeAPI(t, changesHandler(1, []string{mergeHead}, func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "["+tc.row+"]")
		}))
		if _, err := p.PRChanges(ctx, 12, mergeHead); errors.Is(err, gitprov.ErrHeadMoved) != tc.moved || !tc.moved && err != nil {
			t.Errorf("%s: PRChanges = %v, want ErrHeadMoved %v", name, err, tc.moved)
		}
	}
}

func TestPRChangesShortOfTheCountIsTruncated(t *testing.T) {
	p := fakeAPI(t, changesHandler(2, []string{mergeHead}, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "[{"+atHead(mergeHead)+`"filename": "a.go", "patch": "@@"}]`)
	}))
	if got, err := p.PRChanges(ctx, 12, mergeHead); err != nil || !got.Truncated {
		t.Fatalf("PRChanges = %+v, %v; want Truncated", got, err)
	}
}
