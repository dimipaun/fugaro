package github

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

type fixedToken string

func (t fixedToken) Token(context.Context, time.Duration) (string, time.Time, error) {
	return string(t), time.Time{}, nil
}

func zipOf(t *testing.T, mode fs.FileMode, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// actionsServer serves one run with one artifact whose bytes are blob, from a
// second host that the API redirects to.
func actionsServer(t *testing.T, listing string, blob []byte) *Actions {
	t.Helper()
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("the storage host was sent Authorization %q", got)
		}
		w.Write(blob)
	}))
	t.Cleanup(storage.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t" {
			t.Errorf("%s: no token", r.URL.Path)
		}
		switch r.URL.Path {
		case "/repos/o/r/actions/runs/7/artifacts":
			fmt.Fprint(w, listing)
		case "/repos/o/r/actions/artifacts/1/zip":
			http.Redirect(w, r, storage.URL+"/blob?sig=x", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	return newActions(t, api.URL)
}

func newActions(t *testing.T, base string) *Actions {
	t.Helper()
	a, err := NewActions(ActionsOptions{Owner: "o", Repo: "r", Token: fixedToken("t"), BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const oneArtifact = `{"artifacts":[
 {"id":1,"name":"fugaro-junit-a","size_in_bytes":10,"archive_download_url":"http://elsewhere.invalid/x"},
 {"id":2,"name":"other","size_in_bytes":10,"expired":true}]}`

func TestActionsRunsArtifacts(t *testing.T) {
	a := actionsServer(t, oneArtifact, zipOf(t, 0o644, map[string]string{"dir/a.xml": "<a/>"}))
	got, err := a.Artifacts(context.Background(), 7, "fugaro-junit")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "fugaro-junit-a" || len(got[0].Files) != 1 || string(got[0].Files[0]) != "<a/>" {
		t.Fatalf("got %+v", got)
	}
}

// A re-run lists every attempt's artifacts; an older one's failures must not
// survive a green re-run.
func TestActionsRunsRerunArtifacts(t *testing.T) {
	const older = `{"id":0,"name":"fugaro-junit-a","size_in_bytes":10}`
	listing := strings.Replace(oneArtifact, "[", "["+older+",", 1)
	a := actionsServer(t, listing, zipOf(t, 0o644, map[string]string{"a.xml": "<a/>"}))
	if got, err := a.Artifacts(context.Background(), 7, "fugaro-junit"); err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// Part of a run's reports is not a full run; a run with none left is no error.
func TestActionsRunsExpiredArtifacts(t *testing.T) {
	const expired = `{"id":3,"name":"fugaro-junit-old","expired":true}`
	a := actionsServer(t, strings.Replace(oneArtifact, "]}", ","+expired+"]}", 1), nil)
	if _, err := a.Artifacts(context.Background(), 7, "fugaro-junit"); !errors.Is(err, gitprov.ErrBadArtifact) {
		t.Errorf("some expired: %v", err)
	}
	a = actionsServer(t, `{"artifacts":[`+expired+`]}`, nil)
	if got, err := a.Artifacts(context.Background(), 7, "fugaro-junit"); err != nil || len(got) != 0 {
		t.Errorf("all expired: %v, %v", got, err)
	}
}

func TestActionsRunsHostileArtifacts(t *testing.T) {
	bomb := zipOf(t, 0o644, map[string]string{"a.xml": strings.Repeat("0", 4<<20)})
	many := map[string]string{}
	for i := range maxZipEntries + 1 {
		many[fmt.Sprint(i)] = ""
	}
	for name, blob := range map[string][]byte{
		"parent":    zipOf(t, 0o644, map[string]string{"../../etc/x": "x"}),
		"absolute":  zipOf(t, 0o644, map[string]string{"/etc/x": "x"}),
		"backslash": zipOf(t, 0o644, map[string]string{`..\x`: "x"}),
		"symlink":   zipOf(t, fs.ModeSymlink|0o777, map[string]string{"a": "/etc/passwd"}),
		"ratio":     bomb,
		"entries":   zipOf(t, 0o644, many),
		"not a zip": []byte("nope"),
		"too big":   make([]byte, maxZipBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := actionsServer(t, oneArtifact, blob).Artifacts(context.Background(), 7, "fugaro-junit")
			if !errors.Is(err, gitprov.ErrBadArtifact) || got != nil {
				t.Fatalf("not refused as bad: %d artifacts, %v", len(got), err)
			}
			if strings.Contains(err.Error(), "sig=") {
				t.Errorf("the signed URL is in the error: %v", err)
			}
		})
	}
	if _, _, err := unzip(zipOf(t, 0o644, map[string]string{"a": "12345"}), 4); err == nil {
		t.Error("over the unzipped limit was accepted")
	}
	declared := `{"artifacts":[{"id":1,"name":"fugaro-junit","size_in_bytes":1000000000}]}`
	if _, err := actionsServer(t, declared, nil).Artifacts(context.Background(), 7, "fugaro-junit"); err == nil {
		t.Error("an artifact declared over the limit was downloaded")
	}
}

func TestActionsRunsListing(t *testing.T) {
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/actions/workflows/ci.yml/runs" {
			t.Errorf("path %s", r.URL.Path)
		}
		// Only the events that can count are asked for, one by one.
		switch r.URL.Query().Get("event") {
		case "schedule":
		case "workflow_dispatch", "push":
			if r.URL.Query().Get("page") == "" {
				fmt.Fprint(w, `{"workflow_runs":[]}`)
				return
			}
		default:
			if r.URL.Query().Get("page") == "" {
				t.Errorf("event %s", r.URL.RawQuery)
			}
		}
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `{"workflow_runs":[{"id":3,"status":"completed","conclusion":"success","head_repository":null}]}`)
			return
		}
		if r.URL.Query().Get("branch") != "main" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=2>; rel="next"`, base, r.URL.Path))
		fmt.Fprint(w, `{"workflow_runs":[
 {"id":1,"head_sha":"abc","event":"schedule","status":"completed","conclusion":"failure","created_at":"2026-12-01T00:00:00Z","head_repository":{"full_name":"fork/r"}},
 {"id":2,"status":"completed","conclusion":"cancelled"}]}`)
	}))
	defer srv.Close()
	base = srv.URL
	got, err := newActions(t, srv.URL).Runs(context.Background(), "ci.yml", "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 1 || got[0].SHA != "abc" || got[0].HeadRepo != "fork/r" || got[0].Event != "schedule" || got[0].Conclusion != "failure" || got[0].At.IsZero() || got[1].ID != 3 || got[1].HeadRepo != "" {
		t.Fatalf("got %+v", got)
	}
	if _, err := newActions(t, srv.URL).Runs(context.Background(), "..", "main"); err == nil {
		t.Error("a dot-dot workflow was accepted")
	}
}

func TestActionsRunsCloneAnswers(t *testing.T) {
	a := newActions(t, "")
	if _, err := a.ChangedFiles(context.Background(), "a", "b"); err == nil {
		t.Error("no clone, no error")
	}
	a.o.ChangedFiles = func(_ context.Context, from, to string) ([]string, error) { return []string{from, to}, nil }
	got, err := a.ChangedFiles(context.Background(), "a", "b")
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got, err)
	}
}

// A job's log is read up to its last error, with the time before each line taken off.
func TestActionsJobLog(t *testing.T) {
	serve := func(log string, status int) *Actions {
		storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("the storage host was sent the token")
			}
			fmt.Fprint(w, log)
		}))
		t.Cleanup(storage.Close)
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/repos/o/r/actions/jobs/5/logs" || r.Header.Get("Authorization") != "Bearer t" {
				t.Errorf("asked %s", r.URL.Path)
			}
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			http.Redirect(w, r, storage.URL+"/log?sig=x", http.StatusFound)
		}))
		t.Cleanup(api.Close)
		return newActions(t, api.URL)
	}
	const at = "2027-01-01T10:00:00.1234567Z "
	got, err := serve("\ufeff"+at+"go test\n"+at+"--- FAIL: TestFetch\n"+at+"##[error]Process completed with exit code 1.\n"+at+"Post job cleanup.\n", 0).JobLog(t.Context(), 5)
	if want := "go test\n--- FAIL: TestFetch\n##[error]Process completed with exit code 1."; err != nil || got != want {
		t.Errorf("the log is %q, %v", got, err)
	}
	got, err = serve(strings.Repeat("a line of noise\n", maxLogTail/8)+"the end", 0).JobLog(t.Context(), 5)
	if err != nil || len(got) > maxLogTail || !strings.HasPrefix(got, "a line") || !strings.HasSuffix(got, "the end") {
		t.Errorf("a long log is %d bytes from %.20q, %v", len(got), got, err)
	}
	if _, err := serve("", http.StatusNotFound).JobLog(t.Context(), 5); !errors.Is(err, gitprov.ErrBadArtifact) {
		t.Errorf("a log that is gone: %v", err)
	}
	if _, err := serve("", http.StatusForbidden).JobLog(t.Context(), 5); err == nil || errors.Is(err, gitprov.ErrBadArtifact) {
		t.Errorf("a refused log: %v", err)
	}
}
