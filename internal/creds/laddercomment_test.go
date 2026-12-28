package creds

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLadderCommentClientSendsNoText(t *testing.T) {
	const run, ladder = "20260101-000000-aaaa", "20260101-000001-bbbb"
	var got, path, auth string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, path, auth = string(b), r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"request_refused","reason":"closed"}`))
	}))
	defer srv.Close()
	c := &ServiceLadderComment{URL: srv.URL, AppID: "12", IDToken: func(context.Context) (string, error) { return "id-token", nil }}

	if err := c.Comment(context.Background(), "acme/aurora", 7, run, "R2", ladder); err != nil {
		t.Fatal(err)
	}
	want := `{"repository":"acme/aurora","app_id":"12","number":7,"run_id":"` + run + `","rung":"R2","ladder_run":"` + ladder + `"}`
	if got != want || path != LadderCommentPath || auth != "Bearer id-token" {
		t.Errorf("sent %s to %s as %q", got, path, auth)
	}

	status = http.StatusBadRequest
	if err := c.Comment(context.Background(), "acme/aurora", 7, run, "R2", ladder); !errors.Is(err, ErrLadderComment) {
		t.Errorf("a refusal answered %v", err)
	}

	got = ""
	if err := c.Comment(context.Background(), "acme/aurora", 7, run, "R9", ladder); !errors.Is(err, ErrLadderComment) || got != "" {
		t.Errorf("an unknown rung: %v, sent %q", err, got)
	}
}
