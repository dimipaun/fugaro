package creds

// The person check client (G3): what it sends, what it refuses before sending
// and what it relays of a refusal. The service is serviceFake.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// TestPersonCheckBitbucketRepositoriesDecodesTwoThousand: a workspace at the
// listing's bound (20 pages of 100), every name longer than Bitbucket allows,
// is one answer the client reads whole.
func TestPersonCheckBitbucketRepositoriesDecodesTwoThousand(t *testing.T) {
	f := newServiceFake(t)
	ws := strings.Repeat("w", 62)
	names := make([]string, 2000)
	for i := range names {
		names[i] = "bitbucket/" + ws + "/" + strings.Repeat("r", 124) + fmt.Sprintf("%04d", i)
	}
	raw, err := json.Marshal(PersonCheckAnswer{
		BitbucketProjects: []PersonCheckBitbucketProject{{Key: "PROJ", UUID: "{u1}", Repositories: names}},
		NotAdmitted:       3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= personCheckMaxAnswer {
		t.Fatalf("the fixture is %d bytes, under the default cap: it proves nothing", len(raw))
	}
	f.answer = string(raw)
	projects, notAdmitted, err := personCheckClient(f).BitbucketRepositories(context.Background(), ws)
	if err != nil {
		t.Fatalf("BitbucketRepositories: %v", err)
	}
	if len(projects) != 1 || len(projects[0].Repositories) != 2000 || projects[0].UUID != "{u1}" || notAdmitted != 3 {
		t.Errorf("the answer = %d projects, %d not admitted", len(projects), notAdmitted)
	}
	var req PersonCheckRequest
	if err := json.Unmarshal([]byte(f.seen()[0].body), &req); err != nil || req.Check != PersonCheckBitbucketRepos || req.Workspace != ws {
		t.Errorf("the request = %+v, %v", req, err)
	}
}

func TestPersonCheckBitbucketRepositoriesRefusesBeforeSending(t *testing.T) {
	f := newServiceFake(t)
	c := personCheckClient(f)
	for _, ws := range []string{"", "acme/app", "a b"} {
		if _, _, err := c.BitbucketRepositories(context.Background(), ws); !errors.Is(err, ErrPersonCheck) {
			t.Errorf("workspace %q: %v", ws, err)
		}
	}
	if _, err := c.call(context.Background(), PersonCheckRequest{Check: PersonCheckTokens, Workspace: "acme"}); !errors.Is(err, ErrPersonCheck) {
		t.Errorf("a workspace on the token check: %v", err)
	}
	if len(f.seen()) != 0 {
		t.Errorf("the service saw %d calls, want none", len(f.seen()))
	}
}

// TestPersonCheckGitAccounts: the accounts listing at its bound is read whole,
// what the service says of the list is kept, and a repository that is not
// canonical is never sent.
func TestPersonCheckGitAccounts(t *testing.T) {
	f := newServiceFake(t)
	c := personCheckClient(f)
	ctx := context.Background()

	full := make([]PersonCheckAccount, 2000)
	for i := range full {
		full[i] = PersonCheckAccount{ID: fmt.Sprint(1000 + i), Handle: fmt.Sprintf("dev-%d", i), Name: strings.Repeat("n", 120)}
	}
	raw, err := json.Marshal(PersonCheckAnswer{Accounts: full})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= personCheckMaxAnswer {
		t.Fatalf("the fixture is %d bytes, under the default cap: it proves nothing", len(raw))
	}
	f.answer = string(raw)
	got, err := c.GitAccounts(ctx, "github/"+testRepo)
	if err != nil || !slices.Equal(got.List, full) || got.Partial || got.Public {
		t.Fatalf("GitAccounts = %d accounts, partial %v, public %v, %v", len(got.List), got.Partial, got.Public, err)
	}
	var req PersonCheckRequest
	if err := json.Unmarshal([]byte(f.seen()[0].body), &req); err != nil || req != (PersonCheckRequest{Check: PersonCheckGitAccounts, Repository: "github/" + testRepo}) {
		t.Errorf("the request = %+v, %v", req, err)
	}

	f.answer = `{"accounts":[{"id":"557058:00000000-0000-0000-0000-000000000001","handle":"ana"}],"partial":true,"public":true}`
	got, err = c.GitAccounts(ctx, "bitbucket/acme/app")
	if err != nil || len(got.List) != 1 || got.List[0].Handle != "ana" || !got.Partial || !got.Public {
		t.Errorf("a partial answer = %+v, %v", got, err)
	}

	sent := len(f.seen())
	for _, repo := range []string{"", "acme/app", "github/acme", "github/Acme/App", "github/acme/app.git", "github//app"} {
		if _, err := c.GitAccounts(ctx, repo); !errors.Is(err, ErrPersonCheck) {
			t.Errorf("repository %q: %v", repo, err)
		}
	}
	if len(f.seen()) != sent {
		t.Error("a refused repository was sent")
	}
}
