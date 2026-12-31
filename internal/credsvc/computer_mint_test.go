package credsvc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestPersonTokensAskForSixHundredSeconds(t *testing.T) {
	const account = "fugaro-person-viewer@p.iam.gserviceaccount.com"
	var status int
	var audiences []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer own" {
			t.Error("the call does not carry the service's own credential")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"echoed"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/projects/-/serviceAccounts/" + account + ":generateAccessToken":
			if body["lifetime"] != "600s" || len(body["scope"].([]any)) != 3 {
				t.Errorf("the access token was asked for with %v", body)
			}
			_, _ = w.Write([]byte(`{"accessToken":"lent","expireTime":"2027-01-01T00:10:00Z"}`))
		case "/v1/projects/-/serviceAccounts/" + account + ":generateIdToken":
			if body["includeEmail"] != true {
				t.Errorf("the ID token was asked for with %v", body)
			}
			audiences = append(audiences, body["audience"])
			_, _ = w.Write([]byte(`{"token":"door"}`))
		default:
			t.Errorf("called %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	p := NewPersonTokens(oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "own"})).(personTokens)
	p.endpoint = srv.URL

	token, expires, door, err := p.Lend(context.Background(), account, []string{"https://a", "https://b"})
	if err != nil || token != "lent" || !expires.Equal(time.Date(2027, 1, 1, 0, 10, 0, 0, time.UTC)) ||
		!reflect.DeepEqual(door, map[string]string{"https://a": "door", "https://b": "door"}) || !reflect.DeepEqual(audiences, []any{"https://a", "https://b"}) {
		t.Fatalf("Lend = %q, %s, %v, %v (audiences %v)", token, expires, door, err, audiences)
	}

	status = http.StatusForbidden
	if _, _, _, err := p.Lend(context.Background(), account, nil); err == nil || strings.Contains(err.Error(), "echoed") || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v, want the status and never the body", err)
	}
}
