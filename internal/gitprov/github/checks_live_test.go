//go:build live

// Check 231 (docs/gcp-live-checklist.md), run by the owner only, against a
// sandbox App and a private sandbox repository:
//
//	FUGARO_LIVE_REPO=<owner>/<name> FUGARO_LIVE_APP_ID=<id> FUGARO_LIVE_APP_KEY_FILE=<pem> \
//	FUGARO_LIVE_PR=<number> FUGARO_LIVE_SHA=<full head sha> \
//	  go test -tags live -run TestLiveGitHubChecks -count=1 -v ./internal/gitprov/github/
package github

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

func TestLiveGitHubChecks(t *testing.T) {
	repo := os.Getenv("FUGARO_LIVE_REPO")
	if repo == "" {
		t.Skip("FUGARO_LIVE_REPO (owner/name of the sandbox repository) is not set")
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		t.Fatalf("FUGARO_LIVE_REPO=%q is not owner/name", repo)
	}
	data, err := os.ReadFile(os.Getenv("FUGARO_LIVE_APP_KEY_FILE"))
	if err != nil {
		t.Fatalf("FUGARO_LIVE_APP_KEY_FILE: %v", err)
	}
	key, err := ParsePrivateKey(data)
	if err != nil {
		t.Fatal(err)
	}
	pr, err := strconv.Atoi(os.Getenv("FUGARO_LIVE_PR"))
	if err != nil {
		t.Fatalf("FUGARO_LIVE_PR: %v", err)
	}
	p, err := New(Options{Owner: owner, Repo: name, AppID: os.Getenv("FUGARO_LIVE_APP_ID"), PrivateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mint := func(perms map[string]string) error {
		src := &tokenSource{app: p.app, owner: owner, repo: name, now: time.Now, permissions: perms}
		p.tokens = src
		_, _, err := src.Token(ctx, apiMinValid)
		return err
	}

	// U1: Fugaro never asks for deployments, so the App is not to hold it.
	var se *httpjson.StatusError
	switch err := mint(map[string]string{"deployments": "read", "metadata": "read"}); {
	case errors.As(err, &se):
		t.Logf("U1: an ungranted permission is refused with HTTP %d", se.Status)
	case err != nil:
		t.Fatalf("U1: %v", err)
	default:
		t.Error("U1: the token was minted: take Deployments off the sandbox App and run again")
	}

	// U2: the daemon's read set alone reads a private repository's results.
	if err := mint(OrchestratorReadTokenPermissions()); err != nil {
		t.Fatalf("U2: %v", err)
	}
	var info struct {
		Private bool `json:"private"`
	}
	if err := p.api.Do(ctx, "GET", p.repoPath(""), nil, &info); err != nil {
		t.Fatalf("U2: %v", err)
	}
	if !info.Private {
		t.Fatalf("U2: %s is public, which proves nothing about the permissions", repo)
	}
	checks, err := p.Checks(ctx, pr, os.Getenv("FUGARO_LIVE_SHA"))
	if err != nil {
		t.Fatalf("U2: %v", err)
	}
	if len(checks) == 0 {
		t.Fatal("U2: no check or status at that commit: use a head whose CI has run")
	}
	t.Logf("U2: %d checks and statuses read with checks: read and statuses: read", len(checks))
}
