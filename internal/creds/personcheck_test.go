package creds

// The person check client (G3): what it sends, what it refuses before sending
// and what it relays of a refusal. The service is serviceFake.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func personCheckClient(f *serviceFake) *ServicePersonCheck {
	return &ServicePersonCheck{URL: f.srv.URL, IDToken: func(context.Context) (string, error) { return testIDToken, nil }}
}

func TestPersonCheckClientAsksEachCheck(t *testing.T) {
	f := newServiceFake(t)
	c := personCheckClient(f)
	ctx := context.Background()
	f.answer = `{"repositories":["acme/app"]}`
	if repos, err := c.Repositories(ctx, "1234"); err != nil || len(repos) != 1 {
		t.Fatalf("Repositories = %v, %v", repos, err)
	}
	f.answer = `{"installation":{"installed":true,"installation_id":7,"missing":["Issues: Write"]}}`
	if in, err := c.Installation(ctx, "1234", testRepo); err != nil || !in.Installed || in.Missing[0] != "Issues: Write" {
		t.Fatalf("Installation = %+v, %v", in, err)
	}
	f.answer = `{"tokens":[{"name":"bitbucket-token","accepted":true}]}`
	if toks, err := c.BitbucketTokens(ctx); err != nil || !toks[0].Accepted {
		t.Fatalf("BitbucketTokens = %+v, %v", toks, err)
	}
	calls := f.seen()
	if len(calls) != 3 {
		t.Fatalf("the service saw %d calls", len(calls))
	}
	for _, call := range calls {
		if call.path != PersonCheckPath || call.auth != "Bearer "+testIDToken {
			t.Errorf("the call = %+v", call)
		}
	}
	var req PersonCheckRequest
	if err := json.Unmarshal([]byte(calls[2].body), &req); err != nil || req.Check != PersonCheckTokens {
		t.Errorf("the token request = %+v, %v", req, err)
	}
}

func TestPersonCheckClientRelaysTheServiceSentence(t *testing.T) {
	f := newServiceFake(t)
	f.status = 503
	f.answer = `{"error":"state_unavailable","message":"this service probes the Bitbucket tokens\n 6 times an hour"}`
	_, err := personCheckClient(f).BitbucketTokens(context.Background())
	if !errors.Is(err, ErrPersonCheck) || !strings.Contains(err.Error(), "6 times an hour") || strings.Contains(err.Error(), "\n") {
		t.Errorf("the error = %v", err)
	}
	if strings.Contains(err.Error(), testIDToken) {
		t.Error("the error carries the identity token")
	}
}

func TestPersonCheckClientRefusesBeforeSending(t *testing.T) {
	f := newServiceFake(t)
	c := personCheckClient(f)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"no app":         func() error { _, err := c.Repositories(ctx, ""); return err },
		"bad repository": func() error { _, err := c.Installation(ctx, "1", "nope"); return err },
	} {
		if err := call(); !errors.Is(err, ErrPersonCheck) {
			t.Errorf("%s: %v", name, err)
		}
	}
	plain := &ServicePersonCheck{URL: "http://example.invalid", IDToken: c.IDToken}
	if _, err := plain.BitbucketTokens(ctx); !errors.Is(err, ErrPersonCheck) {
		t.Errorf("a plain-http service URL: %v", err)
	}
	if len(f.seen()) != 0 {
		t.Errorf("the service saw %d calls, want none", len(f.seen()))
	}
}
