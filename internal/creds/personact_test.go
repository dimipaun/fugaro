package creds

// The person act client (G2): what it sends, what it refuses before sending and
// what it relays of a refusal. The service is serviceFake; no value here is a
// credential.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func personActClient(f *serviceFake) *ServicePersonAct {
	return &ServicePersonAct{URL: f.srv.URL, IDToken: func(context.Context) (string, error) { return testIDToken, nil }}
}

func TestPersonActClientSendsTheAct(t *testing.T) {
	f := newServiceFake(t)
	f.answer = `{"url":"https://bitbucket.org/a/b/pull-requests/3","number":3,"branch":"fugaro/starter-fugaro-yaml","pushed":true}`
	ans, err := personActClient(f).Starter(context.Background(), testRepo, []byte("name: x\n"), "Add it", "")
	if err != nil || ans.Number != 3 || !ans.Pushed {
		t.Fatalf("Starter = %+v, %v", ans, err)
	}
	if len(f.calls) != 1 || f.calls[0].path != PersonActPath || f.calls[0].auth != "Bearer "+testIDToken {
		t.Fatalf("the call = %+v", f.calls)
	}
	var req PersonActRequest
	if err := json.Unmarshal([]byte(f.calls[0].body), &req); err != nil || req.Act != PersonActStarter || string(req.Content) != "name: x\n" {
		t.Errorf("the request = %+v, %v", req, err)
	}
}

func TestPersonActClientRelaysTheServiceSentence(t *testing.T) {
	f := newServiceFake(t)
	f.status = 400
	f.answer = `{"error":"request_refused","message":"the repository is not the published reports_commit repository:\n change it with ` + "`fugaro project policy publish`" + `"}`
	_, err := personActClient(f).StateSave(context.Background(), testRepo, "s1", "a.json", []byte("{}"), "state", "")
	if !errors.Is(err, ErrPersonAct) || !strings.Contains(err.Error(), "fugaro project policy publish") || strings.Contains(err.Error(), "\n") {
		t.Errorf("the error = %v", err)
	}
	if strings.Contains(err.Error(), testIDToken) {
		t.Error("the error carries the identity token")
	}
}

func TestPersonActClientRefusesBeforeSending(t *testing.T) {
	f := newServiceFake(t)
	c := personActClient(f)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"no content":     func() error { _, err := c.Starter(ctx, testRepo, nil, "s", ""); return err },
		"two-line title": func() error { _, err := c.Starter(ctx, testRepo, []byte("x"), "a\nb", ""); return err },
		"no stamp":       func() error { _, err := c.StateSave(ctx, testRepo, "", "a.json", []byte("x"), "s", ""); return err },
		"bad repository": func() error { _, err := c.Starter(ctx, "nope", []byte("x"), "s", ""); return err },
	} {
		if err := call(); !errors.Is(err, ErrPersonAct) {
			t.Errorf("%s: %v", name, err)
		}
	}
	plain := &ServicePersonAct{URL: "http://example.invalid", IDToken: c.IDToken}
	if _, err := plain.Starter(ctx, testRepo, []byte("x"), "s", ""); !errors.Is(err, ErrPersonAct) {
		t.Errorf("a plain-http service URL: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("the service saw %d calls, want none", len(f.calls))
	}
}
