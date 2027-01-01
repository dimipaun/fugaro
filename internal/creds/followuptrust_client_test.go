package creds

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestFollowUpTrustClient(t *testing.T) {
	status, body := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req FollowUpTrustRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !slices.Equal(req.IDs, []string{"1001", "1002"}) {
			t.Errorf("asked about %v: %v", req.IDs, err)
		}
		if r.Method != http.MethodPost || r.URL.Path != FollowUpTrustPath || r.Header.Get("Authorization") != "Bearer job" ||
			r.Header.Get("X-Fugaro-Run-Identity") != "run" || r.Header.Get("X-Fugaro-Run-Job") != "fugaro-job" {
			t.Errorf("asked %s %s with %v", r.Method, r.URL.Path, r.Header)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	run := "run"
	c := &ServiceFollowUpTrust{URL: srv.URL, Job: "fugaro-job", RunIDToken: func() string { return run },
		IDToken: func(context.Context) (string, error) { return "job", nil }}
	ask := func(s int, b string) (FollowUpTrustAnswer, error) {
		status, body = s, b
		return c.FollowUpTrust(context.Background(), []string{"1001", "1002"})
	}

	// An ID nobody asked about, and a field this client does not know.
	ans, err := ask(http.StatusOK, `{"trusted":["1001","9009"],"linked":["1002","1001","9009"],"later":1}`)
	if err != nil || !slices.Equal(ans.Trusted, []string{"1001"}) || !slices.Equal(ans.Linked, []string{"1002", "1001"}) {
		t.Errorf("answer = %+v, %v", ans, err)
	}
	if ans, err := ask(http.StatusOK, `{"trusted":null}`); err != nil || len(ans.Trusted)+len(ans.Linked) != 0 {
		t.Errorf("an answer that names nobody = %+v, %v", ans, err)
	}
	for _, s := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		if _, err := ask(s, "no"); !errors.Is(err, ErrFollowUpTrustAbsent) {
			t.Errorf("%d = %v, want the route absent", s, err)
		}
	}
	for s, b := range map[int]string{400: `{"error":"bad_request","message":"1001"}`, 401: "", 403: "{}", 302: "", 503: "1001", 200: "no"} {
		_, err := ask(s, b)
		if !errors.Is(err, ErrFollowUpTrust) || errors.Is(err, ErrFollowUpTrustAbsent) || strings.Contains(err.Error(), "1001") {
			t.Errorf("%d = %v, want a failure that may pass, with no value in it", s, err)
		}
	}
	run = ""
	if _, err := ask(http.StatusOK, "{}"); !errors.Is(err, ErrFollowUpTrust) {
		t.Errorf("with no run identity = %v", err)
	}
}
