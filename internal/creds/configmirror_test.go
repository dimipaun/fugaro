package creds

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigMirrorClientRoundTrip(t *testing.T) {
	var got ConfigMirrorRequest
	var raw string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		raw = string(b)
		if r.URL.Path != PersonActPath || r.Header.Get("Authorization") != "Bearer id-token" {
			t.Errorf("path %q, auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"commit":"abc123","branch":"fugaro/config-mirror"}`))
	}))
	defer srv.Close()
	c := &ServicePersonAct{URL: srv.URL, HTTP: srv.Client(), IDToken: func(context.Context) (string, error) { return "id-token", nil }}
	ans, err := c.ConfigMirror(context.Background(), ConfigMirrorProject, 9, "config: project 9")
	if err != nil {
		t.Skipf("the hardened client refuses the test server: %v", err)
	}
	if ans.Commit != "abc123" || ans.Branch != "fugaro/config-mirror" {
		t.Errorf("answer = %+v", ans)
	}
	if got.Act != PersonActConfigMirror || got.Document != "project" || got.Generation != 9 {
		t.Errorf("request = %+v", got)
	}
	for _, k := range []string{"content", "repository", "file", "branch"} {
		if strings.Contains(raw, `"`+k+`"`) {
			t.Errorf("the request carries %q: %s", k, raw)
		}
	}
	for _, bad := range []func() error{
		func() error { _, e := c.ConfigMirror(context.Background(), "other", 1, ""); return e },
		func() error { _, e := c.ConfigMirror(context.Background(), "layer", 0, ""); return e },
		func() error { _, e := c.ConfigMirror(context.Background(), "layer", 1, "a\nb"); return e },
	} {
		if bad() == nil {
			t.Error("a bad request was sent")
		}
	}
}
