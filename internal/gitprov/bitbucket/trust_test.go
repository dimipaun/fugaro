package bitbucket

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

var _ gitprov.TrustReader = (*Provider)(nil)

const (
	aliceUUID = "{00000000-0000-4000-8000-000000000001}"
	bobUUID   = "{00000000-0000-4000-8000-000000000002}"
	appUUID   = "{00000000-0000-4000-8000-0000000000ff}"
	appID     = "712020:00000000-0000-4000-8000-0000000000ff"
)

func by(id, uuid string) gitprov.Comment { return gitprov.Comment{AuthorID: id, AuthorUUID: uuid} }

// reviewersAPI answers each read of the default reviewers with answer, and
// counts them.
func reviewersAPI(t *testing.T, answer http.HandlerFunc) (*Provider, *int) {
	t.Helper()
	asked := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/2.0/repositories/acme/web/effective-default-reviewers" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		*asked++
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	p, err := New(Options{Workspace: "acme", Slug: "web", Token: "t", BaseURL: srv.URL + "/2.0"})
	if err != nil {
		t.Fatal(err)
	}
	return p, asked
}

// The fixture has Check 1850's fields. Both kinds of reviewer in one answer, the
// second page, the null user and the one with no account_id are made up.
func TestHostTrustBitbucket(t *testing.T) {
	// The fixture holds one listing, so a second one would fail.
	got, err := openAPI(t, "default_reviewers.json", nil).HostTrust(ctx, []gitprov.Comment{
		by(aliceID, "{00000000-0000-4000-8000-0000000000aa}"), by(aliceID, aliceUUID), // on the repository, by account_id
		by(bobID, bobUUID), // inherited, by UUID
		by("557058:stranger", "{00000000-0000-4000-8000-000000000003}"),
		by("557058:no-uuid", ""), // must not match the reviewer who has no account_id
		by("", bobUUID),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{aliceID: gitprov.ReasonDefaultReviewer, bobID: gitprov.ReasonDefaultReviewer}
	if !maps.Equal(got.Reasons, want) || got.Refused != "" || got.NotAsked != 0 {
		t.Errorf("got %+v, want reasons %v", got, want)
	}
}

func TestHostTrustBitbucketNobody(t *testing.T) {
	p, asked := reviewersAPI(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"values":[]}`) })
	if got, err := p.HostTrust(ctx, []gitprov.Comment{by("", aliceUUID)}); err != nil || len(got.Reasons) != 0 || *asked != 0 {
		t.Errorf("no author to ask about: %+v, %v, %d requests", got, err, *asked)
	}
	if got, err := p.HostTrust(ctx, []gitprov.Comment{by(aliceID, aliceUUID)}); err != nil || len(got.Reasons) != 0 || got.Refused != "" || *asked != 1 {
		t.Errorf("no default reviewer: %+v, %v, %d requests", got, err, *asked)
	}
}

func TestAnAppIsNoReviewer(t *testing.T) {
	bot := by(aliceID, aliceUUID)
	bot.Bot = true
	got, err := openAPI(t, "default_reviewers.json", nil).HostTrust(ctx, []gitprov.Comment{
		by(appID, appUUID),          // the reviewer is an app, the comment does not say so
		by(aliceID, aliceUUID), bot, // the comment says so, the reviewer does not
		by("557058:stranger", ""),
	})
	if err != nil || len(got.Reasons) != 0 {
		t.Fatalf("got %+v, %v, want nobody", got, err)
	}
}

func TestReviewersRefused(t *testing.T) {
	const service = `{"error":"request_refused","message":"the request is refused before any credential is read: %s"}`
	comments := []gitprov.Comment{by(aliceID, aliceUUID)}
	for name, tc := range map[string]struct {
		status  int
		body    string
		refused string // empty wants an error
	}{
		"403":                       {403, `{"type":"error","error":{"message":"host words"}}`, "HTTP 403"},
		"404":                       {404, `{"type":"error","error":{"message":"host words"}}`, "HTTP 404"},
		"403 with no JSON":          {403, `host words`, "HTTP 403"},
		"a proxy without the call":  {400, fmt.Sprintf(service, "call_not_allowed"), "HTTP 400"},
		"another proxy refusal":     {400, fmt.Sprintf(service, "not_admitted"), ""},
		"400 of the host":           {400, `{"type":"error","error":{"message":"call_not_allowed"}}`, ""},
		"the service's own 403":     {403, `{"error":"unverified_run_identity","message":"no"}`, ""},
		"401":                       {401, `{}`, ""},
		"429":                       {429, `{}`, ""},
		"503":                       {503, `{"error":"state_unavailable"}`, ""},
		"200 that names no listing": {200, `{}`, ""},
		"200 with no body":          {200, ``, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, asked := reviewersAPI(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got, err := p.HostTrust(ctx, comments)
			if *asked != 1 {
				t.Errorf("sent %d requests, want 1", *asked)
			}
			if tc.refused == "" {
				if err == nil {
					t.Fatalf("got %+v and no error", got)
				}
				return
			}
			if err != nil || len(got.Reasons) != 0 {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !strings.Contains(got.Refused, tc.refused) || len(got.Refused) > 140 || strings.Contains(got.Refused, "host words") {
				t.Errorf("refused = %q, want one short line with %q and not the host's words", got.Refused, tc.refused)
			}
		})
	}
}

type refusedMint struct{ gitprov.TokenSource }

func (refusedMint) Token(context.Context, time.Duration) (string, time.Time, error) {
	return "", time.Time{}, &httpjson.StatusError{Status: http.StatusForbidden}
}

// A refused token mint is no answer about the reviewers.
func TestAFailedMintIsNoRefusal(t *testing.T) {
	p, asked := reviewersAPI(t, func(http.ResponseWriter, *http.Request) {})
	p.tokens = refusedMint{}
	if got, err := p.HostTrust(ctx, []gitprov.Comment{by(aliceID, aliceUUID)}); err == nil || *asked != 0 {
		t.Errorf("got %+v, %v, %d requests", got, err, *asked)
	}
}

// A page that fails leaves no answer; a refused one keeps what was found.
func TestReviewersSecondPage(t *testing.T) {
	status := 0
	p, _ := reviewersAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			w.WriteHeader(status)
			return
		}
		fmt.Fprintf(w, `{"values":[{"user":{"type":"user","uuid":%q}}],"next":"http://%s%s?page=2"}`, aliceUUID, r.Host, r.URL.Path)
	})
	comments := []gitprov.Comment{by(aliceID, aliceUUID)}
	status = http.StatusBadGateway
	if got, err := p.HostTrust(ctx, comments); err == nil || got.Reasons != nil {
		t.Errorf("a failed page = %+v, %v", got, err)
	}
	status = http.StatusForbidden
	if got, err := p.HostTrust(ctx, comments); err != nil || got.Refused == "" || got.Reasons[aliceID] != gitprov.ReasonDefaultReviewer {
		t.Errorf("a refused page = %+v, %v", got, err)
	}
}
